// Package server implements the flowspace REST handlers on top of the
// generated ServerInterface. Transport concerns (routing, CORS, the error
// envelope, pagination) live in internal/api; domain access goes through the
// thin internal/service facade. Error classification uses pkg/errors.
package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/mirasoth/flowspace/internal/api"
	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/auth"
	"github.com/mirasoth/flowspace/internal/service"
	"github.com/mirasoth/flowspace/internal/session"
	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// DefaultSSEHeartbeat bounds how long an /events stream may stay silent.
// Agent turns can be quiet for minutes (ACP dial/session load, LLM first
// token, long tool calls); without a comment line, a read-idle timeout on
// any hop kills a perfectly healthy turn.
const DefaultSSEHeartbeat = 10 * time.Second

// Server wires the generated handlers to the service facade.
type Server struct {
	svc            *service.Flowspace
	maxUploadBytes int64
	sseHeartbeat   time.Duration
}

// New builds the handler set. All business dependencies arrive through one
// facade so the transport layer stays independent of the domain wiring.
func New(svc *service.Flowspace, maxUploadBytes int64) *Server {
	return &Server{svc: svc, maxUploadBytes: maxUploadBytes, sseHeartbeat: DefaultSSEHeartbeat}
}

// WithSSEHeartbeat overrides the SSE comment heartbeat interval. A
// non-positive value keeps the default; the interval must stay well below
// any read-idle timeout between the server and its clients.
func (s *Server) WithSSEHeartbeat(interval time.Duration) *Server {
	if interval > 0 {
		s.sseHeartbeat = interval
	}
	return s
}

func (s *Server) sseHeartbeatInterval() time.Duration {
	if s.sseHeartbeat > 0 {
		return s.sseHeartbeat
	}
	return DefaultSSEHeartbeat
}

// ---- helpers: thin adapters over the single error exit ----

func errJSON(c *gin.Context, status int, msg string) {
	api.RespondError(c, status, "", msg)
}

func notFound(c *gin.Context, err error) {
	if domainerr.IsNotFound(err) {
		errJSON(c, http.StatusNotFound, "not found")
		return
	}
	internal(c, err)
}

func internal(c *gin.Context, err error) {
	api.LogInternalError(err)
	api.RespondError(c, http.StatusInternalServerError, "", "internal server error")
}

func badRequest(c *gin.Context, err error) {
	// Reference validation failures carry a fixed, client-safe reason (never
	// caller-supplied content), so it is safe to surface verbatim.
	var refErr *session.InvalidReferenceError
	if errors.As(err, &refErr) {
		errJSON(c, http.StatusBadRequest, refErr.Error())
		return
	}
	if domainerr.IsInvalid(err) {
		errJSON(c, http.StatusBadRequest, "invalid path")
		return
	}
	// Only domain validation failures are client-facing. Any other error comes
	// from an internal component (object storage, database) and must not be
	// echoed back verbatim; log it and use a generic message instead.
	api.LogInternalError(err)
	errJSON(c, http.StatusBadRequest, "invalid request")
}

// ---- identity ----

func (s *Server) GetMe(c *gin.Context) {
	ident := gen.Identity{
		OwnerId: auth.OwnerID(c),
	}
	if auth.Kind(c) == auth.KindService {
		ident.Kind = gen.IdentityKindService
	} else {
		ident.Kind = gen.IdentityKindUser
	}
	c.JSON(http.StatusOK, ident)
}

// ---- workspaces ----

func (s *Server) CreateWorkspace(c *gin.Context) {
	var req gen.WorkspaceCreate
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == "" {
		errJSON(c, http.StatusBadRequest, "name is required")
		return
	}
	ws, created, err := s.svc.Store.CreateWorkspace(c.Request.Context(), auth.OwnerID(c), req.Name, req.Id)
	if err != nil {
		switch {
		case domainerr.IsInvalid(err):
			errJSON(c, http.StatusBadRequest, "invalid workspace id")
		case domainerr.IsConflict(err):
			// Do not leak whether the id exists under another principal.
			errJSON(c, http.StatusNotFound, "not found")
		default:
			internal(c, err)
		}
		return
	}
	if !created {
		c.JSON(http.StatusOK, ws)
		return
	}
	c.JSON(http.StatusCreated, ws)
}

func (s *Server) ListWorkspaces(c *gin.Context, params gen.ListWorkspacesParams) {
	limit := api.ClampLimit(params.Limit)
	offset := api.ClampOffset(params.Offset)
	items, total, err := s.svc.Store.ListWorkspaces(c.Request.Context(), auth.OwnerID(c), limit, offset)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.WorkspaceList{Workspaces: items, Total: total})
}

func (s *Server) GetWorkspace(c *gin.Context, workspaceId gen.WorkspaceId) {
	ws, err := s.svc.Store.GetWorkspace(c.Request.Context(), auth.OwnerID(c), string(workspaceId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, ws)
}

func (s *Server) UpdateWorkspace(c *gin.Context, workspaceId gen.WorkspaceId) {
	var req gen.WorkspaceUpdate
	if err := c.ShouldBindJSON(&req); err != nil || req.Name == nil || *req.Name == "" {
		errJSON(c, http.StatusBadRequest, "name is required")
		return
	}
	ws, err := s.svc.Store.UpdateWorkspace(c.Request.Context(), auth.OwnerID(c), string(workspaceId), *req.Name)
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, ws)
}

func (s *Server) DeleteWorkspace(c *gin.Context, workspaceId gen.WorkspaceId) {
	ctx := c.Request.Context()
	owner := auth.OwnerID(c)
	if _, err := s.svc.Store.GetWorkspace(ctx, owner, string(workspaceId)); err != nil {
		notFound(c, err)
		return
	}
	// Cancel in-flight turns on this workspace's sessions.
	sessions, err := s.svc.Store.ListSessions(ctx, owner, string(workspaceId))
	if err != nil {
		internal(c, err)
		return
	}
	for _, ses := range sessions {
		s.svc.Sessions.CancelTurn(string(ses.Id))
	}
	// Purge object storage (content + engine sync prefixes) before dropping
	// the row — the row is the ownership anchor.
	if err := s.svc.Files.PurgeWorkspace(ctx, string(workspaceId)); err != nil {
		internal(c, fmt.Errorf("purge workspace storage: %w", err))
		return
	}
	if err := s.svc.Store.DeleteWorkspace(ctx, owner, string(workspaceId)); err != nil {
		notFound(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ---- files ----

func (s *Server) ListFiles(c *gin.Context, workspaceId gen.WorkspaceId, params gen.ListFilesParams) {
	if !s.ensureWorkspace(c, workspaceId) {
		return
	}
	recursive := params.Recursive != nil && *params.Recursive
	path := ""
	if params.Path != nil {
		path = string(*params.Path)
	}
	entries, err := s.svc.Files.List(c.Request.Context(), string(workspaceId), path, recursive)
	if err != nil {
		if domainerr.IsNotFound(err) {
			errJSON(c, http.StatusNotFound, "path not found")
			return
		}
		badRequest(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.FileEntryList{Entries: entries})
}

func (s *Server) DownloadFile(c *gin.Context, workspaceId gen.WorkspaceId, params gen.DownloadFileParams) {
	if !s.ensureWorkspace(c, workspaceId) {
		return
	}
	if params.Path == "" {
		errJSON(c, http.StatusBadRequest, "path is required")
		return
	}
	r, size, err := s.svc.Files.Open(c.Request.Context(), string(workspaceId), string(params.Path))
	if err != nil {
		notFound(c, err)
		return
	}
	defer func() { _ = r.Close() }()
	c.DataFromReader(http.StatusOK, size, "application/octet-stream", r, nil)
}

func (s *Server) UploadFile(c *gin.Context, workspaceId gen.WorkspaceId, params gen.UploadFileParams) {
	if !s.ensureWorkspace(c, workspaceId) {
		return
	}
	if params.Path == "" {
		errJSON(c, http.StatusBadRequest, "path is required")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, s.maxUploadBytes)
	entry, err := s.svc.Files.Upload(c.Request.Context(), string(workspaceId), string(params.Path), c.Request.Body, c.Request.ContentLength)
	if err != nil {
		if domainerr.IsInvalid(err) {
			badRequest(c, err)
			return
		}
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			errJSON(c, http.StatusRequestEntityTooLarge, "upload exceeds size limit")
			return
		}
		internal(c, err)
		return
	}
	c.JSON(http.StatusCreated, entry)
}

func (s *Server) Mkdir(c *gin.Context, workspaceId gen.WorkspaceId) {
	if !s.ensureWorkspace(c, workspaceId) {
		return
	}
	var req gen.FileMkdir
	if err := c.ShouldBindJSON(&req); err != nil || req.Path == "" {
		errJSON(c, http.StatusBadRequest, "path is required")
		return
	}
	if err := s.svc.Files.Mkdir(c.Request.Context(), string(workspaceId), req.Path); err != nil {
		badRequest(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) MoveFile(c *gin.Context, workspaceId gen.WorkspaceId) {
	if !s.ensureWorkspace(c, workspaceId) {
		return
	}
	var req gen.FileMove
	if err := c.ShouldBindJSON(&req); err != nil || req.From == "" || req.To == "" {
		errJSON(c, http.StatusBadRequest, "from and to are required")
		return
	}
	if err := s.svc.Files.Move(c.Request.Context(), string(workspaceId), req.From, req.To); err != nil {
		if domainerr.IsNotFound(err) {
			errJSON(c, http.StatusNotFound, "path not found")
			return
		}
		badRequest(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) DeleteFiles(c *gin.Context, workspaceId gen.WorkspaceId, params gen.DeleteFilesParams) {
	if !s.ensureWorkspace(c, workspaceId) {
		return
	}
	if params.Path == "" {
		errJSON(c, http.StatusBadRequest, "path is required")
		return
	}
	recursive := params.Recursive != nil && *params.Recursive
	err := s.svc.Files.Delete(c.Request.Context(), string(workspaceId), string(params.Path), recursive)
	if err != nil {
		if domainerr.IsNotFound(err) {
			errJSON(c, http.StatusNotFound, "path not found")
			return
		}
		if domainerr.IsInvalid(err) {
			// directory delete without recursive
			errJSON(c, http.StatusBadRequest, "path is a directory; recursive=true required")
			return
		}
		internal(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// ensureWorkspace returns false (after writing the error response) when the
// workspace does not exist or is not owned by the caller.
func (s *Server) ensureWorkspace(c *gin.Context, workspaceId gen.WorkspaceId) bool {
	if _, err := s.svc.Store.GetWorkspace(c.Request.Context(), auth.OwnerID(c), string(workspaceId)); err != nil {
		notFound(c, err)
		return false
	}
	return true
}

// ---- sessions ----

func (s *Server) CreateSession(c *gin.Context, workspaceId gen.WorkspaceId) {
	var req gen.SessionCreate
	_ = c.ShouldBindJSON(&req) // body optional
	name := ""
	if req.Name != nil {
		name = *req.Name
	}
	ses, created, err := s.svc.Store.CreateSession(
		c.Request.Context(), auth.OwnerID(c), string(workspaceId), name, req.Id,
	)
	if err != nil {
		notFound(c, err)
		return
	}
	status := http.StatusCreated
	if !created {
		status = http.StatusOK
	}
	c.JSON(status, ses)
}

func (s *Server) ListSessions(c *gin.Context, workspaceId gen.WorkspaceId) {
	sessions, err := s.svc.Store.ListSessions(c.Request.Context(), auth.OwnerID(c), string(workspaceId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.SessionList{Sessions: sessions})
}

func (s *Server) GetSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ses, err := s.svc.Store.GetSession(c.Request.Context(), auth.OwnerID(c), string(workspaceId), string(sessionId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, ses.ToGen())
}

// UpdateSession applies a partial update. `name` is the first mutable field;
// an empty body is a no-op that still returns the current resource so clients
// can use the same shape for future additive fields.
func (s *Server) UpdateSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	owner := auth.OwnerID(c)
	if _, err := s.svc.Store.GetSession(ctx, owner, string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	var req gen.SessionUpdate
	if err := c.ShouldBindJSON(&req); err != nil {
		errJSON(c, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name == nil {
		ses, err := s.svc.Store.GetSession(ctx, owner, string(workspaceId), string(sessionId))
		if err != nil {
			notFound(c, err)
			return
		}
		c.JSON(http.StatusOK, ses.ToGen())
		return
	}
	name := strings.TrimSpace(*req.Name)
	if name == "" || utf8.RuneCountInString(name) > 200 {
		errJSON(c, http.StatusBadRequest, "name must be 1..200 characters")
		return
	}
	ses, err := s.svc.Store.UpdateSession(ctx, owner, string(workspaceId), string(sessionId), name)
	if err != nil {
		notFound(c, err)
		return
	}
	session.PublishSessionUpdated(s.svc.Sessions.Broadcaster(), string(sessionId), name)
	c.JSON(http.StatusOK, ses)
}

func (s *Server) DeleteSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	owner := auth.OwnerID(c)
	if _, err := s.svc.Store.GetSession(ctx, owner, string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	// Cancel any in-flight turn, then drop the record.
	s.svc.Sessions.CancelTurn(string(sessionId))
	s.svc.Sessions.Broadcaster().Close(string(sessionId))
	s.svc.Sessions.ForgetCompleted(string(sessionId))
	if err := s.svc.Store.DeleteSession(ctx, string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) PromptSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	owner := auth.OwnerID(c)
	rec, err := s.svc.Store.GetSession(ctx, owner, string(workspaceId), string(sessionId))
	if err != nil {
		notFound(c, err)
		return
	}
	var req gen.SessionPrompt
	if err := c.ShouldBindJSON(&req); err != nil || req.Message == "" {
		errJSON(c, http.StatusBadRequest, "message is required")
		return
	}
	if err := session.ValidateTurnHints(req.Hints); err != nil {
		errJSON(c, http.StatusBadRequest, err.Error())
		return
	}
	var images []session.ImageAttachment
	if req.Images != nil {
		for _, img := range *req.Images {
			images = append(images, session.ImageAttachment{MimeType: img.MimeType, Data: img.Data})
		}
	}
	var refs []session.Reference
	if req.References != nil {
		for _, ref := range *req.References {
			refs = append(refs, session.Reference{Type: string(ref.Type), Path: ref.Path})
		}
	}
	err = s.svc.Sessions.StartTurn(string(sessionId), rec.WorkspaceID, req.Message,
		images, refs, session.HintsFromGen(req.Hints))
	switch {
	case domainerr.IsConflict(err):
		switch {
		case errors.Is(err, session.ErrWorkspaceBusy):
			errJSON(c, http.StatusConflict,
				"a turn is already in progress on this workspace; wait for it to finish")
		default:
			errJSON(c, http.StatusConflict, "a turn is already in progress on this session")
		}
		return
	case domainerr.IsUnavailable(err) && errors.Is(err, session.ErrTooManyTurns):
		errJSON(c, http.StatusTooManyRequests,
			"too many concurrent agent turns; retry in a moment")
		return
	case err != nil:
		badRequest(c, err) // attachment limit violations
		return
	}
	c.JSON(http.StatusAccepted, gen.TurnAccepted{Accepted: true})
}

func (s *Server) CancelSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	if _, err := s.svc.Store.GetSession(c.Request.Context(), auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	s.svc.Sessions.CancelTurn(string(sessionId))
	c.Status(http.StatusNoContent)
}

func (s *Server) ResetSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	if _, err := s.svc.Store.GetSession(ctx, auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	s.svc.Sessions.CancelTurn(string(sessionId))
	ses, err := s.svc.Store.ResetSession(ctx, string(sessionId))
	if err != nil {
		notFound(c, err)
		return
	}
	s.svc.Sessions.ForgetCompleted(string(sessionId))
	c.JSON(http.StatusOK, ses)
}

func (s *Server) ListSessionMessages(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	if _, err := s.svc.Store.GetSession(ctx, auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	messages, err := s.svc.Store.ListMessages(ctx, string(sessionId))
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.SessionMessageList{Messages: messages})
}

// GetSessionEvents streams the SSE event feed for a session.
func (s *Server) GetSessionEvents(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	if _, err := s.svc.Store.GetSession(ctx, auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	b := s.svc.Sessions.Broadcaster()
	lastID := parseLastEventID(c.GetHeader("Last-Event-ID"))
	replay, ch := b.SubscribeFrom(string(sessionId), lastID)
	defer b.Unsubscribe(string(sessionId), ch)

	// Cursor reconnect: deliver the frames missed since Last-Event-ID before
	// any live frame. The ring is authoritative for a cursor client, so the
	// synthetic late-subscriber frames below are skipped — replaying them
	// would duplicate a terminal frame the ring already carries.
	for _, ev := range replay {
		if !writeSSEEvent(c, ev) {
			return
		}
	}

	if lastID <= 0 {
		// Late-subscriber replay: if no turn is running, deliver the last
		// completed reply once so a client that missed the live stream still
		// terminates correctly.
		if !s.svc.Sessions.IsTurnActive(string(sessionId)) {
			if content, ok := s.svc.Sessions.TryReplayCompleted(string(sessionId)); ok {
				if !writeSSE(c, "complete", content) {
					return
				}
			}
		} else if !writeSSE(c, "status", "running") {
			return
		}
	}

	streamSSEEventsFrom(c, ch, s.sseHeartbeatInterval(), lastID)
}

// parseLastEventID reads the SSE `Last-Event-ID` cursor. A missing or
// malformed value yields 0, i.e. "no cursor".
func parseLastEventID(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

func writeSSE(c *gin.Context, event, data string) bool {
	return writeSSEEvent(c, session.Event{Type: event, Data: data})
}

func writeSSEEvent(c *gin.Context, ev session.Event) bool {
	data := ""
	switch v := ev.Data.(type) {
	case string:
		data = v
	case fmt.Stringer:
		data = v.String()
	default:
		data = fmt.Sprintf("%v", v)
	}
	// The id line precedes the event line so a client that reconnects can send
	// it back as Last-Event-ID. Frames with no id (synthetic writes) omit it.
	idLine := ""
	if ev.ID > 0 {
		idLine = fmt.Sprintf("id: %d\n", ev.ID)
	}
	if _, err := fmt.Fprintf(c.Writer, "%sevent: %s\ndata: %s\n\n", idLine, ev.Type, strconv.Quote(data)); err != nil {
		return false
	}
	c.Writer.Flush()
	return true
}

// writeSSEHeartbeat emits an SSE comment line. Comments are ignored by
// EventSource and by line-based parsers, carry no id, and never enter the
// transcript — but every line resets the client's read-idle timer.
func writeSSEHeartbeat(c *gin.Context) bool {
	if _, err := fmt.Fprint(c.Writer, ": keep-alive\n\n"); err != nil {
		return false
	}
	c.Writer.Flush()
	return true
}

// streamSSEEvents pumps broadcaster events into an SSE response, keeping the
// connection warm while the agent is silent. It is the no-cursor wrapper of
// streamSSEEventsFrom.
func streamSSEEvents(c *gin.Context, ch <-chan session.Event, interval time.Duration) {
	streamSSEEventsFrom(c, ch, interval, 0)
}

// streamSSEEventsFrom pumps broadcaster events into an SSE response, keeping
// the connection warm while the agent is silent. Live frames whose ID is not
// greater than lastID were already delivered by the replay snapshot and are
// skipped. The loop deliberately stays open after a terminal event: clients
// own the disconnect, and closing here would make EventSource reconnect and
// replay the last completed turn.
func streamSSEEventsFrom(c *gin.Context, ch <-chan session.Event, interval time.Duration, lastID int64) {
	if interval <= 0 {
		interval = DefaultSSEHeartbeat
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	heartbeat := ticker.C
	clientGone := c.Request.Context().Done()
	for {
		select {
		case <-clientGone:
			return
		case <-heartbeat:
			if !writeSSEHeartbeat(c) {
				return
			}
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if ev.ID > 0 && ev.ID <= lastID {
				continue
			}
			if !writeSSEEvent(c, ev) {
				return
			}
			if ev.Type == "complete" || ev.Type == "error" {
				// Terminal events end the turn, not the subscription: late
				// updates (e.g. session_updated) still arrive, but the
				// now-pointless heartbeats stop.
				heartbeat = nil
				ticker.Stop()
			}
		}
	}
}
