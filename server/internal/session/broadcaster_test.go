package session

import (
	"testing"
	"time"
)

func drain(ch <-chan Event) []Event {
	var out []Event
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func TestBroadcastAssignsMonotonicIdsPerKey(t *testing.T) {
	b := NewBroadcaster()

	b.Broadcast("s1", Event{Type: "delta", Data: "a"})
	b.Broadcast("s1", Event{Type: "delta", Data: "b"})
	b.Broadcast("s2", Event{Type: "delta", Data: "other"})

	_, ch1 := b.SubscribeFrom("s1", 0)
	_, ch2 := b.SubscribeFrom("s2", 0)

	// Zero cursor means live-only, so nothing is replayed here.
	if got := drain(ch1); len(got) != 0 {
		t.Fatalf("zero cursor replayed %d frames", len(got))
	}
	if got := drain(ch2); len(got) != 0 {
		t.Fatalf("zero cursor replayed %d frames for s2", len(got))
	}

	b.Broadcast("s1", Event{Type: "complete", Data: "done"})
	live := drain(ch1)
	if len(live) != 1 {
		t.Fatalf("live frames = %d, want 1", len(live))
	}
	if live[0].ID != 3 {
		t.Fatalf("s1 frame id = %d, want 3 (ids are per key)", live[0].ID)
	}

	b.Broadcast("s2", Event{Type: "complete", Data: "done"})
	live2 := drain(ch2)
	if len(live2) != 1 || live2[0].ID != 2 {
		t.Fatalf("s2 frame ids = %+v, want a single frame with id 2", live2)
	}
}

func TestSubscribeFromReplaysOnlyFramesAfterCursor(t *testing.T) {
	b := NewBroadcaster()
	b.Broadcast("s1", Event{Type: "delta", Data: "1"})
	b.Broadcast("s1", Event{Type: "delta", Data: "2"})
	b.Broadcast("s1", Event{Type: "complete", Data: "3"})

	replay, ch := b.SubscribeFrom("s1", 1)
	if len(replay) != 2 {
		t.Fatalf("replay = %d frames, want 2", len(replay))
	}
	if replay[0].ID != 2 || replay[1].ID != 3 {
		t.Fatalf("replay ids = %d,%d want 2,3", replay[0].ID, replay[1].ID)
	}
	if replay[0].Data != "2" || replay[1].Type != "complete" {
		t.Fatalf("replay payload = %+v", replay)
	}
	if got := drain(ch); len(got) != 0 {
		t.Fatalf("replay leaked into the live channel: %+v", got)
	}
}

func TestSubscribeFromDeliversLiveFramesOnceAfterReplay(t *testing.T) {
	b := NewBroadcaster()
	b.Broadcast("s1", Event{Type: "delta", Data: "1"})

	replay, ch := b.SubscribeFrom("s1", 0)
	b.Broadcast("s1", Event{Type: "delta", Data: "2"})

	if len(replay) != 0 {
		t.Fatalf("zero cursor replayed %+v", replay)
	}
	live := drain(ch)
	if len(live) != 1 || live[0].ID != 2 {
		t.Fatalf("live = %+v, want exactly frame 2", live)
	}
}

func TestReplayRingEvictsOldestAndLossIsDetectable(t *testing.T) {
	b := NewBroadcasterWithReplay(2)
	for _, data := range []string{"1", "2", "3"} {
		b.Broadcast("s1", Event{Type: "delta", Data: data})
	}

	replay, _ := b.SubscribeFrom("s1", 1)
	if len(replay) != 2 {
		t.Fatalf("replay = %d frames, want the retained tail of 2", len(replay))
	}
	if replay[0].ID != 2 {
		t.Fatalf("first replayed id = %d, want 2", replay[0].ID)
	}

	// A cursor older than the retained window still gets the tail, and the gap
	// is visible: the first replayed id is greater than afterID+1.
	replay, _ = b.SubscribeFrom("s1", 0)
	if len(replay) != 0 {
		t.Fatalf("zero cursor must not replay, got %+v", replay)
	}
	b2 := NewBroadcasterWithReplay(2)
	for _, data := range []string{"1", "2", "3", "4"} {
		b2.Broadcast("s1", Event{Type: "delta", Data: data})
	}
	tail, _ := b2.SubscribeFrom("s1", 1)
	if len(tail) != 2 || tail[0].ID != 3 {
		t.Fatalf("tail = %+v, want ids 3,4", tail)
	}
	if tail[0].ID <= 1+1 {
		t.Fatalf("gap must be detectable: first id %d, cursor 1", tail[0].ID)
	}
}

func TestBroadcastKeepsDroppedFrameRecoverable(t *testing.T) {
	b := NewBroadcaster()
	ch := b.Subscribe("s1")

	// Fill the subscriber channel (capacity 100) so the next frame is dropped.
	for i := 0; i < 100; i++ {
		b.Broadcast("s1", Event{Type: "delta", Data: "filler"})
	}
	done := make(chan struct{})
	go func() {
		b.Broadcast("s1", Event{Type: "complete", Data: "terminal"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("broadcast blocked on a full subscriber channel")
	}

	replay, _ := b.SubscribeFrom("s1", 100)
	if len(replay) != 1 || replay[0].Type != "complete" {
		t.Fatalf("dropped frame not recoverable: %+v", replay)
	}
	_ = ch
}

func TestCloseDropsReplayRing(t *testing.T) {
	b := NewBroadcaster()
	b.Broadcast("s1", Event{Type: "delta", Data: "1"})
	b.Close("s1")

	replay, _ := b.SubscribeFrom("s1", 0)
	if len(replay) != 0 {
		t.Fatalf("ring survived Close: %+v", replay)
	}

	b.Broadcast("s1", Event{Type: "delta", Data: "2"})
	b.CloseAll()
	if replay, _ = b.SubscribeFrom("s1", 1); len(replay) != 0 {
		t.Fatalf("ring survived CloseAll: %+v", replay)
	}
}

func TestReplayLimitNormalization(t *testing.T) {
	if got := replayLimit(0); got != DefaultReplayLimit {
		t.Fatalf("unset limit = %d, want %d", got, DefaultReplayLimit)
	}
	if got := replayLimit(7); got != 7 {
		t.Fatalf("explicit limit = %d, want 7", got)
	}
	if got := replayLimit(-1); got != -1 {
		t.Fatalf("negative limit = %d, want -1 (retention disabled)", got)
	}

	b := NewBroadcasterWithReplay(replayLimit(-1))
	b.Broadcast("s1", Event{Type: "delta", Data: "1"})
	if replay, _ := b.SubscribeFrom("s1", 0); len(replay) != 0 {
		t.Fatalf("retention disabled but replayed %+v", replay)
	}
}
