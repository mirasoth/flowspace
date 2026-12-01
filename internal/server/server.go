// Package server implements the flowspace REST API on top of the generated
// ServerInterface (workspaces, workspace files, agent sessions). Authentication
// is handled by the pluggable owner model (internal/auth); error classification
// uses the domain-level sentinels from pkg/errors.
package server

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/auth"
	"github.com/mirasoth/flowspace/internal/memory"
	"github.com/mirasoth/flowspace/internal/objectstore"
	"github.com/mirasoth/flowspace/internal/session"
	"github.com/mirasoth/flowspace/internal/store"
	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// Server wires the handlers to the store, object service, session manager,
// task executor, and vector memory.
type Server struct {
	store          *store.Store
	files          *objectstore.Service
	sessions       *session.Manager
	executor       *session.Executor
	mem            *memory.Service
	maxUploadBytes int64
}

// New builds the server.
func New(st *store.Store, files *objectstore.Service, sessions *session.Manager, executor *session.Executor, mem *memory.Service, maxUploadBytes int64) *Server {
	return &Server{store: st, files: files, sessions: sessions, executor: executor, mem: mem, maxUploadBytes: maxUploadBytes}
}

// ---- helpers ----

func errJSON(c *gin.Context, status int, msg string) {
	c.JSON(status, gen.Error{Code: &status, Message: msg})
}

func notFound(c *gin.Context, err error) {
	if domainerr.IsNotFound(err) {
		errJSON(c, http.StatusNotFound, "not found")
		return
	}
	internal(c, err)
}

func internal(c *gin.Context, err error) {
	errJSON(c, http.StatusInternalServerError, err.Error())
}

func badRequest(c *gin.Context, err error) {
	if domainerr.IsInvalid(err) {
		errJSON(c, http.StatusBadRequest, "invalid path")
		return
	}
	errJSON(c, http.StatusBadRequest, err.Error())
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
	ws, created, err := s.store.CreateWorkspace(c.Request.Context(), auth.OwnerID(c), req.Name, req.Id)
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
	limit := 100
	if params.Limit != nil {
		limit = *params.Limit
	}
	offset := 0
	if params.Offset != nil {
		offset = *params.Offset
	}
	items, total, err := s.store.ListWorkspaces(c.Request.Context(), auth.OwnerID(c), limit, offset)
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.WorkspaceList{Workspaces: items, Total: total})
}

func (s *Server) GetWorkspace(c *gin.Context, workspaceId gen.WorkspaceId) {
	ws, err := s.store.GetWorkspace(c.Request.Context(), auth.OwnerID(c), string(workspaceId))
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
	ws, err := s.store.UpdateWorkspace(c.Request.Context(), auth.OwnerID(c), string(workspaceId), *req.Name)
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, ws)
}

func (s *Server) DeleteWorkspace(c *gin.Context, workspaceId gen.WorkspaceId) {
	ctx := c.Request.Context()
	owner := auth.OwnerID(c)
	if _, err := s.store.GetWorkspace(ctx, owner, string(workspaceId)); err != nil {
		notFound(c, err)
		return
	}
	// Cancel in-flight turns on this workspace's sessions.
	sessions, err := s.store.ListSessions(ctx, owner, string(workspaceId))
	if err != nil {
		internal(c, err)
		return
	}
	for _, ses := range sessions {
		s.sessions.CancelTurn(string(ses.Id))
	}
	// Purge object storage (content + engine sync prefixes) before dropping
	// the row — the row is the ownership anchor.
	if err := s.files.PurgeWorkspace(ctx, string(workspaceId)); err != nil {
		internal(c, fmt.Errorf("purge workspace storage: %w", err))
		return
	}
	if err := s.store.DeleteWorkspace(ctx, owner, string(workspaceId)); err != nil {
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
	entries, err := s.files.List(c.Request.Context(), string(workspaceId), path, recursive)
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
	r, size, err := s.files.Open(c.Request.Context(), string(workspaceId), string(params.Path))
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
	entry, err := s.files.Upload(c.Request.Context(), string(workspaceId), string(params.Path), c.Request.Body, c.Request.ContentLength)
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
	if err := s.files.Mkdir(c.Request.Context(), string(workspaceId), req.Path); err != nil {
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
	if err := s.files.Move(c.Request.Context(), string(workspaceId), req.From, req.To); err != nil {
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
	err := s.files.Delete(c.Request.Context(), string(workspaceId), string(params.Path), recursive)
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
	if _, err := s.store.GetWorkspace(c.Request.Context(), auth.OwnerID(c), string(workspaceId)); err != nil {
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
	ses, err := s.store.CreateSession(c.Request.Context(), auth.OwnerID(c), string(workspaceId), name)
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusCreated, ses)
}

func (s *Server) ListSessions(c *gin.Context, workspaceId gen.WorkspaceId) {
	sessions, err := s.store.ListSessions(c.Request.Context(), auth.OwnerID(c), string(workspaceId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.SessionList{Sessions: sessions})
}

func (s *Server) GetSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ses, err := s.store.GetSession(c.Request.Context(), auth.OwnerID(c), string(workspaceId), string(sessionId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, ses.ToGen())
}

func (s *Server) DeleteSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	owner := auth.OwnerID(c)
	if _, err := s.store.GetSession(ctx, owner, string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	// Cancel any in-flight turn, then drop the record.
	s.sessions.CancelTurn(string(sessionId))
	s.sessions.Broadcaster().Close(string(sessionId))
	if err := s.store.DeleteSession(ctx, string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func (s *Server) PromptSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	owner := auth.OwnerID(c)
	rec, err := s.store.GetSession(ctx, owner, string(workspaceId), string(sessionId))
	if err != nil {
		notFound(c, err)
		return
	}
	var req gen.SessionPrompt
	if err := c.ShouldBindJSON(&req); err != nil || req.Message == "" {
		errJSON(c, http.StatusBadRequest, "message is required")
		return
	}
	var images []session.ImageAttachment
	if req.Images != nil {
		for _, img := range *req.Images {
			images = append(images, session.ImageAttachment{MimeType: img.MimeType, Data: img.Data})
		}
	}
	err = s.sessions.StartTurn(string(sessionId), rec.WorkspaceID, req.Message, images, session.HintsFromGen(req.Hints))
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
	if _, err := s.store.GetSession(c.Request.Context(), auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	s.sessions.CancelTurn(string(sessionId))
	c.Status(http.StatusNoContent)
}

func (s *Server) ResetSession(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	if _, err := s.store.GetSession(ctx, auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	s.sessions.CancelTurn(string(sessionId))
	ses, err := s.store.ResetSession(ctx, string(sessionId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, ses)
}

func (s *Server) ListSessionMessages(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	if _, err := s.store.GetSession(ctx, auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}
	messages, err := s.store.ListMessages(ctx, string(sessionId))
	if err != nil {
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.SessionMessageList{Messages: messages})
}

// GetSessionEvents streams the SSE event feed for a session.
func (s *Server) GetSessionEvents(c *gin.Context, workspaceId gen.WorkspaceId, sessionId gen.SessionId) {
	ctx := c.Request.Context()
	if _, err := s.store.GetSession(ctx, auth.OwnerID(c), string(workspaceId), string(sessionId)); err != nil {
		notFound(c, err)
		return
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	b := s.sessions.Broadcaster()
	ch := b.Subscribe(string(sessionId))
	defer b.Unsubscribe(string(sessionId), ch)

	// Late-subscriber replay: if no turn is running, deliver the last
	// completed reply once so a client that missed the live stream still
	// terminates correctly.
	if !s.sessions.IsTurnActive(string(sessionId)) {
		if content, ok := s.sessions.TryReplayCompleted(string(sessionId)); ok {
			if !writeSSE(c, "complete", content) {
				return
			}
		}
	} else if !writeSSE(c, "status", "running") {
		return
	}

	clientGone := ctx.Done()
	for {
		select {
		case <-clientGone:
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !writeSSEEvent(c, ev) {
				return
			}
		}
	}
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
	if _, err := fmt.Fprintf(c.Writer, "event: %s\ndata: %s\n\n", ev.Type, strconv.Quote(data)); err != nil {
		return false
	}
	c.Writer.Flush()
	return true
}
