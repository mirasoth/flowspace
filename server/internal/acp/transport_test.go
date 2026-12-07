package acp

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// newDelayedACPWebSocket starts a real WebSocket endpoint that sends one text
// frame after delay, exercising the adapter's read deadline without flowjet.
func newDelayedACPWebSocket(t *testing.T, delay time.Duration, payload string) *websocket.Conn {
	t.Helper()
	// The test client dials without an Origin header; keep the endpoint
	// restricted to that local, non-browser client.
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		return r.Header.Get("Origin") == ""
	}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		time.Sleep(delay)
		_ = conn.WriteMessage(websocket.TextMessage, []byte(payload))
	}))
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial test websocket: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestWSJSONReaderRespectsIdleTimeout(t *testing.T) {
	t.Run("long budget accepts a late frame", func(t *testing.T) {
		conn := newDelayedACPWebSocket(t, 200*time.Millisecond, "hello")
		_, reader := newTransportAdapters(conn, time.Second)
		buf := make([]byte, 64)
		n, err := reader.Read(buf)
		if err != nil {
			t.Fatalf("Read with sufficient budget: %v", err)
		}
		if got := string(buf[:n]); got != "hello\n" {
			t.Fatalf("Read = %q, want %q", got, "hello\n")
		}
	})

	t.Run("short budget produces a deadline error", func(t *testing.T) {
		conn := newDelayedACPWebSocket(t, 400*time.Millisecond, "hello")
		_, reader := newTransportAdapters(conn, 100*time.Millisecond)
		buf := make([]byte, 64)
		_, err := reader.Read(buf)
		if err == nil {
			t.Fatal("Read with insufficient budget returned no error")
		}
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Fatalf("want a deadline error, got %T: %v", err, err)
		}
	})
}

func TestTransportAdaptersShareIdleTimeout(t *testing.T) {
	conn := newDelayedACPWebSocket(t, 0, "hello")
	want := 750 * time.Millisecond
	writer, reader := newTransportAdapters(conn, want)
	if writer.idleTimeout != want || reader.idleTimeout != want {
		t.Fatalf("reader/writer budgets differ: writer=%s reader=%s",
			writer.idleTimeout, reader.idleTimeout)
	}
}
