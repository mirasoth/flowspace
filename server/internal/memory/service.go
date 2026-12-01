package memory

import (
	"context"
	"fmt"
	"log"

	gen "github.com/mirasoth/flowspace/internal/apigen"
	"github.com/mirasoth/flowspace/internal/store"
	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// ErrNotConfigured is returned when vector memory is unavailable (no
// embedding provider configured, or pgvector missing on the server).
// It wraps the domain-level ErrUnavailable.
var ErrNotConfigured = fmt.Errorf("vector memory not configured: %w", domainerr.ErrUnavailable)

// ErrEmbeddingUnavailable wraps embedding-endpoint failures — a server-side
// dependency outage, surfaced as 503. It wraps the domain-level ErrUnavailable.
var ErrEmbeddingUnavailable = fmt.Errorf("embedding provider unavailable: %w", domainerr.ErrUnavailable)

// Service indexes session transcripts into pgvector and answers semantic
// searches. A nil client (or store without pgvector) disables it.
type Service struct {
	store  *store.Store
	client *EmbeddingClient
}

// NewService builds the memory service. client may be nil (disabled).
func NewService(st *store.Store, client *EmbeddingClient) *Service {
	return &Service{store: st, client: client}
}

// Enabled reports whether indexing and search are operational.
func (s *Service) Enabled() bool {
	return s != nil && s.client != nil && s.client.Config().Enabled() && s.store.VectorEnabled()
}

// IndexSession embeds all not-yet-embedded user/assistant messages of the
// session. Errors are logged and returned non-fatally — memory indexing must
// never fail a turn.
func (s *Service) IndexSession(ctx context.Context, workspaceID, sessionID string) error {
	if !s.Enabled() {
		return nil
	}
	msgs, err := s.store.ListUnembeddedMessages(ctx, sessionID)
	if err != nil || len(msgs) == 0 {
		return err
	}
	texts := make([]string, len(msgs))
	for i, m := range msgs {
		texts[i] = m.Content
	}
	vecs, err := s.client.Embed(ctx, texts)
	if err != nil {
		log.Printf("[memory] embed %d messages for session %s: %v", len(texts), sessionID, err)
		return err
	}
	rows := make([]store.EmbeddingInsert, len(msgs))
	for i, m := range msgs {
		rows[i] = store.EmbeddingInsert{
			MessageID:   m.MessageID,
			WorkspaceID: workspaceID,
			SessionID:   m.SessionID,
			Vector:      vecs[i],
		}
	}
	if err := s.store.InsertEmbeddings(ctx, rows); err != nil {
		log.Printf("[memory] persist %d embeddings for session %s: %v", len(rows), sessionID, err)
		return err
	}
	return nil
}

// Search runs a semantic query over the workspace memory.
func (s *Service) Search(ctx context.Context, workspaceID, query, sessionID string, limit int) ([]gen.MemorySearchResult, error) {
	if !s.Enabled() {
		return nil, ErrNotConfigured
	}
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	vecs, err := s.client.Embed(ctx, []string{query})
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEmbeddingUnavailable, err)
	}
	var sid *string
	if sessionID != "" {
		sid = &sessionID
	}
	return s.store.SearchMemory(ctx, workspaceID, sid, vecs[0], limit)
}
