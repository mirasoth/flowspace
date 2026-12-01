package session

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// Per-session query gate: single-flight per session, cooperative cancel with
// an agent-side cancel hook. (Extracted from flowspace internal/agent/acp_gate.go.)

// ErrQueryTimeout bounds a turn when no explicit timeout is configured.
var ErrQueryTimeout = errors.New("session: query timeout")

// ErrQueryBusy is the gate's single-flight sentinel.
// It wraps the domain-level ErrConflict.
var ErrQueryBusy = fmt.Errorf("session: a turn is already in progress: %w", domainerr.ErrConflict)

// ErrWorkspaceBusy is the per-workspace single-flight sentinel: the engine's
// workspace sync is single-writer per workspace (IG-CORE-011), so at most
// one turn (chat or task) may be in flight per workspace at any time.
// It wraps the domain-level ErrConflict.
var ErrWorkspaceBusy = fmt.Errorf("session: a turn is already in progress on this workspace: %w", domainerr.ErrConflict)

// gate serializes agent turns per session and per workspace.
type gate struct {
	mu          sync.Mutex
	cancels     map[string]context.CancelFunc
	sendCancels map[string]func(context.Context) error
	// busyWorkspaces holds workspace ids with an in-flight turn
	// (single-writer sync contract).
	busyWorkspaces map[string]bool
}

func newGate() *gate {
	return &gate{
		cancels:        make(map[string]context.CancelFunc),
		sendCancels:    make(map[string]func(context.Context) error),
		busyWorkspaces: make(map[string]bool),
	}
}

// TryAcquireWorkspace reserves the workspace for one in-flight turn.
// Returns false when a turn is already running on the workspace.
func (g *gate) TryAcquireWorkspace(workspaceID string) bool {
	if workspaceID == "" {
		return true // unscoped workspaces are not gated
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.busyWorkspaces[workspaceID] {
		return false
	}
	g.busyWorkspaces[workspaceID] = true
	return true
}

// ReleaseWorkspace frees a reservation taken by TryAcquireWorkspace.
func (g *gate) ReleaseWorkspace(workspaceID string) {
	if workspaceID == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.busyWorkspaces, workspaceID)
}

func (g *gate) Acquire(sessionID string, cancel context.CancelFunc, sendCancel func(context.Context) error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, busy := g.cancels[sessionID]; busy {
		return ErrQueryBusy
	}
	g.cancels[sessionID] = cancel
	if sendCancel != nil {
		g.sendCancels[sessionID] = sendCancel
	}
	return nil
}

func (g *gate) Cancel(sessionID string) error {
	g.mu.Lock()
	cancel := g.cancels[sessionID]
	sendCancel := g.sendCancels[sessionID]
	delete(g.cancels, sessionID)
	delete(g.sendCancels, sessionID)
	g.mu.Unlock()

	if cancel == nil && sendCancel == nil {
		return nil
	}
	// Send the agent cancel first, on a detached timeout, then cancel locally.
	if sendCancel != nil {
		ctx, c := context.WithTimeout(context.Background(), 10*time.Second)
		defer c()
		if err := sendCancel(ctx); err != nil {
			log.Printf("[gate] agent cancel failed for %s: %v", sessionID, err)
		}
	}
	if cancel != nil {
		cancel()
	}
	return nil
}

func (g *gate) Release(sessionID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.cancels, sessionID)
	delete(g.sendCancels, sessionID)
}

func (g *gate) ReplaceCancel(sessionID string, cancel context.CancelFunc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.cancels[sessionID]; ok && cancel != nil {
		g.cancels[sessionID] = cancel
	}
}

func (g *gate) SetSendCancel(sessionID string, sendCancel func(context.Context) error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.cancels[sessionID]; ok && sendCancel != nil {
		g.sendCancels[sessionID] = sendCancel
	}
}

func (g *gate) IsActive(sessionID string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, active := g.cancels[sessionID]
	return active
}
