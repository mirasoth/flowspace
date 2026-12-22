package server

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/mirasoth/flowspace/internal/session"
)

func TestParseLastEventID(t *testing.T) {
	cases := map[string]int64{
		"":        0,
		"   ":     0,
		"12":      12,
		" 12 ":    12,
		"0":       0,
		"-3":      0,
		"abc":     0,
		"12.5":    0,
		"9999999": 9999999,
	}
	for raw, want := range cases {
		if got := parseLastEventID(raw); got != want {
			t.Fatalf("parseLastEventID(%q) = %d, want %d", raw, got, want)
		}
	}
}

// A frame with an id must carry an `id:` line before `event:`; a synthetic
// frame (id 0) must not.
func TestWriteSSEEventEmitsIdOnlyForAssignedFrames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.GET("/one", func(c *gin.Context) {
		writeSSEEvent(c, session.Event{Type: "delta", Data: "x", ID: 7})
		c.Writer.Flush()
	})
	engine.GET("/zero", func(c *gin.Context) {
		writeSSEEvent(c, session.Event{Type: "status", Data: "running"})
		c.Writer.Flush()
	})
	srv := httptest.NewServer(engine)
	defer srv.Close()

	withID := readOneFrame(t, srv.URL+"/one")
	if len(withID) != 3 || withID[0] != "id: 7" || withID[1] != "event: delta" {
		t.Fatalf("frame with id = %q", withID)
	}

	withoutID := readOneFrame(t, srv.URL+"/zero")
	if len(withoutID) != 2 || withoutID[0] != "event: status" {
		t.Fatalf("frame without id = %q", withoutID)
	}
}

func readOneFrame(t *testing.T, url string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	return readSSEFrame(t, bufio.NewReader(resp.Body))
}

// A live frame whose id is not greater than the cursor was already delivered by
// the replay snapshot and must be skipped.
func TestStreamSSEEventsFromSkipsFramesAtOrBelowCursor(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ch := make(chan session.Event, 4)
	ch <- session.Event{Type: "delta", Data: "two", ID: 2}
	ch <- session.Event{Type: "complete", Data: "done", ID: 3}

	engine := gin.New()
	engine.GET("/events", func(c *gin.Context) {
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Flush()
		streamSSEEventsFrom(c, ch, time.Hour, 2)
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
	reader := bufio.NewReader(resp.Body)

	frame := readSSEFrame(t, reader)
	if !frameContains(frame, "event: complete") || !frameContains(frame, "id: 3") {
		t.Fatalf("first frame = %q, want the id-3 complete (id 2 must be skipped)", frame)
	}
}

// Reconnect with a cursor: the missed frames arrive first, then live frames
// continue with ids that never repeat.
func TestReconnectReplaysMissedFramesThenStreamsLive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	b := session.NewBroadcaster()
	b.Broadcast("s1", session.Event{Type: "delta", Data: "one"})
	b.Broadcast("s1", session.Event{Type: "delta", Data: "two"})

	replay, ch := b.SubscribeFrom("s1", 1)
	if len(replay) != 1 || replay[0].ID != 2 {
		t.Fatalf("replay = %+v, want frame 2", replay)
	}

	engine := gin.New()
	engine.GET("/events", func(c *gin.Context) {
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		c.Writer.Flush()
		for _, ev := range replay {
			if !writeSSEEvent(c, ev) {
				return
			}
		}
		streamSSEEventsFrom(c, ch, time.Hour, 2)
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
	reader := bufio.NewReader(resp.Body)

	first := readSSEFrame(t, reader)
	if !frameContains(first, "id: 2") || !frameContains(first, `data: "two"`) {
		t.Fatalf("replayed frame = %q", first)
	}

	b.Broadcast("s1", session.Event{Type: "complete", Data: "done"})
	next := frameWithEvent(t, reader, "complete")
	if !frameContains(next, "id: 3") {
		t.Fatalf("live frame = %q, want id 3", next)
	}
}
