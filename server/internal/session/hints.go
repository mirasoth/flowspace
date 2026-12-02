package session

import (
	"encoding/json"
	"fmt"
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"

	gen "github.com/mirasoth/flowspace/internal/apigen"
)

// Turn hints → ACP prompt mapping (ported from flowspace internal/agent/acp_hints.go).
//
// Hints carry structured turn intent (intent_hint, interaction_mode,
// preferred_subagent, response_schema). ACP models a turn as a list of
// content blocks plus free-form `_meta`, so the mapping is:
//
//	hints            → prompt request `_meta["flowspace"]` (structured, lossless)
//	references       → prompt request `_meta["flowspace"]["references"]` plus a
//	                   prompt-text list of workspace files
//	deep_research    → additionally a prompt-text routing prefix (generic ACP
//	                   agents cannot route subagents themselves)
//	execution.fanout → additionally an exact prompt-text directive ("fan out
//	                   beams" / "fan out subagents"), because a generic ACP
//	                   agent is not required to consume `_meta` hints
//	images           → ACP image content blocks

// Intent hint values (routing hint for the turn).
const (
	IntentHintAgent          = "agent"
	IntentHintTextCompletion = "text_completion"
	IntentHintImageToText    = "image_to_text"
	IntentHintOcr            = "ocr"
	IntentHintEmbed          = "embed"
)

// PreferredSubagentDeepResearch pins deep-research turns.
const PreferredSubagentDeepResearch = "deep_research"

// deepResearchPromptPrefix is prepended to the user message for deep-research
// turns so a generic ACP agent produces a research-style report.
const deepResearchPromptPrefix = "Perform deep research on the following topic and produce a comprehensive, well-structured report.\n\n"

// soothe directive phrases recognized by WestWorldMiddleware. They must be
// appended verbatim: the middleware matches a case-insensitive substring of
// the last HumanMessage to inject the widest-independent-DAG addendum.
const (
	FanoutBeams         = "beams"
	FanoutSubagents     = "subagents"
	fanoutBeamsText     = "fan out beams"
	fanoutSubagentsText = "fan out subagents"
)

// TurnHints carries optional structured turn hints.
type TurnHints struct {
	IntentHint           string
	PreferredSubagent    string
	IntakeScope          string
	InteractionMode      string
	ResponseSchema       map[string]interface{}
	ResponseSchemaName   string
	ResponseSchemaStrict *bool
	Execution            *ExecutionHints
}

// ExecutionHints is the per-turn fan-out envelope. JSON tags are the
// snake_case wire keys of `_meta["flowspace"]["execution"]`. Only the knobs a
// caller is likely to reach for live here; finer soothe budgets stay in the
// agent's YAML config. Every field is optional and advisory — an agent that
// does not implement the envelope ignores it.
type ExecutionHints struct {
	Fanout           string `json:"fanout,omitempty"`
	MaxParallelSteps *int   `json:"max_parallel_steps,omitempty"`
	MaxBranchRoot    *int   `json:"max_branch_root,omitempty"`
}

// executionFromGen converts the generated API execution hints into the
// internal wire shape. Pointer fields are passed through unchanged: no hint
// value is ever mutated after it has been accepted by the API layer.
func executionFromGen(g *gen.ExecutionHints) *ExecutionHints {
	if g == nil {
		return nil
	}
	out := &ExecutionHints{
		MaxParallelSteps: g.MaxParallelSteps,
		MaxBranchRoot:    g.MaxBranchRoot,
	}
	if g.Fanout != nil {
		out.Fanout = string(*g.Fanout)
	}
	return out
}

// fanoutDirective returns the exact prompt-text phrase for a fanout mode.
func fanoutDirective(mode string) string {
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case FanoutBeams:
		return fanoutBeamsText
	case FanoutSubagents:
		return fanoutSubagentsText
	default:
		return ""
	}
}

// ValidateTurnHints enforces the constraints of the `execution` fields at
// runtime. The generated gin server does not validate request bodies against
// the OpenAPI schema, so ranges/enums must be checked here. Existing hint
// fields keep their historical (unvalidated) behavior: tightening them would
// be a breaking change to the additive-only /v1 contract.
func ValidateTurnHints(h *gen.TurnHints) error {
	if h == nil || h.Execution == nil {
		return nil
	}
	e := h.Execution
	ints := []struct {
		name     string
		value    *int
		min, max int
	}{
		{"maxParallelSteps", e.MaxParallelSteps, 0, 64},
		{"maxBranchRoot", e.MaxBranchRoot, 1, 50},
	}
	for _, c := range ints {
		if c.value != nil && (*c.value < c.min || *c.value > c.max) {
			return fmt.Errorf("hints.execution.%s must be between %d and %d", c.name, c.min, c.max)
		}
	}
	if e.Fanout != nil {
		switch string(*e.Fanout) {
		case "auto", FanoutBeams, FanoutSubagents:
		default:
			return fmt.Errorf("hints.execution.fanout must be auto, beams or subagents")
		}
	}
	return nil
}

// IntentHintForDirectTurn picks text_completion vs image_to_text from attachments.
func IntentHintForDirectTurn(images []ImageAttachment) string {
	if len(images) > 0 {
		return IntentHintImageToText
	}
	return IntentHintTextCompletion
}

// TurnHintsForAgentMode maps an agent mode to turn hints:
//
//	ask   → interaction_mode "ask" (no agent graph)
//	agent → interaction_mode "agent" + intent_hint "agent"
func TurnHintsForAgentMode(mode string) *TurnHints {
	switch strings.TrimSpace(strings.ToLower(mode)) {
	case "ask":
		return &TurnHints{InteractionMode: "ask"}
	case "agent":
		return &TurnHints{
			InteractionMode: "agent",
			IntentHint:      IntentHintAgent,
		}
	default:
		return nil
	}
}

// BuildPromptBlocks builds the ACP prompt content blocks for a turn:
// optional deep-research routing prefix, the user message, the referenced
// workspace files, and image attachment blocks. References must already be
// validated/normalized by ValidateReferences.
func BuildPromptBlocks(message string, images []ImageAttachment, refs []Reference, hints *TurnHints) []acpsdk.ContentBlock {
	blocks := make([]acpsdk.ContentBlock, 0, len(images)+1)

	text := message
	if hints != nil && strings.TrimSpace(hints.PreferredSubagent) == PreferredSubagentDeepResearch {
		text = deepResearchPromptPrefix + text
	}
	if hints != nil && hints.Execution != nil {
		if phrase := fanoutDirective(hints.Execution.Fanout); phrase != "" &&
			!strings.Contains(strings.ToLower(text), phrase) {
			if strings.TrimSpace(text) == "" {
				text = phrase
			} else {
				text += "\n\n" + phrase
			}
		}
	}
	refText := ReferencePromptText(refs)
	if strings.TrimSpace(text) != "" || refText != "" {
		blocks = append(blocks, acpsdk.TextBlock(strings.TrimSpace(text+refText)))
	}

	for _, img := range images {
		if strings.TrimSpace(img.Data) == "" {
			continue
		}
		mimeType := img.MimeType
		if strings.TrimSpace(mimeType) == "" {
			mimeType = "application/octet-stream"
		}
		blocks = append(blocks, acpsdk.ImageBlock(img.Data, mimeType))
	}
	return blocks
}

// PromptMeta builds the `_meta` payload carrying structured turn hints and
// references on the ACP prompt request (lossless, per ACP extensibility).
// References produce metadata even when no hints were supplied.
func PromptMeta(hints *TurnHints, refs []Reference) map[string]interface{} {
	if hints == nil && len(refs) == 0 {
		return nil
	}
	h := map[string]interface{}{}
	if hints != nil {
		if s := strings.TrimSpace(hints.IntentHint); s != "" {
			h["intent_hint"] = s
		}
		if s := strings.TrimSpace(hints.PreferredSubagent); s != "" {
			h["preferred_subagent"] = s
		}
		if s := strings.TrimSpace(hints.IntakeScope); s != "" {
			h["intake_scope"] = s
		}
		if s := strings.TrimSpace(hints.InteractionMode); s != "" {
			h["interaction_mode"] = s
		}
		if len(hints.ResponseSchema) > 0 {
			h["response_schema"] = hints.ResponseSchema
		}
		if s := strings.TrimSpace(hints.ResponseSchemaName); s != "" {
			h["response_schema_name"] = s
		}
		if hints.ResponseSchemaStrict != nil {
			h["response_schema_strict"] = *hints.ResponseSchemaStrict
		}
		if hints.Execution != nil {
			if execution := executionMeta(hints.Execution); len(execution) > 0 {
				h["execution"] = execution
			}
		}
	}
	if meta := ReferenceMeta(refs); meta != nil {
		h["references"] = meta
	}
	if len(h) == 0 {
		return nil
	}
	return map[string]interface{}{"flowspace": h}
}

// executionMeta serializes the execution envelope into the snake_case wire
// shape of `_meta["flowspace"]["execution"]`. Marshaling through the struct's
// JSON tags keeps the mapping declarative and drops all unset optional fields.
func executionMeta(e *ExecutionHints) map[string]interface{} {
	if e == nil {
		return nil
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return nil
	}
	var out map[string]interface{}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	return out
}
