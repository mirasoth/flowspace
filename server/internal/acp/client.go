// Package acp provides the ACP (Agent Client Protocol) client used to drive
// agent sessions on an ACP agent (flowjet). Extracted and generalized from
// the flowspace backend agent package.
package acp

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/coder/acp-go-sdk"

	"github.com/mirasoth/flowspace/internal/version"
)

// Dial/handshake constants: bounded retries with exponential backoff.
const (
	dialAttempts = 8
	dialBackoff  = 250 * time.Millisecond
	initTimeout  = 120 * time.Second
	sessionTO    = 120 * time.Second
)

var errMethodUnsupported = errors.New("method not supported by flowspace acp client")

// SessionUpdateFunc receives every inbound session/update notification.
type SessionUpdateFunc func(ctx context.Context, notification acp.SessionNotification) error

// clientImpl adapts update callbacks into the SDK acp.Client interface.
// Only SessionUpdate is expected from flowjet; fs/terminal/permission calls
// get safe default answers so a generic ACP agent cannot stall a turn.
type clientImpl struct {
	onUpdate SessionUpdateFunc
}

func (c *clientImpl) SessionUpdate(ctx context.Context, params acp.SessionNotification) error {
	if c.onUpdate == nil {
		return nil
	}
	return c.onUpdate(ctx, params)
}

// RequestPermission auto-selects an allow option (allow_always preferred)
// so unattended turns proceed.
func (c *clientImpl) RequestPermission(_ context.Context, params acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error) {
	for _, kind := range []acp.PermissionOptionKind{acp.PermissionOptionKindAllowAlways, acp.PermissionOptionKindAllowOnce} {
		for _, opt := range params.Options {
			if opt.Kind == kind {
				return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(opt.OptionId)}, nil
			}
		}
	}
	if len(params.Options) > 0 {
		return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeSelected(params.Options[0].OptionId)}, nil
	}
	return acp.RequestPermissionResponse{Outcome: acp.NewRequestPermissionOutcomeCancelled()}, nil
}

func (c *clientImpl) ReadTextFile(_ context.Context, _ acp.ReadTextFileRequest) (acp.ReadTextFileResponse, error) {
	return acp.ReadTextFileResponse{}, errMethodUnsupported
}

func (c *clientImpl) WriteTextFile(_ context.Context, _ acp.WriteTextFileRequest) (acp.WriteTextFileResponse, error) {
	return acp.WriteTextFileResponse{}, errMethodUnsupported
}

func (c *clientImpl) CreateTerminal(_ context.Context, _ acp.CreateTerminalRequest) (acp.CreateTerminalResponse, error) {
	return acp.CreateTerminalResponse{}, errMethodUnsupported
}

func (c *clientImpl) KillTerminal(_ context.Context, _ acp.KillTerminalRequest) (acp.KillTerminalResponse, error) {
	return acp.KillTerminalResponse{}, errMethodUnsupported
}

func (c *clientImpl) TerminalOutput(_ context.Context, _ acp.TerminalOutputRequest) (acp.TerminalOutputResponse, error) {
	return acp.TerminalOutputResponse{}, errMethodUnsupported
}

func (c *clientImpl) ReleaseTerminal(_ context.Context, _ acp.ReleaseTerminalRequest) (acp.ReleaseTerminalResponse, error) {
	return acp.ReleaseTerminalResponse{}, errMethodUnsupported
}

func (c *clientImpl) WaitForTerminalExit(_ context.Context, _ acp.WaitForTerminalExitRequest) (acp.WaitForTerminalExitResponse, error) {
	return acp.WaitForTerminalExitResponse{}, errMethodUnsupported
}

// Conn is one ACP agent connection: a WebSocket + SDK client-side
// connection with an established ACP session. One connection per concurrent
// turn — no shared-connection head-of-line blocking.
type Conn struct {
	writer    *wsJSONWriter
	conn      *acp.ClientSideConnection
	SessionID string
	AgentName string
}

// DialConn dials the agent, performs the ACP initialize handshake, and
// establishes a session: a stored sessionID is resumed via session/load
// (falling back to session/new), otherwise a new session is created with the
// given cwd. The workspace ID used as cwd keys engine-side sync and sandbox
// isolation. idleTimeout is the effective ACP silence budget (RFC-001 INV-2/3).
func DialConn(ctx context.Context, url string, storedSessionID, cwd string, onUpdate SessionUpdateFunc, idleTimeout time.Duration) (*Conn, error) {
	if idleTimeout <= 0 {
		return nil, fmt.Errorf("acp idle timeout must be positive: %s", idleTimeout)
	}
	impl := &clientImpl{onUpdate: onUpdate}
	ws, err := Dial(ctx, url, dialAttempts, dialBackoff)
	if err != nil {
		return nil, err
	}
	writer, reader := newTransportAdapters(ws, idleTimeout)
	conn := acp.NewClientSideConnection(impl, writer, reader)

	initCtx, cancel := context.WithTimeout(ctx, initTimeout)
	defer cancel()
	initResp, err := conn.Initialize(initCtx, acp.InitializeRequest{
		ClientInfo: &acp.Implementation{
			Name:    version.Name,
			Title:   strPtr(version.Name),
			Version: version.Version,
		},
		ProtocolVersion: acp.ProtocolVersionNumber,
	})
	if err != nil {
		writer.WriteClose()
		return nil, wrapOp("initialize", err)
	}

	ac := &Conn{writer: writer, conn: conn}
	if initResp.AgentInfo != nil {
		ac.AgentName = initResp.AgentInfo.Name
	}

	sessionCtx, cancelSession := context.WithTimeout(ctx, sessionTO)
	defer cancelSession()
	sessionID, err := ensureSession(sessionCtx, conn, storedSessionID, cwd)
	if err != nil {
		writer.WriteClose()
		return nil, err
	}
	ac.SessionID = sessionID
	return ac, nil
}

// Prompt sends the turn content and blocks until the agent finishes.
func (a *Conn) Prompt(ctx context.Context, blocks []acp.ContentBlock, meta map[string]interface{}) (acp.PromptResponse, error) {
	resp, err := a.conn.Prompt(ctx, acp.PromptRequest{
		SessionId: acp.SessionId(a.SessionID),
		Prompt:    blocks,
		Meta:      meta,
	})
	if err != nil {
		return acp.PromptResponse{}, wrapOp("session/prompt", err)
	}
	return resp, nil
}

// Cancel asks the agent to stop the in-flight turn (notification; no reply).
func (a *Conn) Cancel() error {
	if a == nil || a.conn == nil {
		return nil
	}
	cancelCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := a.conn.Cancel(cancelCtx, acp.CancelNotification{SessionId: acp.SessionId(a.SessionID)}); err != nil {
		return wrapOp("session/cancel", err)
	}
	return nil
}

// Close releases the WebSocket (close frame under the write mutex).
func (a *Conn) Close() {
	if a == nil {
		return
	}
	a.writer.WriteClose()
}

// ensureSession resumes storedSessionID via session/load when possible,
// otherwise creates a fresh session.
func ensureSession(ctx context.Context, conn *acp.ClientSideConnection, storedSessionID, cwd string) (string, error) {
	if id := strings.TrimSpace(storedSessionID); id != "" {
		_, err := conn.LoadSession(ctx, acp.LoadSessionRequest{
			Cwd:        cwd,
			McpServers: []acp.McpServer{},
			SessionId:  acp.SessionId(id),
		})
		if err == nil {
			return id, nil
		}
		log.Printf("[acp] session/load %s failed (%v); creating new session", id, err)
	}
	resp, err := conn.NewSession(ctx, acp.NewSessionRequest{
		Cwd:        cwd,
		McpServers: []acp.McpServer{},
	})
	if err != nil {
		return "", wrapOp("session/new", err)
	}
	return string(resp.SessionId), nil
}

func strPtr(s string) *string { return &s }

// wrapOp annotates a JSON-RPC/transport failure with the ACP method name.
func wrapOp(op string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s to acp agent: %w", op, err)
}
