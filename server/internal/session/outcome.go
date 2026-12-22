package session

import (
	"sync"
)

// turnOutcome accumulates the assistant content across the update callback
// and the prompt response.
//
// The ACP agent streams intermediate step narrations as agent_message_chunk
// runs between tool events; only the run after the LAST tool boundary is the
// final reply. `content` holds the current (post-boundary) run, `all` keeps
// every delta as a fallback so a turn never loses content entirely.
// `lastThought` keeps the final USER-VISIBLE agent_thought_chunk: a
// clarification turn (ask_user) ends with thought-only output — the agent
// paused for user input instead of replying — and is a SUCCESSFUL turn, not a
// failure. Engine progress thoughts (carrying their wire payload in `_meta`)
// and tool-call status lines are excluded by streamHandler: a turn with no
// answer then fails loudly instead of persisting an internal status token as
// the assistant reply.
// (Extracted from flowspace internal/agent/acp_turn.go.)
type turnOutcome struct {
	mu            sync.Mutex
	content       stringWriter
	all           stringWriter
	lastMessageID string
	lastThought   string
	// clarification is the opaque JSON body of the last clarification
	// envelope seen in this turn, persisted as assistant-row metadata.
	clarification string
}

type stringWriter struct {
	sb []byte
}

func (w *stringWriter) WriteString(s string) { w.sb = append(w.sb, s...) }
func (w *stringWriter) Reset()               { w.sb = w.sb[:0] }
func (w *stringWriter) Len() int             { return len(w.sb) }
func (w *stringWriter) String() string       { return string(w.sb) }

func (o *turnOutcome) appendDelta(delta string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.content.WriteString(delta)
	o.all.WriteString(delta)
}

// beginMessage records the ACP messageId of the incoming chunk run; a change
// in messageId starts a new message run (the previous run was intermediate).
func (o *turnOutcome) beginMessage(messageID string) {
	if messageID == "" {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.lastMessageID != "" && messageID != o.lastMessageID {
		o.content.Reset()
	}
	o.lastMessageID = messageID
}

// resetRun starts a new message run (called on tool-activity boundaries).
func (o *turnOutcome) resetRun() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.content.Reset()
}

// recordThought remembers the latest agent_thought_chunk text (used as the
// last-resort reply for thought-only turns, e.g. ask_user clarifications).
func (o *turnOutcome) recordThought(thought string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.lastThought = thought
}

// recordClarification remembers the opaque JSON body of the last clarification
// envelope carried by this turn. The body is stored verbatim; flowspace never
// parses it.
func (o *turnOutcome) recordClarification(body string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.clarification = body
}

// lastClarification returns the opaque JSON body of the last clarification
// envelope seen in this turn, or "" when the turn asked nothing.
func (o *turnOutcome) lastClarification() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.clarification
}

// finalContent returns the final reply: the last message run, falling back to
// the full accumulation if the run was wiped by a trailing tool boundary and
// nothing followed it. A turn with no message chunks at all (thought-only,
// i.e. the agent paused for user input) degrades to the last thought so the
// host still receives the agent's words instead of a spurious failure.
func (o *turnOutcome) finalContent() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.content.Len() > 0 {
		return o.content.String()
	}
	if o.all.Len() > 0 {
		return o.all.String()
	}
	return o.lastThought
}
