// Package store provides the PostgreSQL persistence layer for flowspace:
// workspaces, agent sessions, session transcripts, and tasks.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	gen "github.com/mirasoth/flowspace/internal/apigen"
	domainerr "github.com/mirasoth/flowspace/pkg/errors"
)

// ErrNotFound is returned when a row does not exist or is not owned by the caller.
// It wraps the domain-level ErrNotFound so errors.Is works across layers.
var ErrNotFound = fmt.Errorf("store: not found: %w", domainerr.ErrNotFound)

// Store wraps the pgx pool with flowspace queries.
type Store struct {
	pool          *pgxpool.Pool
	vectorEnabled bool
}

// Open connects to PostgreSQL and ensures the runtime schema.
func Open(ctx context.Context, databaseURL string) (*Store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("store: connect: %w", err)
	}
	s := &Store{pool: pool}
	if err := s.ensureRuntimeSchema(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the pool.
func (s *Store) Close() { s.pool.Close() }

// Ping verifies connectivity.
func (s *Store) Ping(ctx context.Context) error {
	return s.pool.Ping(ctx)
}

func (s *Store) ensureRuntimeSchema(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `
CREATE TABLE IF NOT EXISTS workspaces (
    id         TEXT PRIMARY KEY,
    owner_id   TEXT NOT NULL,
    name       TEXT NOT NULL,
    status     TEXT NOT NULL DEFAULT 'active',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS sessions (
    id              TEXT PRIMARY KEY,
    workspace_id    TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    name            TEXT NOT NULL DEFAULT '',
    acp_session_id  TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'idle',
    reset_count     INT  NOT NULL DEFAULT 0,
    last_used_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS sessions_workspace_idx ON sessions(workspace_id);
CREATE TABLE IF NOT EXISTS session_messages (
    id           BIGSERIAL PRIMARY KEY,
    session_id   TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    workspace_id TEXT NOT NULL,
    role         TEXT NOT NULL,
    content      TEXT NOT NULL,
    metadata     JSONB,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS session_messages_session_idx ON session_messages(session_id, id);
ALTER TABLE session_messages ADD COLUMN IF NOT EXISTS metadata JSONB;
CREATE TABLE IF NOT EXISTS tasks (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    action_label TEXT NOT NULL,
    status       TEXT NOT NULL DEFAULT 'queued',
    progress     INT  NOT NULL DEFAULT 0,
    result       TEXT,
    error        TEXT,
    hints        JSONB,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    finished_at  TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS tasks_workspace_idx ON tasks(workspace_id, created_at DESC);
CREATE INDEX IF NOT EXISTS tasks_status_idx ON tasks(status);
`)
	if err != nil {
		return err
	}
	return s.ensureVectorSchema(ctx)
}

// ensureVectorSchema enables pgvector and creates the embeddings table.
// Degrades gracefully: on a plain-postgres deployment (no vector extension)
// the rest of the service works; memory search reports "not configured".
func (s *Store) ensureVectorSchema(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `CREATE EXTENSION IF NOT EXISTS vector;`); err != nil {
		s.vectorEnabled = false
		log.Printf("[store] pgvector extension unavailable; vector memory disabled: %v", err)
		return nil
	}
	if _, err := s.pool.Exec(ctx, `
CREATE TABLE IF NOT EXISTS session_message_embeddings (
    message_id   BIGINT PRIMARY KEY REFERENCES session_messages(id) ON DELETE CASCADE,
    workspace_id TEXT NOT NULL,
    session_id   TEXT NOT NULL,
    embedding    VECTOR NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS session_message_embeddings_workspace_idx
    ON session_message_embeddings(workspace_id);
`); err != nil {
		s.vectorEnabled = false
		return nil
	}
	s.vectorEnabled = true
	return nil
}

// VectorEnabled reports whether pgvector storage is active.
func (s *Store) VectorEnabled() bool { return s.vectorEnabled }

// EnsureVectorIndex pins the embedding column to a fixed dimension and
// creates the HNSW cosine index. Call once at startup when an embedding
// provider with known dimensions is configured.
func (s *Store) EnsureVectorIndex(ctx context.Context, dims int) error {
	if !s.vectorEnabled || dims <= 0 {
		return nil
	}
	// DDL typmods cannot be parameter-bound; dims is an int we control.
	if _, err := s.pool.Exec(ctx,
		fmt.Sprintf(`ALTER TABLE session_message_embeddings ALTER COLUMN embedding TYPE VECTOR(%d)`, dims)); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `
CREATE INDEX IF NOT EXISTS session_message_embeddings_hnsw_idx
    ON session_message_embeddings USING hnsw (embedding vector_cosine_ops)`)
	return err
}

// ---- Workspaces ----

// workspaceIDPattern is the ACP cwd whitelist — a workspace id doubles as
// the engine-side sync root key and the S3 content prefix, so it is strict.
var workspaceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,127}$`)

// ErrInvalidWorkspaceID is returned when a caller-supplied id fails the
// workspace id whitelist. It wraps the domain-level ErrInvalid.
var ErrInvalidWorkspaceID = fmt.Errorf("store: invalid workspace id: %w", domainerr.ErrInvalid)

// ErrWorkspaceIDTaken is returned when a caller-supplied id exists but is
// owned by a different principal (existence is not leaked to the caller).
// It wraps the domain-level ErrConflict.
var ErrWorkspaceIDTaken = fmt.Errorf("store: workspace id owned by another principal: %w", domainerr.ErrConflict)

// ValidWorkspaceID reports whether id is a legal workspace id.
func ValidWorkspaceID(id string) bool {
	return workspaceIDPattern.MatchString(id)
}

// NewWorkspaceID generates a workspace id that satisfies the ACP cwd
// whitelist ([a-zA-Z0-9][a-zA-Z0-9._-]{0,127}) — it doubles as the
// engine-side sync root key.
func NewWorkspaceID() string {
	return "ws_" + genLowerUUID()
}

// NewSessionID generates an agent session record id.
func NewSessionID() string {
	return "ses_" + genLowerUUID()
}

func genLowerUUID() string {
	return strings.ToLower(uuid.NewString())
}

// CreateWorkspace inserts a workspace. Without a caller-supplied id the
// server generates one; with one, the create is idempotent per owner: an
// existing workspace with the same id owned by the same caller is returned
// unchanged (created=false). An id owned by another principal yields
// ErrWorkspaceIDTaken.
func (s *Store) CreateWorkspace(ctx context.Context, ownerID, name string, id *string) (gen.Workspace, bool, error) {
	wsID := NewWorkspaceID()
	if id != nil && strings.TrimSpace(*id) != "" {
		wsID = strings.TrimSpace(*id)
		if !ValidWorkspaceID(wsID) {
			return gen.Workspace{}, false, ErrInvalidWorkspaceID
		}
	}
	now := time.Now().UTC()
	ws := gen.Workspace{
		Id:        gen.WorkspaceId(wsID),
		Name:      name,
		Status:    gen.Active,
		CreatedAt: now,
		UpdatedAt: now,
	}
	ct, err := s.pool.Exec(ctx,
		`INSERT INTO workspaces (id, owner_id, name) VALUES ($1, $2, $3)
		 ON CONFLICT (id) DO NOTHING`,
		ws.Id, ownerID, ws.Name)
	if err != nil {
		return gen.Workspace{}, false, err
	}
	if ct.RowsAffected() == 0 {
		existing, gerr := s.GetWorkspace(ctx, ownerID, wsID)
		if gerr != nil {
			// Either owned by someone else or the race winner rolled back —
			// both present as "taken" to the caller.
			return gen.Workspace{}, false, ErrWorkspaceIDTaken
		}
		return existing, false, nil
	}
	return ws, true, nil
}

func (s *Store) ListWorkspaces(ctx context.Context, ownerID string, limit, offset int) ([]gen.Workspace, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM workspaces WHERE owner_id = $1`, ownerID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, status, created_at, updated_at FROM workspaces
		 WHERE owner_id = $1 ORDER BY created_at DESC LIMIT $2 OFFSET $3`,
		ownerID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []gen.Workspace
	for rows.Next() {
		var id, name, status string
		var createdAt, updatedAt time.Time
		if err := rows.Scan(&id, &name, &status, &createdAt, &updatedAt); err != nil {
			return nil, 0, err
		}
		out = append(out, gen.Workspace{
			Id: gen.WorkspaceId(id), Name: name, Status: gen.WorkspaceStatus(status),
			CreatedAt: createdAt, UpdatedAt: updatedAt,
		})
	}
	return out, total, rows.Err()
}

func (s *Store) GetWorkspace(ctx context.Context, ownerID, workspaceID string) (gen.Workspace, error) {
	var id, name, status string
	var createdAt, updatedAt time.Time
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, status, created_at, updated_at FROM workspaces
		 WHERE id = $1 AND owner_id = $2`, workspaceID, ownerID).
		Scan(&id, &name, &status, &createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return gen.Workspace{}, ErrNotFound
		}
		return gen.Workspace{}, err
	}
	return gen.Workspace{
		Id: gen.WorkspaceId(id), Name: name, Status: gen.WorkspaceStatus(status),
		CreatedAt: createdAt, UpdatedAt: updatedAt,
	}, nil
}

func (s *Store) UpdateWorkspace(ctx context.Context, ownerID, workspaceID, name string) (gen.Workspace, error) {
	var id, newName, status string
	var createdAt, updatedAt time.Time
	err := s.pool.QueryRow(ctx,
		`UPDATE workspaces SET name = $3, updated_at = now()
		 WHERE id = $1 AND owner_id = $2
		 RETURNING id, name, status, created_at, updated_at`,
		workspaceID, ownerID, name).
		Scan(&id, &newName, &status, &createdAt, &updatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return gen.Workspace{}, ErrNotFound
		}
		return gen.Workspace{}, err
	}
	return gen.Workspace{
		Id: gen.WorkspaceId(id), Name: newName, Status: gen.WorkspaceStatus(status),
		CreatedAt: createdAt, UpdatedAt: updatedAt,
	}, nil
}

// DeleteWorkspace removes the workspace row; sessions and messages cascade.
// Object-storage prefixes are purged by the caller (server layer).
func (s *Store) DeleteWorkspace(ctx context.Context, ownerID, workspaceID string) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM workspaces WHERE id = $1 AND owner_id = $2`, workspaceID, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- Sessions ----

// SessionRecord is a session joined with the workspace owner (internal use).
type SessionRecord struct {
	WorkspaceID   string
	SessionID     string
	Name          string
	Status        string
	AcpsessionID  string
	ResetCount    int
	LastUsedAt    *time.Time
	CreatedAt     time.Time
	WorkspaceName string
}

// ToGen builds the API response shape.
func (r SessionRecord) ToGen() gen.Session {
	out := gen.Session{
		Id:          gen.SessionId(r.SessionID),
		WorkspaceId: gen.WorkspaceId(r.WorkspaceID),
		Name:        r.Name,
		Status:      gen.SessionStatus(r.Status),
		ResetCount:  &r.ResetCount,
		CreatedAt:   r.CreatedAt,
	}
	if r.AcpsessionID != "" {
		out.AgentSessionId = &r.AcpsessionID
	}
	return out
}

// CreateSession inserts a session. Without a caller-supplied id the server
// generates one; with one, the create is idempotent (an existing session with
// that id in the same workspace is returned unchanged, created=false). This
// lets a BFF keep one stable conversation per workflow across deployments and
// concurrent first requests.
func (s *Store) CreateSession(ctx context.Context, ownerID, workspaceID, name string, id *string) (gen.Session, bool, error) {
	if _, err := s.GetWorkspace(ctx, ownerID, workspaceID); err != nil {
		return gen.Session{}, false, err
	}
	sessionID := NewSessionID()
	if id != nil && strings.TrimSpace(*id) != "" {
		sessionID = strings.TrimSpace(*id)
	}
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO sessions (id, workspace_id, name) VALUES ($1, $2, $3)
		 ON CONFLICT (id) DO NOTHING`,
		sessionID, workspaceID, name)
	if err != nil {
		return gen.Session{}, false, err
	}
	created := tag.RowsAffected() > 0
	rec, err := s.GetSession(ctx, ownerID, workspaceID, sessionID)
	if err != nil {
		return gen.Session{}, false, err
	}
	return rec.ToGen(), created, nil
}

// GetSession resolves a session inside a workspace owned by ownerID.
func (s *Store) GetSession(ctx context.Context, ownerID, workspaceID, sessionID string) (SessionRecord, error) {
	var rec SessionRecord
	err := s.pool.QueryRow(ctx,
		`SELECT ses.id, ses.workspace_id, ses.name, ses.status, ses.acp_session_id,
		        ses.reset_count, ses.last_used_at, ses.created_at
		 FROM sessions ses JOIN workspaces ws ON ws.id = ses.workspace_id
		 WHERE ses.id = $1 AND ses.workspace_id = $2 AND ws.owner_id = $3`,
		sessionID, workspaceID, ownerID).
		Scan(&rec.SessionID, &rec.WorkspaceID, &rec.Name, &rec.Status, &rec.AcpsessionID,
			&rec.ResetCount, &rec.LastUsedAt, &rec.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SessionRecord{}, ErrNotFound
		}
		return SessionRecord{}, err
	}
	return rec, nil
}

// GetSessionAnyOwner resolves a session ignoring ownership (used by the
// session manager; ownership is checked by the handler beforehand).
func (s *Store) GetSessionAnyOwner(ctx context.Context, sessionID string) (SessionRecord, error) {
	var rec SessionRecord
	err := s.pool.QueryRow(ctx,
		`SELECT id, workspace_id, name, status, acp_session_id, reset_count, last_used_at, created_at
		 FROM sessions WHERE id = $1`, sessionID).
		Scan(&rec.SessionID, &rec.WorkspaceID, &rec.Name, &rec.Status, &rec.AcpsessionID,
			&rec.ResetCount, &rec.LastUsedAt, &rec.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SessionRecord{}, ErrNotFound
		}
		return SessionRecord{}, err
	}
	return rec, nil
}

func (s *Store) ListSessions(ctx context.Context, ownerID, workspaceID string) ([]gen.Session, error) {
	if _, err := s.GetWorkspace(ctx, ownerID, workspaceID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, workspace_id, name, status, acp_session_id, reset_count, last_used_at, created_at
		 FROM sessions WHERE workspace_id = $1 ORDER BY created_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gen.Session
	for rows.Next() {
		var rec SessionRecord
		if err := rows.Scan(&rec.SessionID, &rec.WorkspaceID, &rec.Name, &rec.Status, &rec.AcpsessionID,
			&rec.ResetCount, &rec.LastUsedAt, &rec.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, rec.ToGen())
	}
	return out, rows.Err()
}

// UpdateSession applies a partial update to a session owned by ownerID.
// Ownership is enforced inside the statement so the update cannot be used to
// mutate another principal's session, even if a caller skips the read check.
func (s *Store) UpdateSession(ctx context.Context, ownerID, workspaceID, sessionID, name string) (gen.Session, error) {
	var rec SessionRecord
	err := s.pool.QueryRow(ctx,
		`UPDATE sessions AS ses SET name = $4
		 FROM workspaces AS ws
		 WHERE ses.id = $1 AND ses.workspace_id = $2
		   AND ws.id = ses.workspace_id AND ws.owner_id = $3
		 RETURNING ses.id, ses.workspace_id, ses.name, ses.status,
		           ses.acp_session_id, ses.reset_count, ses.last_used_at, ses.created_at`,
		sessionID, workspaceID, ownerID, name).
		Scan(&rec.SessionID, &rec.WorkspaceID, &rec.Name, &rec.Status, &rec.AcpsessionID,
			&rec.ResetCount, &rec.LastUsedAt, &rec.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return gen.Session{}, ErrNotFound
		}
		return gen.Session{}, err
	}
	return rec.ToGen(), nil
}

// DefaultSessionName is the client-side convention used by the reference UI.
// The spec keeps `SessionCreate.name` optional, so an empty string is also a
// default name; both are eligible for a one-time agent-generated title.
const DefaultSessionName = "New Session"

// AutoRenameSession renames a session only while its name is still the
// default (empty for spec-level clients, DefaultSessionName for the reference
// UI). The conditional UPDATE is an atomic compare-and-set: a manual rename
// racing the agent-generated title wins, and only one observer can rename. It
// returns updated=false when the name is no longer a default (or the row is
// gone).
func (s *Store) AutoRenameSession(ctx context.Context, workspaceID, sessionID, name string) (gen.Session, bool, error) {
	var rec SessionRecord
	err := s.pool.QueryRow(ctx,
		`UPDATE sessions SET name = $3
		 WHERE id = $1 AND workspace_id = $2 AND name IN ('', $4)
		 RETURNING id, workspace_id, name, status, acp_session_id,
		           reset_count, last_used_at, created_at`,
		sessionID, workspaceID, name, DefaultSessionName).
		Scan(&rec.SessionID, &rec.WorkspaceID, &rec.Name, &rec.Status, &rec.AcpsessionID,
			&rec.ResetCount, &rec.LastUsedAt, &rec.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return gen.Session{}, false, nil
		}
		return gen.Session{}, false, err
	}
	return rec.ToGen(), true, nil
}

// SetSessionStatus updates the session status (idle|running|failed).
func (s *Store) SetSessionStatus(ctx context.Context, status, sessionID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE sessions SET status = $1 WHERE id = $2`, status, sessionID)
	return err
}

// RecordAgentSession persists the established ACP agent session id.
func (s *Store) RecordAgentSession(ctx context.Context, sessionID, acpSessionID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE sessions SET acp_session_id = $1 WHERE id = $2`, acpSessionID, sessionID)
	return err
}

// TouchSession updates last_used_at.
func (s *Store) TouchSession(ctx context.Context, sessionID string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE sessions SET last_used_at = now() WHERE id = $1`, sessionID)
	return err
}

// ResetSession clears the persisted transcript, drops the ACP agent session
// binding and bumps reset_count. Transcript deletion cascades to embeddings.
// Both statements share a transaction so a reset can never leave a fresh ACP
// binding attached to a stale transcript.
func (s *Store) ResetSession(ctx context.Context, sessionID string) (gen.Session, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return gen.Session{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx,
		`DELETE FROM session_messages WHERE session_id = $1`, sessionID); err != nil {
		return gen.Session{}, err
	}
	var rec SessionRecord
	err = tx.QueryRow(ctx,
		`UPDATE sessions SET acp_session_id = '', status = 'idle', reset_count = reset_count + 1
		 WHERE id = $1
		 RETURNING id, workspace_id, name, status, acp_session_id, reset_count, last_used_at, created_at`,
		sessionID).
		Scan(&rec.SessionID, &rec.WorkspaceID, &rec.Name, &rec.Status, &rec.AcpsessionID,
			&rec.ResetCount, &rec.LastUsedAt, &rec.CreatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return gen.Session{}, ErrNotFound
		}
		return gen.Session{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return gen.Session{}, err
	}
	return rec.ToGen(), nil
}

// DeleteSession removes one session row (messages cascade).
func (s *Store) DeleteSession(ctx context.Context, workspaceID, sessionID string) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM sessions WHERE id = $1 AND workspace_id = $2`, sessionID, workspaceID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- Session messages ----

// AppendMessage records one transcript row. metadata is optional turn
// execution info (started_at/duration_ms/status/...), stored on
// assistant/error rows.
func (s *Store) AppendMessage(ctx context.Context, workspaceID, sessionID, role, content string, metadata map[string]interface{}) error {
	_, err := s.pool.Exec(ctx,
		`INSERT INTO session_messages (session_id, workspace_id, role, content, metadata)
		 VALUES ($1, $2, $3, $4, $5)`, sessionID, workspaceID, role, content, metadata)
	return err
}

// ListMessages returns the transcript in chronological order.
func (s *Store) ListMessages(ctx context.Context, sessionID string) ([]gen.SessionMessage, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id::text, role, content, metadata, created_at FROM session_messages
		 WHERE session_id = $1 ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gen.SessionMessage
	for rows.Next() {
		var id, role, content string
		var metadata []byte
		var createdAt time.Time
		if err := rows.Scan(&id, &role, &content, &metadata, &createdAt); err != nil {
			return nil, err
		}
		msg := gen.SessionMessage{
			Id: id, Role: gen.SessionMessageRole(role), Content: content, CreatedAt: createdAt,
		}
		if len(metadata) > 0 && string(metadata) != "null" {
			var m map[string]interface{}
			if err := json.Unmarshal(metadata, &m); err == nil && len(m) > 0 {
				msg.Metadata = &m
			}
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}
