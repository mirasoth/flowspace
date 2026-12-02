package session

import (
	"strings"

	acpsdk "github.com/coder/acp-go-sdk"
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

// TurnHints carries optional structured turn hints.
type TurnHints struct {
	IntentHint           string
	PreferredSubagent    string
	IntakeScope          string
	InteractionMode      string
	ResponseSchema       map[string]interface{}
	ResponseSchemaName   string
	ResponseSchemaStrict *bool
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
	}
	if meta := ReferenceMeta(refs); meta != nil {
		h["references"] = meta
	}
	if len(h) == 0 {
		return nil
	}
	return map[string]interface{}{"flowspace": h}
}
