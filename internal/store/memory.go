package store

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	gen "github.com/mirasoth/flowspace/internal/apigen"
	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// ---- Vector memory (session message embeddings, pgvector) ----

// ErrVectorDisabled is returned when pgvector storage is unavailable.
// It wraps the domain-level ErrUnavailable.
var ErrVectorDisabled = fmt.Errorf("store: vector memory not available: %w", domainerr.ErrUnavailable)

// UnembeddedMessage is one transcript row pending embedding.
type UnembeddedMessage struct {
	MessageID int64
	SessionID string
	Role      string
	Content   string
}

// ListUnembeddedMessages returns user/assistant messages of a session that
// have no embedding row yet.
func (s *Store) ListUnembeddedMessages(ctx context.Context, sessionID string) ([]UnembeddedMessage, error) {
	rows, err := s.pool.Query(ctx, `
SELECT m.id, m.session_id, m.role, m.content
  FROM session_messages m
  LEFT JOIN session_message_embeddings e ON e.message_id = m.id
 WHERE m.session_id = $1 AND e.message_id IS NULL
   AND m.role IN ('user','assistant')
 ORDER BY m.id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnembeddedMessage
	for rows.Next() {
		var m UnembeddedMessage
		if err := rows.Scan(&m.MessageID, &m.SessionID, &m.Role, &m.Content); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// EmbeddingInsert is one message embedding to persist.
type EmbeddingInsert struct {
	MessageID   int64
	WorkspaceID string
	SessionID   string
	Vector      []float32
}

// vecToLiteral renders a float32 vector as a pgvector literal '[1,2,3]'.
func vecToLiteral(v []float32) string {
	var b strings.Builder
	b.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(f), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// InsertEmbeddings persists embeddings (idempotent per message).
func (s *Store) InsertEmbeddings(ctx context.Context, rows []EmbeddingInsert) error {
	if len(rows) == 0 {
		return nil
	}
	if !s.vectorEnabled {
		return ErrVectorDisabled
	}
	for _, r := range rows {
		_, err := s.pool.Exec(ctx,
			`INSERT INTO session_message_embeddings (message_id, workspace_id, session_id, embedding)
			 VALUES ($1, $2, $3, $4::vector) ON CONFLICT (message_id) DO NOTHING`,
			r.MessageID, r.WorkspaceID, r.SessionID, vecToLiteral(r.Vector))
		if err != nil {
			return fmt.Errorf("insert embedding for message %d: %w", r.MessageID, err)
		}
	}
	return nil
}

// SearchMemory returns the top-k semantically similar messages within a
// workspace (optionally one session), ordered by cosine similarity.
func (s *Store) SearchMemory(ctx context.Context, workspaceID string, sessionID *string, queryVec []float32, limit int) ([]gen.MemorySearchResult, error) {
	if !s.vectorEnabled {
		return nil, ErrVectorDisabled
	}
	sql := `
SELECT m.id::text, m.session_id, m.role, m.content, m.created_at,
       1 - (e.embedding <=> $1::vector) AS score
  FROM session_message_embeddings e
  JOIN session_messages m ON m.id = e.message_id
 WHERE e.workspace_id = $2`
	args := []any{vecToLiteral(queryVec), workspaceID}
	if sessionID != nil && *sessionID != "" {
		sql += ` AND m.session_id = $3`
		args = append(args, *sessionID)
	}
	sql += ` ORDER BY e.embedding <=> $1::vector LIMIT ` + strconv.Itoa(limit)

	rows, err := s.pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gen.MemorySearchResult
	for rows.Next() {
		var r gen.MemorySearchResult
		if err := rows.Scan(&r.MessageId, &r.SessionId, &r.Role, &r.Content, &r.CreatedAt, &r.Score); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MemoryStats reports how many messages are embedded for a workspace.
func (s *Store) MemoryStats(ctx context.Context, workspaceID string) (embedded int, err error) {
	if !s.vectorEnabled {
		return 0, ErrVectorDisabled
	}
	err = s.pool.QueryRow(ctx,
		`SELECT count(*) FROM session_message_embeddings WHERE workspace_id = $1`,
		workspaceID).Scan(&embedded)
	if err != nil && errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return
}
