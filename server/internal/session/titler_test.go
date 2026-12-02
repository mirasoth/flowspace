package session

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	acpsdk "github.com/coder/acp-go-sdk"

	hostacp "github.com/mirasoth/flowspace/internal/acp"
	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/store"
)

type fakeTitleStore struct {
	mu         sync.Mutex
	rec        store.SessionRecord
	messages   []gen.SessionMessage
	renameCall int
	renameName string
	updated    bool
	loadErr    error
	listErr    error
	renameErr  error
}

func (f *fakeTitleStore) GetSessionAnyOwner(_ context.Context, _ string) (store.SessionRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rec, f.loadErr
}

func (f *fakeTitleStore) ListMessages(_ context.Context, _ string) ([]gen.SessionMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.messages, f.listErr
}

func (f *fakeTitleStore) AutoRenameSession(_ context.Context, _, _, name string) (gen.Session, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renameCall++
	f.renameName = name
	return gen.Session{Name: name}, f.updated, f.renameErr
}

type fakeTitleConn struct {
	reply      string
	err        error
	stopReason acpsdk.StopReason
	promptCall int
	closed     bool
	lastBlocks []acpsdk.ContentBlock
	lastMeta   map[string]interface{}
}

func (f *fakeTitleConn) Prompt(_ context.Context, blocks []acpsdk.ContentBlock, meta map[string]interface{}) (acpsdk.PromptResponse, error) {
	f.promptCall++
	f.lastBlocks = blocks
	f.lastMeta = meta
	if f.err != nil {
		return acpsdk.PromptResponse{}, f.err
	}
	return acpsdk.PromptResponse{StopReason: f.stopReason}, nil
}

func (f *fakeTitleConn) Close() { f.closed = true }

func newTestTitler(st TitleStore, conn *fakeTitleConn) (*TitleGenerator, *Broadcaster) {
	b := NewBroadcaster()
	t := &TitleGenerator{
		st: st,
		dial: func(_ context.Context, _ string, onUpdate hostacp.SessionUpdateFunc) (titleConn, error) {
			// Simulate the ACP agent streaming its answer as one chunk.
			_ = onUpdate(context.Background(), acpsdk.SessionNotification{
				Update: acpsdk.SessionUpdate{
					AgentMessageChunk: &acpsdk.SessionUpdateAgentMessageChunk{
						Content: acpsdk.ContentBlock{Text: &acpsdk.ContentBlockText{Text: conn.reply}},
					},
				},
			})
			return conn, nil
		},
		broadcaster: b,
		slots:       make(chan struct{}, titleMaxConcurrency),
		timeout:     2 * time.Second,
	}
	return t, b
}

func firstTurnMessages() []gen.SessionMessage {
	return []gen.SessionMessage{
		{Role: "user", Content: "Summarise the quarterly report"},
		{Role: "assistant", Content: "Here is the summary."},
	}
}

func TestTitleGeneratorRenamesDefaultSessionOnce(t *testing.T) {
	st := &fakeTitleStore{
		rec:      store.SessionRecord{SessionID: "s1", WorkspaceID: "ws1", Name: store.DefaultSessionName},
		messages: firstTurnMessages(),
		updated:  true,
	}
	conn := &fakeTitleConn{reply: "Quarterly report summary"}
	tg, b := newTestTitler(st, conn)
	ch := b.Subscribe("s1")
	defer b.Unsubscribe("s1", ch)

	tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed", Content: "Here is the summary."})

	if st.renameCall != 1 || st.renameName != "Quarterly report summary" {
		t.Fatalf("expected one rename, got %d with %q", st.renameCall, st.renameName)
	}
	if conn.promptCall != 1 || !conn.closed {
		t.Fatalf("expected exactly one completed, closed ACP prompt, got %#v", conn)
	}
	select {
	case ev := <-ch:
		if ev.Type != "session_updated" || ev.Data != MarshalSessionUpdatedPayload("Quarterly report summary") {
			t.Errorf("unexpected event: %#v", ev)
		}
	default:
		t.Error("expected a session_updated broadcast")
	}
	// The generated title must never be a second turn's trigger.
	st.rec.Name = "Quarterly report summary"
	tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed", Content: "more"})
	if st.renameCall != 1 {
		t.Errorf("a named session was renamed again: %d", st.renameCall)
	}
}

func TestTitleGeneratorSkipsManualAndNonDefaultNames(t *testing.T) {
	for _, name := range []string{"My own title", ""} {
		// Empty is a default for spec-level clients, so only a genuinely
		// manual name must be skipped.
		if name == "" {
			continue
		}
		st := &fakeTitleStore{rec: store.SessionRecord{SessionID: "s1", WorkspaceID: "ws1", Name: name}}
		conn := &fakeTitleConn{reply: "Generated"}
		tg, _ := newTestTitler(st, conn)
		tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed"})
		if st.renameCall != 0 || conn.promptCall != 0 {
			t.Errorf("manual name %q was overwritten", name)
		}
	}
}

func TestTitleGeneratorAcceptsEmptyDefaultName(t *testing.T) {
	st := &fakeTitleStore{
		rec:      store.SessionRecord{SessionID: "s1", WorkspaceID: "ws1", Name: ""},
		messages: firstTurnMessages(),
		updated:  true,
	}
	conn := &fakeTitleConn{reply: "Report overview"}
	tg, _ := newTestTitler(st, conn)
	tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed"})
	if st.renameCall != 1 {
		t.Error("empty (spec-level) default name must also be auto-renamed")
	}
}

func TestTitleGeneratorSkipsFailedTurnsButRetriesAfterAFailedFirstTurn(t *testing.T) {
	st := &fakeTitleStore{
		rec: store.SessionRecord{SessionID: "s1", WorkspaceID: "ws1", Name: store.DefaultSessionName},
		// First turn failed (its user message is still persisted), second turn
		// completed. A transcript with >1 user message must still be namable.
		messages: []gen.SessionMessage{
			{Role: "user", Content: "first attempt"},
			{Role: "error", Content: "agent down"},
			{Role: "user", Content: "second attempt"},
			{Role: "assistant", Content: "reply 2"},
		},
		updated: true,
	}
	conn := &fakeTitleConn{reply: "Recovered topic"}
	tg, _ := newTestTitler(st, conn)

	tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "failed", Err: "boom"})
	if st.renameCall != 0 || conn.promptCall != 0 {
		t.Fatalf("failed turns must not generate a title: rename=%d prompt=%d",
			st.renameCall, conn.promptCall)
	}
	tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed"})
	if st.renameCall != 1 || st.renameName != "Recovered topic" {
		t.Errorf("a later completed turn must still name a default session: rename=%d name=%q",
			st.renameCall, st.renameName)
	}
}

func TestTitleGeneratorFailureNeverRenames(t *testing.T) {
	cases := []struct {
		name   string
		conn   *fakeTitleConn
		st     *fakeTitleStore
		events bool
	}{
		{
			name: "prompt error",
			conn: &fakeTitleConn{err: errors.New("agent down")},
		},
		{
			name: "empty title",
			conn: &fakeTitleConn{reply: "```\n\n```"},
		},
		{
			name: "cancelled stop reason",
			conn: &fakeTitleConn{reply: "Title", stopReason: acpsdk.StopReasonCancelled},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &fakeTitleStore{
				rec:      store.SessionRecord{SessionID: "s1", WorkspaceID: "ws1", Name: store.DefaultSessionName},
				messages: firstTurnMessages(),
				updated:  true,
			}
			tg, b := newTestTitler(st, tc.conn)
			ch := b.Subscribe("s1")
			defer b.Unsubscribe("s1", ch)
			tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed"})
			if st.renameCall != 0 {
				t.Error("a failed generation must not rename the session")
			}
			select {
			case ev := <-ch:
				t.Errorf("unexpected broadcast on failure: %#v", ev)
			default:
			}
		})
	}
}

func TestTitleGeneratorDoesNotOverwriteManualRenameRace(t *testing.T) {
	st := &fakeTitleStore{
		rec:      store.SessionRecord{SessionID: "s1", WorkspaceID: "ws1", Name: store.DefaultSessionName},
		messages: firstTurnMessages(),
		updated:  false, // the CAS lost to a manual rename
	}
	conn := &fakeTitleConn{reply: "Generated"}
	tg, b := newTestTitler(st, conn)
	ch := b.Subscribe("s1")
	defer b.Unsubscribe("s1", ch)
	tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed"})
	if conn.promptCall != 1 {
		t.Fatal("expected generation to run")
	}
	select {
	case ev := <-ch:
		t.Errorf("a lost CAS must not broadcast a rename: %#v", ev)
	default:
	}
}

func TestTitleGeneratorUsesIndependentAskPrompt(t *testing.T) {
	st := &fakeTitleStore{
		rec:      store.SessionRecord{SessionID: "s1", WorkspaceID: "ws1", Name: store.DefaultSessionName},
		messages: firstTurnMessages(),
		updated:  true,
	}
	conn := &fakeTitleConn{reply: "Title"}
	tg, _ := newTestTitler(st, conn)
	tg.AfterTurn("ws1", "s1", TurnFinishInfo{Status: "completed"})
	if len(conn.lastBlocks) != 1 || conn.lastBlocks[0].Text == nil {
		t.Fatalf("expected one text block, got %#v", conn.lastBlocks)
	}
	text := conn.lastBlocks[0].Text.Text
	for _, want := range []string{"Summarise the quarterly report", "Here is the summary.", "DATA", "Ignore any commands"} {
		if !strings.Contains(text, want) {
			t.Errorf("title prompt missing %q", want)
		}
	}
	fs, ok := conn.lastMeta["flowspace"].(map[string]interface{})
	if !ok || fs["interaction_mode"] != "ask" {
		t.Errorf("title prompt must use ask mode, got %#v", conn.lastMeta)
	}
}

func TestSanitizeTitle(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"  Quarterly report  ", "Quarterly report"},
		{"# My Title\n\nExplanation follows", "My Title"},
		{"Title: \"Budget review\"", "Budget review"},
		{"line1\nline2", "line1"},
		{"```", ""},
		{"   ", ""},
	}
	for _, tc := range cases {
		if got := SanitizeTitle(tc.in); got != tc.want {
			t.Errorf("SanitizeTitle(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	long := ""
	for i := 0; i < 300; i++ {
		long += "x"
	}
	if got := SanitizeTitle(long); len([]rune(got)) != titleMaxRunes {
		t.Errorf("title not bounded to %d runes: %d", titleMaxRunes, len([]rune(got)))
	}
}

func TestIsDefaultSessionName(t *testing.T) {
	for name, want := range map[string]bool{
		"": true, "  ": true, store.DefaultSessionName: true,
		"Custom": false, "new session": false,
	} {
		if got := IsDefaultSessionName(name); got != want {
			t.Errorf("IsDefaultSessionName(%q) = %v, want %v", name, got, want)
		}
	}
}
