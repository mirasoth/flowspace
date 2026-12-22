package session

import (
	"context"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"
)

// runStreamHandler drives a fresh Manager's update callback and returns both
// the accumulated outcome and the SSE events broadcast to one subscriber.
func runStreamHandler(t *testing.T, key string, updates ...acpsdk.SessionUpdate) (*turnOutcome, []Event) {
	t.Helper()
	b := NewBroadcaster()
	m := &Manager{broadcaster: b}
	outcome := &turnOutcome{}
	ch := b.Subscribe(key)
	defer b.Unsubscribe(key, ch)
	handler := m.streamHandler(key, outcome)
	for _, update := range updates {
		if err := handler(context.Background(), acpsdk.SessionNotification{Update: update}); err != nil {
			t.Fatalf("streamHandler returned an error: %v", err)
		}
	}
	var events []Event
	for {
		select {
		case ev := <-ch:
			events = append(events, ev)
		default:
			return outcome, events
		}
	}
}

func internalProgressThought(text string) acpsdk.SessionUpdate {
	update := acpsdk.UpdateAgentThoughtText(text)
	update.AgentThoughtChunk.Meta = map[string]any{
		"field_meta": map[string]any{"type": "soothe.cognition.llm.call.boundary"},
	}
	return update
}

func hasEvent(events []Event, typ string) bool {
	for _, ev := range events {
		if ev.Type == typ {
			return true
		}
	}
	return false
}

// Regression: a search turn that emits only engine progress thoughts used to
// persist "boundary" (the last segment of soothe.cognition.llm.call.boundary)
// as a successful assistant reply. With no message chunk the outcome must stay
// empty so runTurn fails loudly instead.
func TestStreamHandlerIgnoresInternalProgressThought(t *testing.T) {
	outcome, events := runStreamHandler(t, "s1", internalProgressThought("boundary"))
	if got := outcome.finalContent(); got != "" {
		t.Fatalf("internal progress became a reply: %q", got)
	}
	if hasEvent(events, "thinking_step") {
		t.Fatalf("internal progress surfaced as a thinking step: %#v", events)
	}
}

// ask_user clarifications are legitimately thought-only turns; their text must
// still be the last-resort reply and still reach the SSE subscriber.
func TestStreamHandlerKeepsUserVisibleThoughtFallback(t *testing.T) {
	const text = "Which paper should I start with?"
	outcome, events := runStreamHandler(t, "s1", acpsdk.UpdateAgentThoughtText(text))
	if got := outcome.finalContent(); got != text {
		t.Fatalf("thought fallback = %q, want %q", got, text)
	}
	if !hasEvent(events, "thinking_step") {
		t.Fatalf("user-visible thought not surfaced: %#v", events)
	}
}

func TestStreamHandlerToolProgressIsNotAReply(t *testing.T) {
	outcome, events := runStreamHandler(t, "s1", acpsdk.StartToolCall("c1", "web_search"))
	if got := outcome.finalContent(); got != "" {
		t.Fatalf("tool progress became a reply: %q", got)
	}
	if !hasEvent(events, "thinking_step") {
		t.Fatalf("tool progress not surfaced as a thinking step: %#v", events)
	}
}

func TestStreamHandlerMessageDeltaWinsOverInternalProgress(t *testing.T) {
	const reply = "Here are today's headlines."
	outcome, events := runStreamHandler(t, "s1",
		internalProgressThought("boundary"),
		acpsdk.UpdateAgentMessageText(reply),
	)
	if got := outcome.finalContent(); got != reply {
		t.Fatalf("final content = %q, want %q", got, reply)
	}
	if !hasEvent(events, "delta") {
		t.Fatalf("message delta not streamed: %#v", events)
	}
}

func TestStreamHandlerInternalProgressDoesNotOverwriteUserVisibleThought(t *testing.T) {
	const text = "Please choose one of the options."
	outcome, _ := runStreamHandler(t, "s1",
		acpsdk.UpdateAgentThoughtText(text),
		internalProgressThought("boundary"),
	)
	if got := outcome.finalContent(); got != text {
		t.Fatalf("thought fallback = %q, want %q", got, text)
	}
}

// A reset clears the persisted transcript; the in-memory SSE replay cache
// must not resurrect the old reply for the next /events subscriber.
func TestForgetCompletedDropsLateSubscriberReplay(t *testing.T) {
	m := NewManager(nil, Config{})
	m.mu.Lock()
	m.lastCompleted["s1"] = "stale answer"
	m.mu.Unlock()

	if content, ok := m.TryReplayCompleted("s1"); !ok || content != "stale answer" {
		t.Fatalf("replay before forget = %q, %v", content, ok)
	}
	m.ForgetCompleted("s1")
	if _, ok := m.TryReplayCompleted("s1"); ok {
		t.Fatal("replay survived a reset")
	}
}

func clarificationChunk(messageID, body string) acpsdk.SessionUpdate {
	mime := "application/json"
	update := acpsdk.UpdateAgentMessage(acpsdk.ContentBlock{
		Resource: &acpsdk.ContentBlockResource{
			Type: "resource",
			Resource: acpsdk.EmbeddedResourceResource{
				TextResourceContents: &acpsdk.TextResourceContents{
					Uri:      "flowjet://clarification/i1",
					Text:     body,
					MimeType: &mime,
				},
			},
		},
	})
	update.AgentMessageChunk.MessageId = &messageID
	return update
}

// A pause turn must surface the structured envelope on its own event, keep the
// body verbatim, and never turn into answer content.
func TestStreamHandlerBroadcastsClarificationVerbatim(t *testing.T) {
	const body = `{"type":"ask_user","version":1,"interrupt_ids":["i1"],"questions":[{"question":"Which?","header":"Pick","options":[{"label":"A","description":""}]}]}`
	outcome, events := runStreamHandler(t, "s1", clarificationChunk("m1", body))

	if got := outcome.lastClarification(); got != body {
		t.Fatalf("recorded clarification = %q, want verbatim %q", got, body)
	}
	if got := outcome.finalContent(); got != "" {
		t.Fatalf("clarification became answer content: %q", got)
	}
	var seen string
	for _, ev := range events {
		if ev.Type == "clarification" {
			seen, _ = ev.Data.(string)
		}
		if ev.Type == "delta" {
			t.Fatalf("clarification emitted a delta: %#v", events)
		}
	}
	if seen != body {
		t.Fatalf("clarification event body = %q, want verbatim %q", seen, body)
	}
}

// The envelope rides a different messageId than the Markdown card that precedes
// it in `both` mode; it must not reset the message run and lose the card.
func TestStreamHandlerClarificationDoesNotResetMessageRun(t *testing.T) {
	const card = "**Which one?**\n- A\n- B"
	first := acpsdk.UpdateAgentMessageText(card)
	firstID := "m1"
	first.AgentMessageChunk.MessageId = &firstID

	outcome, events := runStreamHandler(t, "s1",
		first,
		clarificationChunk("m2", `{"type":"ask_user"}`),
	)

	if got := outcome.finalContent(); got != card {
		t.Fatalf("final content = %q, want the Markdown card %q", got, card)
	}
	if !hasEvent(events, "clarification") {
		t.Fatalf("clarification event missing: %#v", events)
	}
	if outcome.lastClarification() == "" {
		t.Fatal("clarification not recorded on the outcome")
	}
}
