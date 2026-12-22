package acp

import (
	"strings"

	"github.com/coder/acp-go-sdk"
)

// Update inspection helpers shared by turn runners (extracted from flowspace
// internal/agent/event_mapper.go).

// TextFromContentBlock extracts human-readable text from an ACP content block.
func TextFromContentBlock(block acp.ContentBlock) string {
	if block.Text != nil {
		return block.Text.Text
	}
	return ""
}

// ThinkingStepFromUpdate maps narration-worthy updates to a step string.
// Empty string means "no thinking step".
func ThinkingStepFromUpdate(update *acp.SessionUpdate) string {
	if update == nil {
		return ""
	}
	switch {
	case update.AgentThoughtChunk != nil:
		if s := strings.TrimSpace(TextFromContentBlock(update.AgentThoughtChunk.Content)); s != "" {
			return s
		}
	case update.ToolCall != nil:
		title := strings.TrimSpace(update.ToolCall.Title)
		if title != "" {
			return "tool: " + title
		}
	case update.ToolCallUpdate != nil:
		status := ""
		if update.ToolCallUpdate.Status != nil {
			status = string(*update.ToolCallUpdate.Status)
		}
		if status == "completed" || status == "failed" {
			return "tool " + status
		}
	}
	return ""
}

// IsInternalProgressThought reports whether an agent_thought_chunk carries
// engine-private metadata. FlowJet projects soothe Progress events (step
// lifecycle, LLM-call boundaries, ...) as thought chunks with the raw wire
// payload in `_meta`. Those chunks are control signals, not user-facing text.
func IsInternalProgressThought(update *acp.SessionUpdate) bool {
	if update == nil || update.AgentThoughtChunk == nil {
		return false
	}
	return len(update.AgentThoughtChunk.Meta) > 0
}

// UserVisibleThoughtFromUpdate returns the text of an agent_thought_chunk that
// is genuine narration (e.g. an ask_user clarification). Tool-call status
// lines and engine-private progress events are excluded so a turn ending
// without a message chunk cannot turn a status token into the final reply.
func UserVisibleThoughtFromUpdate(update *acp.SessionUpdate) string {
	if update == nil || update.AgentThoughtChunk == nil || len(update.AgentThoughtChunk.Meta) > 0 {
		return ""
	}
	return strings.TrimSpace(TextFromContentBlock(update.AgentThoughtChunk.Content))
}

// MessageDeltaFromUpdate returns the agent answer fragment, if any.
func MessageDeltaFromUpdate(update *acp.SessionUpdate) string {
	if update == nil || update.AgentMessageChunk == nil {
		return ""
	}
	return TextFromContentBlock(update.AgentMessageChunk.Content)
}

// ClarificationResourceURIPrefix identifies an embedded clarification payload
// on an agent message chunk. The scheme belongs to the producer (flowjet);
// flowspace treats the body as opaque JSON and never parses the envelope.
const ClarificationResourceURIPrefix = "flowjet://clarification/"

// ClarificationFromUpdate returns the body of an embedded clarification
// resource carried by an agent message chunk, verbatim. ok is false for every
// other update shape: a non-message chunk, a text/image/audio chunk, a resource
// link, a blob resource, a foreign URI scheme, or a non-JSON MIME type.
//
// The body is never parsed or validated here — only its transport identity is
// checked — so an envelope schema change in the producer needs no flowspace
// change.
func ClarificationFromUpdate(update *acp.SessionUpdate) (body string, ok bool) {
	if update == nil || update.AgentMessageChunk == nil {
		return "", false
	}
	block := update.AgentMessageChunk.Content.Resource
	if block == nil {
		return "", false
	}
	contents := block.Resource.TextResourceContents
	if contents == nil {
		return "", false
	}
	if !strings.HasPrefix(contents.Uri, ClarificationResourceURIPrefix) {
		return "", false
	}
	if contents.MimeType != nil && *contents.MimeType != "application/json" {
		return "", false
	}
	return contents.Text, true
}

// MessageIDFromUpdate returns the ACP messageId of a message chunk, if the
// agent emits one. A change in messageId indicates a new message run — a
// stronger boundary than tool events alone.
func MessageIDFromUpdate(update *acp.SessionUpdate) string {
	if update == nil || update.AgentMessageChunk == nil || update.AgentMessageChunk.MessageId == nil {
		return ""
	}
	return strings.TrimSpace(*update.AgentMessageChunk.MessageId)
}

// IsToolBoundaryUpdate reports whether the update marks a tool-activity
// boundary. The message run after the LAST tool boundary is the final reply;
// earlier runs are intermediate output.
func IsToolBoundaryUpdate(update *acp.SessionUpdate) bool {
	if update == nil {
		return false
	}
	return update.ToolCall != nil || update.ToolCallUpdate != nil
}
