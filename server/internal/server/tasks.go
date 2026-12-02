package server

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/mirasoth/flowspace/internal/api"
	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/auth"
	"github.com/mirasoth/flowspace/internal/memory"
	"github.com/mirasoth/flowspace/internal/session"
	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// ---- Tasks (one-shot agent executions) ----

func (s *Server) CreateTask(c *gin.Context, workspaceId gen.WorkspaceId) {
	var req gen.TaskCreate
	if err := c.ShouldBindJSON(&req); err != nil || req.ActionLabel == "" {
		errJSON(c, http.StatusBadRequest, "actionLabel is required")
		return
	}
	if err := session.ValidateTurnHints(req.Hints); err != nil {
		errJSON(c, http.StatusBadRequest, err.Error())
		return
	}
	rec, err := s.svc.Store.CreateTask(c.Request.Context(), auth.OwnerID(c), string(workspaceId), req.ActionLabel, req.Hints)
	if err != nil {
		notFound(c, err)
		return
	}
	// Best-effort immediate dispatch; the scan loop is the backstop.
	if s.svc.Executor != nil {
		_ = s.svc.Executor.SubmitTask(rec.ID)
	}
	c.JSON(http.StatusCreated, rec.ToGen())
}

func (s *Server) ListTasks(c *gin.Context, workspaceId gen.WorkspaceId) {
	tasks, err := s.svc.Store.ListTasks(c.Request.Context(), auth.OwnerID(c), string(workspaceId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.TaskList{Tasks: tasks})
}

func (s *Server) GetTask(c *gin.Context, workspaceId gen.WorkspaceId, taskId gen.TaskId) {
	rec, err := s.svc.Store.GetTask(c.Request.Context(), auth.OwnerID(c), string(workspaceId), string(taskId))
	if err != nil {
		notFound(c, err)
		return
	}
	c.JSON(http.StatusOK, rec.ToGen())
}

func (s *Server) DeleteTask(c *gin.Context, workspaceId gen.WorkspaceId, taskId gen.TaskId) {
	ctx := c.Request.Context()
	if _, err := s.svc.Store.GetTask(ctx, auth.OwnerID(c), string(workspaceId), string(taskId)); err != nil {
		notFound(c, err)
		return
	}
	// Abort an in-flight execution, then drop the row.
	if s.svc.Executor != nil {
		s.svc.Executor.CancelTask(string(taskId))
	}
	s.svc.Sessions.Broadcaster().Close(string(taskId))
	if err := s.svc.Store.DeleteTask(ctx, auth.OwnerID(c), string(workspaceId), string(taskId)); err != nil {
		notFound(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

// GetTaskEvents streams the SSE event feed for a task execution.
func (s *Server) GetTaskEvents(c *gin.Context, workspaceId gen.WorkspaceId, taskId gen.TaskId) {
	ctx := c.Request.Context()
	rec, err := s.svc.Store.GetTask(ctx, auth.OwnerID(c), string(workspaceId), string(taskId))
	if err != nil {
		notFound(c, err)
		return
	}

	c.Writer.Header().Set("Content-Type", "text/event-stream")
	c.Writer.Header().Set("Cache-Control", "no-cache")
	c.Writer.Header().Set("Connection", "keep-alive")
	c.Writer.Header().Set("X-Accel-Buffering", "no")
	c.Writer.Flush()

	// Late subscribers: a terminal task replays its final result (or error)
	// so the stream terminates correctly.
	active := s.svc.Executor != nil && s.svc.Executor.IsActiveTask(rec.ID)
	if !active && rec.FinishedAt != nil {
		switch rec.Status {
		case "completed":
			if rec.Result != nil && !writeSSE(c, "complete", *rec.Result) {
				return
			}
		case "failed", "aborted":
			if rec.Error != nil && !writeSSE(c, "error", *rec.Error) {
				return
			}
		}
	}

	b := s.svc.Sessions.Broadcaster()
	ch := b.Subscribe(rec.ID)
	defer b.Unsubscribe(rec.ID, ch)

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

// ---- Vector memory ----

func (s *Server) SearchMemory(c *gin.Context, workspaceId gen.WorkspaceId) {
	if !s.ensureWorkspace(c, workspaceId) {
		return
	}
	var req gen.MemorySearchRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Query == "" {
		errJSON(c, http.StatusBadRequest, "query is required")
		return
	}
	limit := api.ClampSearchLimit(req.Limit)
	sessionID := ""
	if req.SessionId != nil {
		sessionID = *req.SessionId
	}
	results, err := s.svc.Memory.Search(c.Request.Context(), string(workspaceId), req.Query, sessionID, limit)
	if err != nil {
		switch {
		case domainerr.IsUnavailable(err):
			if errors.Is(err, memory.ErrEmbeddingUnavailable) {
				errJSON(c, http.StatusServiceUnavailable, "embedding provider unreachable")
			} else {
				errJSON(c, http.StatusServiceUnavailable, "vector memory not configured on this server")
			}
			return
		}
		internal(c, err)
		return
	}
	c.JSON(http.StatusOK, gen.MemorySearchResponse{Results: results})
}
