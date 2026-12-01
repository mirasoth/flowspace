package session

import "fmt"

// Agent attachment limits (ported from flowspace internal/api/chat_soothe_attachments.go,
// limits only — the preproc registry is flowspace-specific).
//
// Image attachments are the only payload type the agent understands natively
// over ACP. We cap the total image count so a large batch cannot blow the
// agent's vision context budget, and cap total base64 payload per message
// (WebSocket text frame budget).
//
// flowspace silently drops excess attachments (chat UX); as a product API we
// reject the request instead so callers learn their payload was too large.

const (
	// MaxImageAttachmentsPerMessage caps image count per prompt.
	MaxImageAttachmentsPerMessage = 8
	// MaxCombinedVisionBase64Bytes caps total base64 payload for all image
	// attachments in one message.
	MaxCombinedVisionBase64Bytes = 6 * 1024 * 1024
)

// ValidateImageAttachments enforces the per-message image attachment limits.
func ValidateImageAttachments(images []ImageAttachment) error {
	if len(images) > MaxImageAttachmentsPerMessage {
		return fmt.Errorf("too many image attachments: %d (max %d)",
			len(images), MaxImageAttachmentsPerMessage)
	}
	var total int
	for _, img := range images {
		total += len(img.Data)
	}
	if total > MaxCombinedVisionBase64Bytes {
		return fmt.Errorf("combined image attachment payload too large: %d bytes (max %d)",
			total, MaxCombinedVisionBase64Bytes)
	}
	return nil
}
