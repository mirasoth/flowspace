package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	gen "github.com/mirasoth/flowspace/internal/apigen"
)

// ---- Tasks (one-shot agent executions in ephemeral ACP sessions) ----

// TaskRecord is the internal task row shape.
type TaskRecord struct {
	ID          string
	WorkspaceID string
	ActionLabel string
	Status      string
	Progress    int
	Result      *string
	Error       *string
	Hints       json.RawMessage
	CreatedAt   time.Time
	UpdatedAt   time.Time
	FinishedAt  *time.Time
}

// ToGen builds the API response shape.
func (r TaskRecord) ToGen() gen.Task {
	out := gen.Task{
		Id:          r.ID,
		WorkspaceId: r.WorkspaceID,
		ActionLabel: r.ActionLabel,
		Status:      gen.TaskStatus(r.Status),
		Progress:    &r.Progress,
		Result:      r.Result,
		Error:       r.Error,
		CreatedAt:   r.CreatedAt,
		UpdatedAt:   r.UpdatedAt,
		FinishedAt:  r.FinishedAt,
	}
	if len(r.Hints) > 0 && string(r.Hints) != "null" {
		var hints gen.TurnHints
		if json.Unmarshal(r.Hints, &hints) == nil {
			out.Hints = &hints
		}
	}
	return out
}

// NewTaskID generates a task record id.
func NewTaskID() string { return "task_" + genLowerUUID() }

func (s *Store) CreateTask(ctx context.Context, ownerID, workspaceID, actionLabel string, hints *gen.TurnHints) (TaskRecord, error) {
	if _, err := s.GetWorkspace(ctx, ownerID, workspaceID); err != nil {
		return TaskRecord{}, err
	}
	var hintsJSON []byte
	if hints != nil {
		var err error
		hintsJSON, err = json.Marshal(hints)
		if err != nil {
			return TaskRecord{}, err
		}
	}
	id := NewTaskID()
	_, err := s.pool.Exec(ctx,
		`INSERT INTO tasks (id, workspace_id, action_label, hints) VALUES ($1, $2, $3, $4)`,
		id, workspaceID, actionLabel, hintsJSON)
	if err != nil {
		return TaskRecord{}, err
	}
	return s.GetTaskAnyOwner(ctx, id)
}

// GetTask resolves a task inside a workspace owned by ownerID.
func (s *Store) GetTask(ctx context.Context, ownerID, workspaceID, taskID string) (TaskRecord, error) {
	return s.scanTask(s.pool.QueryRow(ctx,
		`SELECT t.id, t.workspace_id, t.action_label, t.status, t.progress, t.result, t.error,
		        t.hints, t.created_at, t.updated_at, t.finished_at
		 FROM tasks t JOIN workspaces ws ON ws.id = t.workspace_id
		 WHERE t.id = $1 AND t.workspace_id = $2 AND ws.owner_id = $3`,
		taskID, workspaceID, ownerID))
}

// GetTaskAnyOwner resolves a task ignoring ownership (executor use).
func (s *Store) GetTaskAnyOwner(ctx context.Context, taskID string) (TaskRecord, error) {
	return s.scanTask(s.pool.QueryRow(ctx,
		`SELECT id, workspace_id, action_label, status, progress, result, error,
		        hints, created_at, updated_at, finished_at
		 FROM tasks WHERE id = $1`, taskID))
}

// scanTask fills one task row (pgx.ErrNoRows maps to ErrNotFound).
func (s *Store) scanTask(row pgx.Row) (TaskRecord, error) {
	var rec TaskRecord
	var hints []byte
	err := row.Scan(&rec.ID, &rec.WorkspaceID, &rec.ActionLabel, &rec.Status, &rec.Progress,
		&rec.Result, &rec.Error, &hints, &rec.CreatedAt, &rec.UpdatedAt, &rec.FinishedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return TaskRecord{}, ErrNotFound
		}
		return TaskRecord{}, err
	}
	rec.Hints = json.RawMessage(hints)
	return rec, nil
}

func (s *Store) ListTasks(ctx context.Context, ownerID, workspaceID string) ([]gen.Task, error) {
	if _, err := s.GetWorkspace(ctx, ownerID, workspaceID); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, workspace_id, action_label, status, progress, result, error,
		        hints, created_at, updated_at, finished_at
		 FROM tasks WHERE workspace_id = $1 ORDER BY created_at DESC`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []gen.Task
	for rows.Next() {
		var rec TaskRecord
		var hints []byte
		if err := rows.Scan(&rec.ID, &rec.WorkspaceID, &rec.ActionLabel, &rec.Status, &rec.Progress,
			&rec.Result, &rec.Error, &hints, &rec.CreatedAt, &rec.UpdatedAt, &rec.FinishedAt); err != nil {
			return nil, err
		}
		rec.Hints = json.RawMessage(hints)
		out = append(out, rec.ToGen())
	}
	return out, rows.Err()
}

// ListTasksByStatus returns queued tasks of any owner (executor scan loop).
func (s *Store) ListTasksByStatus(ctx context.Context, status string) ([]TaskRecord, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, workspace_id, action_label, status, progress, result, error,
		        hints, created_at, updated_at, finished_at
		 FROM tasks WHERE status = $1 ORDER BY created_at`, status)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []TaskRecord
	for rows.Next() {
		var rec TaskRecord
		var hints []byte
		if err := rows.Scan(&rec.ID, &rec.WorkspaceID, &rec.ActionLabel, &rec.Status, &rec.Progress,
			&rec.Result, &rec.Error, &hints, &rec.CreatedAt, &rec.UpdatedAt, &rec.FinishedAt); err != nil {
			return nil, err
		}
		rec.Hints = json.RawMessage(hints)
		out = append(out, rec)
	}
	return out, rows.Err()
}

// UpdateTaskStatus transitions the task status (no-op on missing rows so a
// deleted task cannot resurrect).
func (s *Store) UpdateTaskStatus(ctx context.Context, taskID, status string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE tasks SET status = $2, updated_at = now(),
		        finished_at = CASE WHEN $2 IN ('completed','failed','aborted') THEN now() ELSE finished_at END
		 WHERE id = $1`, taskID, status)
	return err
}

// UpdateTaskProgress updates progress (0-100).
func (s *Store) UpdateTaskProgress(ctx context.Context, taskID string, progress int) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE tasks SET progress = $2, updated_at = now() WHERE id = $1`, taskID, progress)
	return err
}

// UpdateTaskError records the failure detail.
func (s *Store) UpdateTaskError(ctx context.Context, taskID, errMsg string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE tasks SET error = $2, updated_at = now() WHERE id = $1`, taskID, errMsg)
	return err
}

// UpdateTaskResult stores the final reply of a completed task.
func (s *Store) UpdateTaskResult(ctx context.Context, taskID, result string) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE tasks SET result = $2, updated_at = now() WHERE id = $1`, taskID, result)
	return err
}

// DeleteTask removes the task row.
func (s *Store) DeleteTask(ctx context.Context, ownerID, workspaceID, taskID string) error {
	tag, err := s.pool.Exec(ctx,
		`DELETE FROM tasks t USING workspaces ws
		 WHERE t.id = $1 AND t.workspace_id = $2 AND ws.id = t.workspace_id AND ws.owner_id = $3`,
		taskID, workspaceID, ownerID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
