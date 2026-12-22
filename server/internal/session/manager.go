// Package session manages agent sessions: turn execution against an ACP
// agent, single-flight per session, SSE event fan-out, and transcript
// persistence. Extracted and generalized from the flowspace backend agent
// package (chat_agent.go / acp_turn.go).
package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	hostacp "github.com/mirasoth/flowspace/internal/acp"
	"github.com/mirasoth/flowspace/internal/store"
)

// Config for the manager.
type Config struct {
	AgentURL string
	// QueryTimeout bounds one agent turn.
	QueryTimeout time.Duration
	// ACPIldeTimeout is the effective ACP WebSocket silence budget for every
	// dial path in this manager (RFC-001 INV-3).
	ACPIldeTimeout time.Duration
	// MaxConcurrentTurns bounds service-wide in-flight turns across all
	// sessions AND tasks (0 = unlimited). Excess requests get 429 / stay
	// queued.
	MaxConcurrentTurns int
	// HiddenDirs extends the built-in hidden directory list. Prompt
	// references pointing into a hidden directory are rejected.
	HiddenDirs []string
	// SSEReplayLimit bounds the frames retained per stream key for reconnect
	// replay. Zero means DefaultReplayLimit; a negative value disables
	// retention.
	SSEReplayLimit int
}

// DefaultConfig mirrors the env defaults.
func DefaultConfig() Config {
	return Config{
		AgentURL:           "ws://127.0.0.1:8618/acp",
		QueryTimeout:       30 * time.Minute,
		ACPIldeTimeout:     defaultQueryTimeout,
		MaxConcurrentTurns: 64,
		SSEReplayLimit:     DefaultReplayLimit,
	}
}

const defaultQueryTimeout = 30 * time.Minute

// replayLimit normalizes a configured replay bound: zero (unset) means the
// default, a negative value disables retention.
func replayLimit(configured int) int {
	if configured == 0 {
		return DefaultReplayLimit
	}
	return configured
}

// Manager drives agent turns for all sessions.
type Manager struct {
	store       *store.Store
	broadcaster *Broadcaster
	config      Config
	gate        *gate
	// turnSlots bounds service-wide concurrent turns (nil = unlimited).
	turnSlots chan struct{}

	// onTurnFinished is invoked (in its own goroutine) after every
	// completed or failed turn — used for vector-memory indexing and any
	// future turn-derived features (e.g. title generation).
	onTurnFinished func(workspaceID, sessionID string, info TurnFinishInfo)

	mu            sync.RWMutex
	lastCompleted map[string]string // sessionID → last assistant reply (SSE replay)
}

// TurnFinishInfo carries the turn outcome to the finished-turn observer.
type TurnFinishInfo struct {
	Status    string // "completed" | "failed"
	Content   string // assistant reply (completed turns)
	Err       string // internal error detail (failed turns)
	ElapsedMs int64
}

// NewManager constructs the session manager.
func NewManager(st *store.Store, cfg Config) *Manager {
	if cfg.AgentURL == "" {
		cfg = DefaultConfig()
	}
	m := &Manager{
		store:         st,
		broadcaster:   NewBroadcasterWithReplay(replayLimit(cfg.SSEReplayLimit)),
		config:        cfg,
		gate:          newGate(),
		lastCompleted: make(map[string]string),
	}
	if cfg.MaxConcurrentTurns > 0 {
		m.turnSlots = make(chan struct{}, cfg.MaxConcurrentTurns)
	}
	return m
}

// TryAcquireTurnSlot reserves one service-wide turn slot (non-blocking).
// Release with releaseTurnSlot. Always true when unbounded.
func (m *Manager) TryAcquireTurnSlot() bool {
	if m.turnSlots == nil {
		return true
	}
	select {
	case m.turnSlots <- struct{}{}:
		return true
	default:
		return false
	}
}

// releaseTurnSlot returns a slot taken by TryAcquireTurnSlot.
func (m *Manager) releaseTurnSlot() {
	if m.turnSlots == nil {
		return
	}
	select {
	case <-m.turnSlots:
	default:
	}
}

// Broadcaster exposes the event fan-out (for the SSE endpoint).
func (m *Manager) Broadcaster() *Broadcaster { return m.broadcaster }

// SetTurnFinishedObserver registers the post-turn hook (vector-memory
// indexing, title generation, ...). Call once at startup before serving
// traffic.
func (m *Manager) SetTurnFinishedObserver(fn func(workspaceID, sessionID string, info TurnFinishInfo)) {
	m.onTurnFinished = fn
}

// notifyTurnFinished fans out the post-turn hook off the turn goroutine.
func (m *Manager) notifyTurnFinished(workspaceID, sessionID string, info TurnFinishInfo) {
	if fn := m.onTurnFinished; fn != nil {
		go func() {
			defer func() {
				if r := recover(); r != nil {
					log.Printf("[turn] turn-finished observer panic: %v", r)
				}
			}()
			fn(workspaceID, sessionID, info)
		}()
	}
}

// IsTurnActive reports whether a turn is in flight for the session.
func (m *Manager) IsTurnActive(sessionID string) bool { return m.gate.IsActive(sessionID) }

// CancelTurn cancels the in-flight turn, if any.
func (m *Manager) CancelTurn(sessionID string) bool {
	active := m.gate.IsActive(sessionID)
	if active {
		m.broadcast(sessionID, Event{Type: "status", Data: "cancelling"})
	}
	_ = m.gate.Cancel(sessionID)
	return active
}

// TryReplayCompleted returns the last completed assistant payload for late
// SSE subscribers.
func (m *Manager) TryReplayCompleted(sessionID string) (string, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	content, ok := m.lastCompleted[sessionID]
	return content, ok && content != ""
}

// ForgetCompleted drops the in-memory SSE replay cache. Reset/delete must call
// it, otherwise a late subscriber could replay a reply from a transcript that
// no longer exists.
func (m *Manager) ForgetCompleted(sessionID string) {
	m.mu.Lock()
	delete(m.lastCompleted, sessionID)
	m.mu.Unlock()
}

// ImageAttachment is one base64 image bound to a prompt.
type ImageAttachment struct {
	MimeType string
	Data     string
}

// StartTurn reserves sessionID and launches one agent turn in the
// background. ErrQueryBusy if a turn is already running on this session;
// ErrWorkspaceBusy if one is running on the workspace (single-writer sync
// contract); ErrTooManyTurns if the service-wide concurrency limit is
// reached. Attachment and reference limits are enforced here (single choke
// point for API paths).
func (m *Manager) StartTurn(sessionID, workspaceID, message string, images []ImageAttachment, refs []Reference, hints *TurnHints) error {
	if err := ValidateImageAttachments(images); err != nil {
		return err
	}
	refs, err := ValidateReferences(refs, m.config.HiddenDirs)
	if err != nil {
		return err
	}
	if !m.TryAcquireTurnSlot() {
		return ErrTooManyTurns
	}
	ctx, cancel := context.WithCancel(context.Background())
	if err := m.gate.Acquire(sessionID, cancel, nil); err != nil {
		cancel()
		m.releaseTurnSlot()
		return ErrQueryBusy
	}
	if !m.gate.TryAcquireWorkspace(workspaceID) {
		cancel()
		m.gate.Release(sessionID)
		m.releaseTurnSlot()
		return ErrWorkspaceBusy
	}
	m.mu.Lock()
	delete(m.lastCompleted, sessionID)
	m.mu.Unlock()

	go func() {
		defer m.releaseTurnSlot()
		// The workspace reservation spans the whole turn goroutine (the
		// session gate is released inside runTurn on its various exit
		// paths; the workspace key must outlive them all).
		defer m.gate.ReleaseWorkspace(workspaceID)
		m.runTurn(ctx, sessionID, workspaceID, message, images, refs, hints)
		cancel()
	}()
	return nil
}

// runTurn executes one reserved turn end-to-end: dial, resume/create ACP
// session, prompt, stream updates, persist + broadcast on completion/failure.
// The gate reservation for sessionID must already be held; it is released here.
func (m *Manager) runTurn(ctx context.Context, sessionID, workspaceID, message string, images []ImageAttachment, refs []Reference, hints *TurnHints) {
	startedAt := time.Now()

	rec, err := m.store.GetSessionAnyOwner(ctx, sessionID)
	if err != nil {
		log.Printf("[turn] session %s vanished before turn: %v", sessionID, err)
		m.gate.Release(sessionID)
		return
	}
	storedAcpSession := usableStoredSessionID(rec.AcpsessionID)
	_ = m.store.SetSessionStatus(ctx, "running", sessionID)
	m.broadcast(sessionID, Event{Type: "status", Data: "running"})
	_ = m.store.AppendMessage(context.Background(), workspaceID, sessionID, "user", message, nil)

	timeoutCtx, cancel := context.WithTimeout(ctx, turnTimeout(m.config.QueryTimeout))
	defer cancel()
	m.gate.ReplaceCancel(sessionID, cancel)

	outcome := &turnOutcome{}
	conn, err := m.dialTurn(timeoutCtx, storedAcpSession, workspaceID, sessionID, outcome)
	if err != nil {
		m.finishFailedTurn(sessionID, workspaceID, startedAt, err)
		return
	}
	defer conn.Close()
	m.gate.SetSendCancel(sessionID, func(c context.Context) error { return conn.Cancel() })

	if storedAcpSession == "" {
		if err := m.store.RecordAgentSession(context.Background(), sessionID, conn.SessionID); err != nil {
			log.Printf("[turn] persist acp session id failed for %s: %v", sessionID, err)
		}
	}

	resp, promptErr := conn.Prompt(timeoutCtx,
		BuildPromptBlocks(message, images, refs, hints), PromptMeta(hints, refs))
	if promptErr != nil {
		switch {
		case errors.Is(promptErr, context.Canceled) || errors.Is(timeoutCtx.Err(), context.Canceled):
			// User cancel: CancelTurn already broadcast the cancelling status.
			log.Printf("[turn] cancelled sessionID=%s", sessionID)
			m.gate.Release(sessionID)
			_ = m.store.SetSessionStatus(context.Background(), "idle", sessionID)
			m.broadcast(sessionID, Event{Type: "error", Data: MarshalQueryErrorPayload(context.Canceled)})
			return
		case errors.Is(promptErr, context.DeadlineExceeded) || errors.Is(timeoutCtx.Err(), context.DeadlineExceeded):
			promptErr = ErrQueryTimeout
		}
		_ = conn.Cancel()
		m.finishFailedTurn(sessionID, workspaceID, startedAt, promptErr)
		return
	}

	if resp.StopReason == acpsdk.StopReasonCancelled {
		m.gate.Release(sessionID)
		_ = m.store.SetSessionStatus(context.Background(), "idle", sessionID)
		m.broadcast(sessionID, Event{Type: "error", Data: MarshalQueryErrorPayload(context.Canceled)})
		return
	}

	content := strings.TrimSpace(outcome.finalContent())
	if content == "" {
		err := fmt.Errorf("turn ended (%s) with no assistant content", resp.StopReason)
		m.finishFailedTurn(sessionID, workspaceID, startedAt, err)
		return
	}

	elapsedMs := time.Since(startedAt).Milliseconds()
	m.mu.Lock()
	m.lastCompleted[sessionID] = content
	m.mu.Unlock()
	meta := map[string]interface{}{
		"started_at":   startedAt.UTC().Format(time.RFC3339),
		"completed_at": time.Now().UTC().Format(time.RFC3339),
		"duration_ms":  elapsedMs,
		"status":       "completed",
	}
	// A pause turn carries its structured envelope here so a client that
	// reloads the transcript can rebuild the options widget without replaying
	// the stream. Stored as raw JSON: flowspace does not parse the envelope.
	if c := outcome.lastClarification(); c != "" {
		meta["clarification"] = json.RawMessage(c)
	}
	_ = m.store.AppendMessage(context.Background(), workspaceID, sessionID, "assistant", content, meta)
	_ = m.store.TouchSession(context.Background(), sessionID)
	_ = m.store.SetSessionStatus(context.Background(), "idle", sessionID)
	m.gate.Release(sessionID)
	m.broadcast(sessionID, Event{Type: "complete", Data: content})
	m.notifyTurnFinished(workspaceID, sessionID, TurnFinishInfo{Status: "completed", Content: content, ElapsedMs: elapsedMs})
	log.Printf("[turn] complete sessionID=%s acp=%s elapsedMs=%d replyLen=%d",
		sessionID, conn.SessionID, elapsedMs, len(content))
}

func (m *Manager) dialTurn(ctx context.Context, storedAcpSession, workspaceID, sessionID string, outcome *turnOutcome) (*hostacp.Conn, error) {
	return hostacp.DialConn(ctx, m.config.AgentURL, storedAcpSession, workspaceCwd(workspaceID),
		m.streamHandler(sessionID, outcome), m.config.ACPIldeTimeout)
}

// streamHandler builds the session/update callback shared by chat turns and
// one-shot tasks: thinking steps are surfaced, tool activity resets the
// message run (the run after the last tool boundary is the final reply),
// and message deltas are streamed to subscribers of key (session or task id).
// Only user-visible narration feeds the thought fallback: engine progress
// thoughts (`_meta` payload) and tool status lines must never become the
// assistant reply of a turn that produced no message chunk.
func (m *Manager) streamHandler(key string, outcome *turnOutcome) func(context.Context, acpsdk.SessionNotification) error {
	return func(_ context.Context, n acpsdk.SessionNotification) error {
		internalProgress := hostacp.IsInternalProgressThought(&n.Update)
		if step := hostacp.ThinkingStepFromUpdate(&n.Update); step != "" && !internalProgress {
			m.broadcast(key, Event{Type: "thinking_step", Data: step + "\n"})
		}
		if thought := hostacp.UserVisibleThoughtFromUpdate(&n.Update); thought != "" {
			outcome.recordThought(thought)
		}
		// A clarification chunk is an agent_message_chunk carrying an embedded
		// resource instead of text. It is a pause, not answer content: it must
		// not be folded into `content`, must not reset the message run, and
		// must not be treated as a tool boundary — so it returns before the
		// delta branch. The body is broadcast verbatim; flowspace never parses
		// the envelope.
		if body, ok := hostacp.ClarificationFromUpdate(&n.Update); ok {
			outcome.recordClarification(body)
			m.broadcast(key, Event{Type: "clarification", Data: body})
			return nil
		}
		if hostacp.IsToolBoundaryUpdate(&n.Update) {
			outcome.resetRun()
		}
		outcome.beginMessage(hostacp.MessageIDFromUpdate(&n.Update))
		if delta := hostacp.MessageDeltaFromUpdate(&n.Update); delta != "" {
			outcome.appendDelta(delta)
			m.broadcast(key, Event{Type: "delta", Data: delta})
		}
		return nil
	}
}

// finishFailedTurn persists the failure (with execution metadata),
// broadcasts the structured error payload, and releases the gate.
func (m *Manager) finishFailedTurn(sessionID, workspaceID string, startedAt time.Time, err error) {
	elapsedMs := time.Since(startedAt).Milliseconds()
	_ = m.store.AppendMessage(context.Background(), workspaceID, sessionID, "error", err.Error(), map[string]interface{}{
		"started_at":    startedAt.UTC().Format(time.RFC3339),
		"duration_ms":   elapsedMs,
		"status":        "failed",
		"error_message": err.Error(),
	})
	_ = m.store.SetSessionStatus(context.Background(), "failed", sessionID)
	m.gate.Release(sessionID)
	m.broadcast(sessionID, Event{Type: "error", Data: MarshalQueryErrorPayload(err)})
	m.notifyTurnFinished(workspaceID, sessionID, TurnFinishInfo{Status: "failed", Err: err.Error(), ElapsedMs: elapsedMs})
	log.Printf("[turn] failed sessionID=%s err=%v", sessionID, err)
}

// usableStoredSessionID treats blank or "pending-*" placeholder ids as
// absent (ported from flowspace acp_turn.go).
func usableStoredSessionID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "pending-") {
		return ""
	}
	return id
}

func (m *Manager) broadcast(sessionID string, ev Event) {
	m.broadcaster.Broadcast(sessionID, ev)
}

// workspaceCwd derives the ACP session cwd: the workspace id doubles as the
// engine-side sync key (single-segment whitelist id).
func workspaceCwd(workspaceID string) string {
	if strings.TrimSpace(workspaceID) == "" {
		return "."
	}
	return workspaceID
}

// turnTimeout resolves the per-turn deadline, falling back to the default.
func turnTimeout(d time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return defaultQueryTimeout
}
