// Package service provides the thin facade between HTTP handlers and the
// domain implementations.
//
// Handlers depend on the persistence seam (StoreAPI) through Flowspace instead
// of a concrete *store.Store, which makes handler tests substitutable without
// a database. Streaming/SSE paths keep their narrow concrete dependencies
// (broadcaster, executor, memory) — those are transport-specific and are not
// hidden behind an interface for the sake of purity.
package service

import (
	"context"

	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/memory"
	"github.com/mirasoth/flowspace/internal/objectstore"
	"github.com/mirasoth/flowspace/internal/session"
	"github.com/mirasoth/flowspace/internal/store"
)

// StoreAPI is exactly the persistence surface consumed by the HTTP handlers.
// *store.Store implements it; contract tests can supply a fake.
type StoreAPI interface {
	CreateWorkspace(ctx context.Context, ownerID, name string, id *string) (gen.Workspace, bool, error)
	ListWorkspaces(ctx context.Context, ownerID string, limit, offset int) ([]gen.Workspace, int, error)
	GetWorkspace(ctx context.Context, ownerID, workspaceID string) (gen.Workspace, error)
	UpdateWorkspace(ctx context.Context, ownerID, workspaceID, name string) (gen.Workspace, error)
	DeleteWorkspace(ctx context.Context, ownerID, workspaceID string) error
	CreateSession(ctx context.Context, ownerID, workspaceID, name string, id *string) (gen.Session, bool, error)
	GetSession(ctx context.Context, ownerID, workspaceID, sessionID string) (store.SessionRecord, error)
	UpdateSession(ctx context.Context, ownerID, workspaceID, sessionID, name string) (gen.Session, error)
	ListSessions(ctx context.Context, ownerID, workspaceID string) ([]gen.Session, error)
	ResetSession(ctx context.Context, sessionID string) (gen.Session, error)
	DeleteSession(ctx context.Context, workspaceID, sessionID string) error
	ListMessages(ctx context.Context, sessionID string) ([]gen.SessionMessage, error)
	CreateTask(ctx context.Context, ownerID, workspaceID, actionLabel string, hints *gen.TurnHints) (store.TaskRecord, error)
	GetTask(ctx context.Context, ownerID, workspaceID, taskID string) (store.TaskRecord, error)
	ListTasks(ctx context.Context, ownerID, workspaceID string) ([]gen.Task, error)
	DeleteTask(ctx context.Context, ownerID, workspaceID, taskID string) error
}

// Flowspace combines the persistence seam with the domain implementations that
// handlers use directly. It is a plain container: no behavior is reimplemented
// here, so handler semantics stay unchanged.
type Flowspace struct {
	Store    StoreAPI
	Files    *objectstore.Service
	Sessions *session.Manager
	Executor *session.Executor
	Memory   *memory.Service
}

// New builds the facade used by cmd/flowspace-server.
func New(st StoreAPI, files *objectstore.Service, sessions *session.Manager, executor *session.Executor, mem *memory.Service) *Flowspace {
	return &Flowspace{Store: st, Files: files, Sessions: sessions, Executor: executor, Memory: mem}
}
