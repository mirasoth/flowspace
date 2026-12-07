package session

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strings"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	hostacp "github.com/mirasoth/flowspace/internal/acp"
	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/store"
)

// Task executor (ported from flowspace internal/agent/executor.go, generalized
// to flowspace semantics): a queued one-shot task runs its action label in
// an ephemeral ACP agent session (no persisted session record), streams SSE
// events keyed by task id, and persists the final reply as the task result.

// ExecutorConfig sizes the worker pool and scan cadence.
type ExecutorConfig struct {
	WorkerPoolSize int
	ScanInterval   time.Duration
}

// DefaultExecutorConfig mirrors flowspace defaults.
func DefaultExecutorConfig() ExecutorConfig {
	return ExecutorConfig{WorkerPoolSize: 4, ScanInterval: 5 * time.Second}
}

// errTaskAborted marks context-driven task abortion (shutdown/cancel).
var errTaskAborted = errors.New("task aborted")

// Executor manages one-shot task execution.
type Executor struct {
	store       *store.Store
	mgr         *Manager
	broadcaster *Broadcaster
	config      ExecutorConfig

	workerPool  chan string
	activeTasks map[string]context.CancelFunc
	mu          sync.RWMutex
	ctx         context.Context
	cancel      context.CancelFunc
}

// NewExecutor creates the task executor.
func NewExecutor(st *store.Store, mgr *Manager, cfg ExecutorConfig) *Executor {
	if cfg.WorkerPoolSize <= 0 || cfg.ScanInterval <= 0 {
		cfg = DefaultExecutorConfig()
	}
	return &Executor{
		store:       st,
		mgr:         mgr,
		broadcaster: mgr.Broadcaster(),
		config:      cfg,
		workerPool:  make(chan string, 100),
		activeTasks: make(map[string]context.CancelFunc),
	}
}

// Start begins task execution.
func (e *Executor) Start(ctx context.Context) error {
	e.ctx, e.cancel = context.WithCancel(ctx)
	for i := 0; i < e.config.WorkerPoolSize; i++ {
		go e.worker(i)
	}
	go e.scanQueuedTasks()
	log.Printf("[Executor] Started with %d workers", e.config.WorkerPoolSize)
	return nil
}

// Stop gracefully shuts down the executor.
func (e *Executor) Stop() {
	if e.cancel != nil {
		e.cancel()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		select {
		case <-ctx.Done():
			log.Printf("[Executor] Shutdown timeout, aborting remaining tasks")
			e.mu.RLock()
			for _, cancelFn := range e.activeTasks {
				cancelFn()
			}
			e.mu.RUnlock()
			return
		default:
			e.mu.RLock()
			activeCount := len(e.activeTasks)
			e.mu.RUnlock()
			if activeCount == 0 {
				log.Printf("[Executor] All tasks completed")
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
}

// scanQueuedTasks polls for queued tasks and submits them to the pool.
func (e *Executor) scanQueuedTasks() {
	ticker := time.NewTicker(e.config.ScanInterval)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			tasks, err := e.store.ListTasksByStatus(e.ctx, "queued")
			if err != nil {
				log.Printf("[Executor] scan: %v", err)
				continue
			}
			for i := range tasks {
				if err := e.SubmitTask(tasks[i].ID); err != nil {
					log.Printf("[Executor] SubmitTask %s: %v", tasks[i].ID, err)
				}
			}
		}
	}
}

func (e *Executor) worker(id int) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[Worker-%d] Panic recovered: %v", id, r)
			go e.worker(id)
		}
	}()
	for {
		select {
		case <-e.ctx.Done():
			return
		case taskID := <-e.workerPool:
			e.executeTask(taskID)
		}
	}
}

// SubmitTask queues a task id for execution.
func (e *Executor) SubmitTask(taskID string) error {
	e.mu.RLock()
	_, exists := e.activeTasks[taskID]
	e.mu.RUnlock()
	if exists {
		return nil
	}
	select {
	case e.workerPool <- taskID:
		return nil
	default:
		return errors.New("worker pool full; task stays queued")
	}
}

// CancelTask aborts a running task (no-op if not active).
func (e *Executor) CancelTask(taskID string) {
	e.mu.RLock()
	cancelFn := e.activeTasks[taskID]
	e.mu.RUnlock()
	if cancelFn != nil {
		cancelFn()
	}
}

// IsActiveTask reports whether the task is running.
func (e *Executor) IsActiveTask(taskID string) bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	_, ok := e.activeTasks[taskID]
	return ok
}

// executeTask runs a one-shot task in an ephemeral ACP session.
func (e *Executor) executeTask(taskID string) {
	execCtx, cancel := context.WithCancel(e.ctx)
	defer cancel()

	e.mu.Lock()
	e.activeTasks[taskID] = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.activeTasks, taskID)
		e.mu.Unlock()
	}()

	task, err := e.store.GetTaskAnyOwner(execCtx, taskID)
	if err != nil {
		return // vanished (deleted) — nothing to do
	}

	// Service-wide turn concurrency: leave the task queued when the limit
	// is reached; the scan loop retries after the next release.
	if !e.mgr.TryAcquireTurnSlot() {
		log.Printf("[Executor] task=%s deferred: turn slots exhausted", taskID)
		return
	}
	defer e.mgr.releaseTurnSlot()

	// Per-workspace single-flight (single-writer sync contract): a chat
	// turn or another task holding the workspace defers this task the
	// same way — it stays queued and the scan loop retries.
	if !e.mgr.gate.TryAcquireWorkspace(task.WorkspaceID) {
		log.Printf("[Executor] task=%s deferred: workspace %s busy", taskID, task.WorkspaceID)
		return
	}
	defer e.mgr.gate.ReleaseWorkspace(task.WorkspaceID)

	_ = e.store.UpdateTaskStatus(execCtx, taskID, "running")
	e.broadcaster.Broadcast(taskID, Event{Type: "status", Data: "running"})
	log.Printf("[Executor] task=%s workspace=%s start", taskID, task.WorkspaceID)

	hints := HintsFromJSON(task.Hints)
	var taskErr error
	outcome := &turnOutcome{}
	func() {
		defer func() {
			if r := recover(); r != nil {
				taskErr = errTaskAborted
				log.Printf("[Executor] task=%s panic: %v", taskID, r)
			}
		}()

		timeoutCtx, cancelTimeout := context.WithTimeout(execCtx, turnTimeout(e.mgr.config.QueryTimeout))
		defer cancelTimeout()

		conn, dialErr := hostacp.DialConn(timeoutCtx, e.mgr.config.AgentURL, "",
			workspaceCwd(task.WorkspaceID), e.mgr.taskStreamHandler(taskID, outcome),
			e.mgr.config.ACPIldeTimeout)
		if dialErr != nil {
			taskErr = dialErr
			return
		}
		defer conn.Close()

		resp, promptErr := conn.Prompt(timeoutCtx,
			BuildPromptBlocks(task.ActionLabel, nil, nil, hints), PromptMeta(hints, nil))
		if promptErr != nil {
			if execCtx.Err() != nil {
				taskErr = errTaskAborted
				return
			}
			taskErr = promptErr
			return
		}
		if resp.StopReason == acpsdk.StopReasonCancelled {
			taskErr = errTaskAborted
			return
		}
	}()

	switch {
	case taskErr == nil:
		result := strings.TrimSpace(outcome.finalContent())
		_ = e.store.UpdateTaskResult(e.ctx, taskID, result)
		// Progress first: "completed" is the terminal marker pollers wait for,
		// so it must not be visible while progress is still 0.
		_ = e.store.UpdateTaskProgress(e.ctx, taskID, 100)
		_ = e.store.UpdateTaskStatus(e.ctx, taskID, "completed")
		e.broadcaster.Broadcast(taskID, Event{Type: "complete", Data: result})
		log.Printf("[Executor] task=%s completed resultLen=%d", taskID, len(result))
	case errors.Is(taskErr, errTaskAborted):
		_ = e.store.UpdateTaskStatus(e.ctx, taskID, "aborted")
		e.broadcaster.Broadcast(taskID, Event{Type: "error", Data: MarshalQueryErrorPayload(context.Canceled)})
		log.Printf("[Executor] task=%s aborted", taskID)
	default:
		_ = e.store.UpdateTaskError(e.ctx, taskID, taskErr.Error())
		_ = e.store.UpdateTaskStatus(e.ctx, taskID, "failed")
		e.broadcaster.Broadcast(taskID, Event{Type: "error", Data: MarshalQueryErrorPayload(taskErr)})
		log.Printf("[Executor] task=%s failed err=%v", taskID, taskErr)
	}
}

// taskStreamHandler extends the shared stream handler with raw protocol
// passthrough: every agent update is also broadcast verbatim as an `event`
// (JSON) so API clients can observe tool calls and their content —
// ported from flowspace event_mapper.go ACPUpdateToTaskEvents.
func (m *Manager) taskStreamHandler(taskID string, outcome *turnOutcome) func(context.Context, acpsdk.SessionNotification) error {
	base := m.streamHandler(taskID, outcome)
	return func(ctx context.Context, n acpsdk.SessionNotification) error {
		if raw, err := json.Marshal(map[string]interface{}{
			"sessionId": n.SessionId,
			"update":    n.Update,
		}); err == nil {
			m.broadcast(taskID, Event{Type: "event", Data: string(raw)})
		}
		return base(ctx, n)
	}
}

// HintsFromGen converts the API turn-hints shape to the internal one.
func HintsFromGen(g *gen.TurnHints) *TurnHints {
	if g == nil {
		return nil
	}
	out := &TurnHints{}
	if g.IntentHint != nil {
		out.IntentHint = string(*g.IntentHint)
	}
	if g.PreferredSubagent != nil {
		out.PreferredSubagent = *g.PreferredSubagent
	}
	if g.IntakeScope != nil {
		out.IntakeScope = *g.IntakeScope
	}
	if g.InteractionMode != nil {
		out.InteractionMode = string(*g.InteractionMode)
	}
	if g.ResponseSchema != nil {
		out.ResponseSchema = *g.ResponseSchema
	}
	if g.ResponseSchemaName != nil {
		out.ResponseSchemaName = *g.ResponseSchemaName
	}
	if g.ResponseSchemaStrict != nil {
		out.ResponseSchemaStrict = g.ResponseSchemaStrict
	}
	out.Execution = executionFromGen(g.Execution)
	return out
}

// HintsFromJSON decodes stored task hints JSON.
func HintsFromJSON(raw json.RawMessage) *TurnHints {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var g gen.TurnHints
	if err := json.Unmarshal(raw, &g); err != nil {
		return nil
	}
	return HintsFromGen(&g)
}
