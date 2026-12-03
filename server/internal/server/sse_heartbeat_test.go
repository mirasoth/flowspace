package server

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mirasoth/flowspace/internal/session"
)

// readSSEFrame reads one SSE frame: all lines up to the blank terminator.
func readSSEFrame(t *testing.T, r *bufio.Reader) []string {
	t.Helper()
	var frame []string
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("read SSE line: %v", err)
		}
		line = strings.TrimRight(line, "\n")
		if line == "" {
			return frame
		}
		frame = append(frame, line)
	}
}

// frameWithEvent skips comment heartbeats until the named event frame arrives.
func frameWithEvent(t *testing.T, r *bufio.Reader, event string) []string {
	t.Helper()
	for i := 0; i < 200; i++ {
		frame := readSSEFrame(t, r)
		if frameContains(frame, "event: "+event) {
			return frame
		}
	}
	t.Fatalf("no %q event frame after 200 frames", event)
	return nil
}

func frameContains(lines []string, want string) bool {
	for _, line := range lines {
		if line == want {
			return true
		}
	}
	return false
}

func TestSSEHeartbeatKeepsSilentStreamWarm(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ch := make(chan session.Event, 4)
	engine := gin.New()
	engine.GET("/events", func(c *gin.Context) {
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Flush()
		streamSSEEvents(c, ch, 10*time.Millisecond)
	})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if got := resp.Header.Get("Content-Type"); got != "text/event-stream" {
		t.Fatalf("content-type = %q", got)
	}

	reader := bufio.NewReader(resp.Body)
	// Nothing was published to ch: the first frame must be a comment heartbeat.
	frame := readSSEFrame(t, reader)
	if len(frame) != 1 || !strings.HasPrefix(frame[0], ":") {
		t.Fatalf("first frame = %q, want a single comment heartbeat", frame)
	}
	if strings.Contains(frame[0], "id:") || strings.HasPrefix(frame[0], "event:") {
		t.Fatalf("heartbeat must not carry event semantics: %q", frame[0])
	}

	// Real events still arrive on the same warm stream, with quoted data.
	ch <- session.Event{Type: "delta", Data: "partial"}
	delta := frameWithEvent(t, reader, "delta")
	if !frameContains(delta, `data: "partial"`) {
		t.Fatalf("delta frame = %q", delta)
	}
	ch <- session.Event{Type: "complete", Data: "done"}
	complete := frameWithEvent(t, reader, "complete")
	if !frameContains(complete, `data: "done"`) {
		t.Fatalf("complete frame = %q", complete)
	}
}

func TestWithSSEHeartbeat(t *testing.T) {
	s := New(nil, 0)
	if got := s.sseHeartbeatInterval(); got != DefaultSSEHeartbeat {
		t.Fatalf("default = %v, want %v", got, DefaultSSEHeartbeat)
	}
	s.WithSSEHeartbeat(25 * time.Millisecond)
	if got := s.sseHeartbeatInterval(); got != 25*time.Millisecond {
		t.Fatalf("override = %v", got)
	}
	s.WithSSEHeartbeat(0)
	if got := s.sseHeartbeatInterval(); got != 25*time.Millisecond {
		t.Fatalf("non-positive override must be ignored, got %v", got)
	}
}
