package session

import (
	"encoding/json"
	"sync"

	"github.com/google/uuid"
)

// Event is one Server-Sent Event payload. The Type vocabulary
// ("delta"/"thinking_step"/"status"/"complete"/"error"/"session_updated"/
// "clarification") is the flowspace client contract. All payloads are strings;
// structured payloads are JSON-encoded strings so the SSE transport can quote
// them once.
type Event struct {
	Type string
	Data interface{}
	// ID is the monotonic per-key frame identifier assigned by Broadcast.
	// Zero means "unassigned" (direct construction in tests and in the
	// pre-stream writes of GetSessionEvents); the SSE writer omits the id
	// line for zero.
	ID int64
}

// DefaultReplayLimit is the number of frames retained per stream key for
// reconnect replay when no explicit limit is configured.
const DefaultReplayLimit = 256

// replayRing retains the most recent frames of one stream key so a client that
// reconnects with Last-Event-ID can be caught up.
type replayRing struct {
	next   int64   // next id to assign (starts at 1)
	frames []Event // bounded, oldest-first
}

// append assigns the next id to ev, stores it, and evicts the oldest frames
// beyond limit. The assigned event is returned.
func (r *replayRing) append(ev Event, limit int) Event {
	ev.ID = r.next
	r.next++
	r.frames = append(r.frames, ev)
	if limit > 0 && len(r.frames) > limit {
		r.frames = append(r.frames[:0], r.frames[len(r.frames)-limit:]...)
	}
	return ev
}

// after returns the retained frames with ID > afterID, oldest-first. A
// non-positive cursor means "no cursor": nothing is replayed, which is what
// keeps Subscribe's live-only behavior.
func (r *replayRing) after(afterID int64) []Event {
	if afterID <= 0 {
		return nil
	}
	for i, ev := range r.frames {
		if ev.ID > afterID {
			out := make([]Event, len(r.frames)-i)
			copy(out, r.frames[i:])
			return out
		}
	}
	return nil
}

// SessionUpdatedPayload is the `session_updated` event payload. Clients must
// still treat the session resource as authoritative: SSE delivery is
// best-effort and a generated title arrives after the terminal `complete`.
type SessionUpdatedPayload struct {
	Name string `json:"name"`
}

// MarshalSessionUpdatedPayload renders the JSON payload for a rename event.
func MarshalSessionUpdatedPayload(name string) string {
	b, err := json.Marshal(SessionUpdatedPayload{Name: name})
	if err != nil {
		// A single string field cannot fail to marshal; keep the shape valid.
		return `{"name":""}`
	}
	return string(b)
}

// PublishSessionUpdated broadcasts a rename to the session's SSE subscribers.
// Both the manual PATCH path and the automatic title generator use it so the
// event shape has one owner.
func PublishSessionUpdated(b *Broadcaster, sessionID, name string) {
	b.Broadcast(sessionID, Event{
		Type: "session_updated",
		Data: MarshalSessionUpdatedPayload(name),
	})
}

// Broadcaster is a generic, string-keyed pub/sub fan-out for SSE-style
// event delivery. Non-blocking sends drop on a full subscriber channel so a
// slow consumer cannot stall the broadcaster. Every broadcast frame also
// enters a bounded per-key replay ring, so a dropped or missed frame is
// recoverable by a client that reconnects with a cursor.
type Broadcaster struct {
	subscribers map[string]map[string]chan Event
	rings       map[string]*replayRing
	mu          sync.RWMutex
	replayLimit int
}

// NewBroadcaster creates an empty broadcaster with the default replay limit.
func NewBroadcaster() *Broadcaster {
	return NewBroadcasterWithReplay(DefaultReplayLimit)
}

// NewBroadcasterWithReplay creates an empty broadcaster retaining the last
// limit frames per stream key. A non-positive limit disables retention.
func NewBroadcasterWithReplay(limit int) *Broadcaster {
	return &Broadcaster{
		subscribers: make(map[string]map[string]chan Event),
		rings:       make(map[string]*replayRing),
		replayLimit: limit,
	}
}

// Subscribe registers a new subscriber channel for a session id, with no
// cursor: it receives live frames only.
func (b *Broadcaster) Subscribe(sessionID string) <-chan Event {
	_, ch := b.SubscribeFrom(sessionID, 0)
	return ch
}

// SubscribeFrom registers a new subscriber channel for a session id and
// returns the retained frames with ID > afterID, oldest-first. Registration
// and the replay snapshot happen under one lock, so a live frame delivered on
// ch is never older than the snapshot; the caller de-duplicates by ID.
//
// If afterID is older than the ring's oldest retained frame, the caller
// receives the retained tail only. That loss is detectable: the first replayed
// id is then greater than afterID+1.
func (b *Broadcaster) SubscribeFrom(sessionID string, afterID int64) ([]Event, <-chan Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	ch := make(chan Event, 100)
	subscriberID := uuid.NewString()
	if b.subscribers[sessionID] == nil {
		b.subscribers[sessionID] = make(map[string]chan Event)
	}
	b.subscribers[sessionID][subscriberID] = ch

	var replay []Event
	if ring := b.rings[sessionID]; ring != nil {
		replay = ring.after(afterID)
	}
	return replay, ch
}

// Unsubscribe removes a subscriber channel (matched by identity) and closes it.
func (b *Broadcaster) Unsubscribe(sessionID string, ch <-chan Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	subs := b.subscribers[sessionID]
	if subs == nil {
		return
	}
	for id, subCh := range subs {
		if subCh == ch {
			close(subCh)
			delete(subs, id)
			break
		}
	}
	if len(subs) == 0 {
		delete(b.subscribers, sessionID)
	}
}

// Broadcast assigns the next per-key frame id, retains the frame in the
// replay ring, then sends it to all subscribers for a session id. The fan-out
// stays non-blocking: a full subscriber channel is skipped so one slow consumer
// cannot block the others. A skipped frame is recoverable on reconnect.
func (b *Broadcaster) Broadcast(sessionID string, event Event) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.replayLimit > 0 {
		ring := b.rings[sessionID]
		if ring == nil {
			ring = &replayRing{next: 1}
			b.rings[sessionID] = ring
		}
		event = ring.append(event, b.replayLimit)
	}

	subs := b.subscribers[sessionID]
	if subs == nil {
		return
	}
	for _, ch := range subs {
		select {
		case ch <- event:
		default:
		}
	}
}

// Close closes all subscriber channels for a session id and removes the entry
// along with its replay ring.
func (b *Broadcaster) Close(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	subs := b.subscribers[sessionID]
	if subs == nil {
		delete(b.rings, sessionID)
		return
	}
	for _, ch := range subs {
		close(ch)
	}
	delete(b.subscribers, sessionID)
	delete(b.rings, sessionID)
}

// CloseAll closes every subscriber channel across all sessions and drops all
// replay rings.
func (b *Broadcaster) CloseAll() {
	b.mu.Lock()
	defer b.mu.Unlock()

	for sid, subs := range b.subscribers {
		for _, ch := range subs {
			close(ch)
		}
		delete(b.subscribers, sid)
	}
	b.rings = make(map[string]*replayRing)
}
