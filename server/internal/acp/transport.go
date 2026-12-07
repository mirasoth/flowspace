package acp

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// WebSocket ⇄ NDJSON transport for acp-go-sdk.
//
// The SDK's JSON-RPC Connection is line-delimited: it writes one complete JSON
// message + '\n' per Write call under an internal mutex, and reads with a
// bufio.Scanner over the reader. flowjet's ACP WebSocket (/acp) frames exactly
// one JSON-RPC message per text frame. The adapters below bridge the two
// framings. (Extracted from flowspace backend internal/agent/acp_transport.go.)

// newTransportAdapters binds one effective ACP silence budget to the reader
// and writer of a single WebSocket (RFC-001 INV-2).
func newTransportAdapters(conn *websocket.Conn, idleTimeout time.Duration) (*wsJSONWriter, *wsJSONReader) {
	return &wsJSONWriter{conn: conn, idleTimeout: idleTimeout},
		&wsJSONReader{conn: conn, idleTimeout: idleTimeout}
}

// wsJSONWriter converts each Write (one JSON message + '\n' from the SDK)
// into a single WebSocket text frame.
type wsJSONWriter struct {
	conn        *websocket.Conn
	wmu         sync.Mutex
	idleTimeout time.Duration
}

func (w *wsJSONWriter) Write(p []byte) (int, error) {
	msg := strings.TrimRight(string(p), "\n")
	if strings.TrimSpace(msg) == "" {
		return len(p), nil
	}
	w.wmu.Lock()
	defer w.wmu.Unlock()
	if err := w.conn.SetWriteDeadline(time.Now().Add(w.idleTimeout)); err != nil {
		return 0, err
	}
	if err := w.conn.WriteMessage(websocket.TextMessage, []byte(msg)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// wsJSONReader serves WebSocket text frames to the SDK's line scanner.
type wsJSONReader struct {
	conn *websocket.Conn

	mu          sync.Mutex
	buf         []byte
	eof         bool
	readErr     error
	idleTimeout time.Duration
}

func (r *wsJSONReader) Read(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for {
		if len(r.buf) > 0 {
			n := copy(p, r.buf)
			r.buf = r.buf[n:]
			return n, nil
		}
		if r.eof {
			return 0, r.readErr
		}
		_ = r.conn.SetReadDeadline(time.Now().Add(r.idleTimeout))
		msgType, data, err := r.conn.ReadMessage()
		if err != nil {
			r.eof = true
			if websocket.IsCloseError(err, websocket.CloseNormalClosure, websocket.CloseGoingAway, websocket.CloseNoStatusReceived) {
				r.readErr = io.EOF
			} else {
				r.readErr = err
			}
			if len(r.buf) == 0 {
				return 0, r.readErr
			}
			continue
		}
		if msgType != websocket.TextMessage {
			continue // binary frames are ignored
		}
		r.buf = append(r.buf, data...)
		r.buf = append(r.buf, '\n')
	}
}

// WriteClose sends the ws close frame through the same write mutex as data
// frames, then drops the TCP conn. Safe to call concurrently with Write.
func (w *wsJSONWriter) WriteClose() {
	if w == nil || w.conn == nil {
		return
	}
	w.wmu.Lock()
	defer w.wmu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(w.idleTimeout))
	_ = w.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
	_ = w.conn.Close()
}

// Dial opens an ACP WebSocket connection with bounded exponential retries.
func Dial(ctx context.Context, url string, attempts int, backoff time.Duration) (*websocket.Conn, error) {
	if attempts <= 0 {
		attempts = 1
	}
	if backoff <= 0 {
		backoff = 250 * time.Millisecond
	}
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
			backoff *= 2
		}
		conn, _, err := websocket.DefaultDialer.Dial(url, nil)
		if err == nil {
			return conn, nil
		}
		lastErr = fmt.Errorf("connect to acp agent %s: %w", url, err)
	}
	return nil, lastErr
}
