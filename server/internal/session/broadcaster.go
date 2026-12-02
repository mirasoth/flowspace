package session

import (
	"encoding/json"
	"sync"

	"github.com/google/uuid"
)

// Event is one Server-Sent Event payload. The Type vocabulary
// ("delta"/"thinking_step"/"status"/"complete"/"error"/"session_updated")
// is the flowspace client contract. All payloads are strings; structured
// payloads are JSON-encoded strings so the SSE transport can quote them once.
type Event struct {
	Type string
	Data interface{}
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
// slow consumer cannot stall the broadcaster.
type Broadcaster struct {
	subscribers map[string]map[string]chan Event
	mu          sync.RWMutex
}

// NewBroadcaster creates an empty broadcaster.
func NewBroadcaster() *Broadcaster {
	return &Broadcaster{subscribers: make(map[string]map[string]chan Event)}
}

// Subscribe registers a new subscriber channel for a session id.
func (b *Broadcaster) Subscribe(sessionID string) <-chan Event {
	b.mu.Lock()
	defer b.mu.Unlock()

	ch := make(chan Event, 100)
	subscriberID := uuid.NewString()
	if b.subscribers[sessionID] == nil {
		b.subscribers[sessionID] = make(map[string]chan Event)
	}
	b.subscribers[sessionID][subscriberID] = ch
	return ch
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

// Broadcast sends an event to all subscribers for a session id. Non-blocking:
// a full subscriber channel is skipped so one slow consumer cannot block
// the others.
func (b *Broadcaster) Broadcast(sessionID string, event Event) {
	b.mu.RLock()
	defer b.mu.RUnlock()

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

// Close closes all subscriber channels for a session id and removes the entry.
func (b *Broadcaster) Close(sessionID string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	subs := b.subscribers[sessionID]
	if subs == nil {
		return
	}
	for _, ch := range subs {
		close(ch)
	}
	delete(b.subscribers, sessionID)
}

// CloseAll closes every subscriber channel across all sessions.
func (b *Broadcaster) CloseAll() {
	b.mu.Lock()
	defer b.mu.Unlock()

	for sid, subs := range b.subscribers {
		for _, ch := range subs {
			close(ch)
		}
		delete(b.subscribers, sid)
	}
}
