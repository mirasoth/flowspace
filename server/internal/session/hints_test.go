package session

import (
	"encoding/json"
	"strings"
	"testing"

	acpsdk "github.com/coder/acp-go-sdk"

	gen "github.com/mirasoth/flowspace/internal/apigen"
)

func intp(v int) *int { return &v }

func genFanout(v string) *gen.ExecutionHintsFanout {
	x := gen.ExecutionHintsFanout(v)
	return &x
}

func promptText(blocks []acpsdk.ContentBlock) string {
	var b strings.Builder
	for _, block := range blocks {
		if block.Text != nil {
			b.WriteString(block.Text.Text)
		}
	}
	return b.String()
}

func TestBuildPromptBlocksFanoutDirective(t *testing.T) {
	cases := []struct {
		name    string
		message string
		fanout  string
		want    string
	}{
		{"beams", "Map the repository", FanoutBeams, fanoutBeamsText},
		{"subagents", "Map the repository", FanoutSubagents, fanoutSubagentsText},
		{"auto", "Map the repository", "auto", ""},
		{"unset", "Map the repository", "", ""},
		{"already present", "Map the repository; fan out beams please", FanoutBeams, fanoutBeamsText},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hints := &TurnHints{Execution: &ExecutionHints{Fanout: tc.fanout}}
			blocks := BuildPromptBlocks(tc.message, nil, nil, hints)
			got := promptText(blocks)
			if tc.want == "" {
				if strings.Contains(strings.ToLower(got), "fan out") {
					t.Fatalf("unexpected directive in prompt: %q", got)
				}
				return
			}
			if !strings.Contains(strings.ToLower(got), tc.want) {
				t.Fatalf("prompt missing directive %q: %q", tc.want, got)
			}
			if strings.Count(strings.ToLower(got), tc.want) != 1 {
				t.Fatalf("directive duplicated in prompt: %q", got)
			}
			if !strings.HasPrefix(got, tc.message) {
				t.Fatalf("directive must not replace the user message: %q", got)
			}
		})
	}
}

func TestBuildPromptBlocksFanoutWithOtherHints(t *testing.T) {
	hints := &TurnHints{
		PreferredSubagent: PreferredSubagentDeepResearch,
		Execution:         &ExecutionHints{Fanout: FanoutBeams},
	}
	refs := []Reference{{Type: ReferenceTypeWorkspaceFile, Path: "notes.md"}}
	got := promptText(BuildPromptBlocks("Survey the code", nil, refs, hints))
	if !strings.Contains(got, deepResearchPromptPrefix) {
		t.Fatalf("deep-research prefix lost: %q", got)
	}
	if !strings.Contains(got, "notes.md") {
		t.Fatalf("reference text lost: %q", got)
	}
	if !strings.Contains(got, fanoutBeamsText) {
		t.Fatalf("fanout directive lost: %q", got)
	}
}

func TestPromptMetaExecutionEnvelope(t *testing.T) {
	hints := &TurnHints{
		IntentHint: IntentHintAgent,
		Execution: &ExecutionHints{
			Fanout:           FanoutBeams,
			MaxParallelSteps: intp(0),
			MaxBranchRoot:    intp(5),
		},
	}
	meta := PromptMeta(hints, nil)
	flowspace, ok := meta["flowspace"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing flowspace namespace: %#v", meta)
	}
	execution, ok := flowspace["execution"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing execution envelope: %#v", flowspace)
	}
	want := map[string]interface{}{
		"fanout":             FanoutBeams,
		"max_parallel_steps": float64(0),
		"max_branch_root":    float64(5),
	}
	if len(execution) != len(want) {
		t.Fatalf("execution envelope has unexpected fields: %#v", execution)
	}
	for key, value := range want {
		if execution[key] != value {
			t.Errorf("execution[%q] = %#v, want %#v", key, execution[key], value)
		}
	}
	if flowspace["intent_hint"] != IntentHintAgent {
		t.Fatalf("existing hints lost: %#v", flowspace)
	}
}

func TestPromptMetaOmitsEmptyExecution(t *testing.T) {
	meta := PromptMeta(&TurnHints{Execution: &ExecutionHints{}}, nil)
	if meta != nil {
		t.Fatalf("empty execution must not produce _meta: %#v", meta)
	}
	if PromptMeta(nil, nil) != nil {
		t.Fatal("nil hints must not produce _meta")
	}
}

func TestHintsFromGenAndJSONRoundTrip(t *testing.T) {
	mode := gen.TurnHintsInteractionMode("plan")
	g := &gen.TurnHints{
		InteractionMode: &mode,
		Execution: &gen.ExecutionHints{
			Fanout:           genFanout(FanoutSubagents),
			MaxParallelSteps: intp(6),
			MaxBranchRoot:    intp(7),
		},
	}
	h := HintsFromGen(g)
	if h.Execution == nil {
		t.Fatal("execution hints were dropped by HintsFromGen")
	}
	if h.Execution.Fanout != FanoutSubagents || *h.Execution.MaxParallelSteps != 6 ||
		*h.Execution.MaxBranchRoot != 7 {
		t.Fatalf("unexpected execution hints: %+v", h.Execution)
	}
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	fromJSON := HintsFromJSON(json.RawMessage(raw))
	if fromJSON == nil || fromJSON.Execution == nil || fromJSON.Execution.Fanout != FanoutSubagents {
		t.Fatalf("task hints JSON round-trip lost execution: %+v", fromJSON)
	}
}

func TestValidateTurnHints(t *testing.T) {
	valid := &gen.TurnHints{Execution: &gen.ExecutionHints{
		Fanout:           genFanout(FanoutBeams),
		MaxParallelSteps: intp(0),
		MaxBranchRoot:    intp(50),
	}}
	if err := ValidateTurnHints(valid); err != nil {
		t.Fatalf("valid hints rejected: %v", err)
	}
	if err := ValidateTurnHints(nil); err != nil {
		t.Fatalf("nil hints rejected: %v", err)
	}
	if err := ValidateTurnHints(&gen.TurnHints{}); err != nil {
		t.Fatalf("hints without execution rejected: %v", err)
	}

	cases := []struct {
		name string
		mut  func(*gen.ExecutionHints)
	}{
		{"maxParallelSteps over cap", func(e *gen.ExecutionHints) { e.MaxParallelSteps = intp(65) }},
		{"negative maxParallelSteps", func(e *gen.ExecutionHints) { e.MaxParallelSteps = intp(-1) }},
		{"maxBranchRoot below 1", func(e *gen.ExecutionHints) { e.MaxBranchRoot = intp(0) }},
		{"maxBranchRoot over cap", func(e *gen.ExecutionHints) { e.MaxBranchRoot = intp(51) }},
		{"bad fanout", func(e *gen.ExecutionHints) { e.Fanout = genFanout("all-the-things") }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := &gen.TurnHints{Execution: &gen.ExecutionHints{Fanout: genFanout(FanoutBeams)}}
			tc.mut(h.Execution)
			if err := ValidateTurnHints(h); err == nil {
				t.Fatal("invalid hints accepted")
			}
		})
	}
}
