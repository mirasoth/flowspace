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

// MessageDeltaFromUpdate returns the agent answer fragment, if any.
func MessageDeltaFromUpdate(update *acp.SessionUpdate) string {
	if update == nil || update.AgentMessageChunk == nil {
		return ""
	}
	return TextFromContentBlock(update.AgentMessageChunk.Content)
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
