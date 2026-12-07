package turso

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func (s *Store) Projects() repositories.ProjectRepository { return &projectRepo{s} }
func (s *Store) Tasks() repositories.TaskRepository       { return &taskRepo{s} }

type projectRepo struct{ *Store }

const projectCols = "id, name, status, description, metadata_json, created_at, updated_at"

func (r *projectRepo) Save(ctx context.Context, p *domain.Project) error {
	meta, err := json.Marshal(p.Metadata)
	if err != nil || p.Metadata == nil {
		meta = []byte("{}")
	}
	_, err = r.q(ctx).ExecContext(ctx,
		"INSERT INTO projects ("+projectCols+") VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET name=excluded.name, status=excluded.status, description=excluded.description, metadata_json=excluded.metadata_json, updated_at=excluded.updated_at",
		p.ID, p.Name, string(p.Status), p.Description, string(meta), fmtTS(p.CreatedAt), fmtTS(p.UpdatedAt))
	return err
}

func scanProject(sc interface{ Scan(...any) error }) (*domain.Project, error) {
	p := &domain.Project{}
	var status, meta, created, updated string
	if err := sc.Scan(&p.ID, &p.Name, &status, &p.Description, &meta, &created, &updated); err != nil {
		return nil, err
	}
	p.Status, p.CreatedAt, p.UpdatedAt = domain.ProjectStatus(status), parseTS(created), parseTS(updated)
	if err := json.Unmarshal([]byte(meta), &p.Metadata); err != nil || p.Metadata == nil {
		p.Metadata = map[string]any{}
	}
	return p, nil
}

func (r *projectRepo) FindByID(ctx context.Context, id string) (*domain.Project, error) {
	p, err := scanProject(r.q(ctx).QueryRowContext(ctx, "SELECT "+projectCols+" FROM projects WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return p, err
}

func (r *projectRepo) List(ctx context.Context, status domain.ProjectStatus, limit int) ([]*domain.Project, error) {
	q := "SELECT " + projectCols + " FROM projects"
	var args []any
	if status != "" {
		q += " WHERE status = ?"
		args = append(args, string(status))
	}
	q += " ORDER BY created_at DESC, id DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

type taskRepo struct{ *Store }

const taskCols = "id, title, notes, status, project_id, assignee_actor_id, waiting_on_actor_id, context, due_at, scheduled_at, completed_at, position, ha_list, created_at, updated_at"

func nullableTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return fmtTS(*t)
}

func optTime(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t := parseTS(ns.String)
	return &t
}

// exists reports whether a row with that id is in table (a fixed name).
func exists(ctx context.Context, tx *sql.Tx, table, id string) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+table+" WHERE id = ?", id).Scan(&n)
	return n > 0, err
}

// checkRefs verifies the optional references explicitly, so a dangling one is
// a domain error whether or not the database enforces foreign keys.
func checkRefs(ctx context.Context, tx *sql.Tx, t *domain.Task) error {
	for _, ref := range []struct{ table, id string }{
		{"projects", t.ProjectID}, {"actors", t.AssigneeActorID}, {"actors", t.WaitingOnActorID},
	} {
		if ref.id == "" {
			continue
		}
		ok, err := exists(ctx, tx, ref.table, ref.id)
		if err != nil {
			return err
		}
		if !ok {
			return fmt.Errorf("%w: %s %q", domain.ErrInvalidReference, strings.TrimSuffix(ref.table, "s"), ref.id)
		}
	}
	return nil
}

func (r *taskRepo) Save(ctx context.Context, t *domain.Task) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := checkRefs(ctx, tx, t); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		"INSERT INTO tasks ("+taskCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET title=excluded.title, notes=excluded.notes, status=excluded.status, project_id=excluded.project_id, assignee_actor_id=excluded.assignee_actor_id, waiting_on_actor_id=excluded.waiting_on_actor_id, context=excluded.context, due_at=excluded.due_at, scheduled_at=excluded.scheduled_at, completed_at=excluded.completed_at, position=excluded.position, ha_list=excluded.ha_list, updated_at=excluded.updated_at",
		t.ID, t.Title, t.Notes, string(t.Status), nullable(t.ProjectID), nullable(t.AssigneeActorID), nullable(t.WaitingOnActorID), t.Context,
		nullableTime(t.DueAt), nullableTime(t.ScheduledAt), nullableTime(t.CompletedAt), t.Position, t.HAList, fmtTS(t.CreatedAt), fmtTS(t.UpdatedAt)); err != nil {
		if strings.Contains(strings.ToUpper(err.Error()), "FOREIGN KEY") {
			return fmt.Errorf("%w: %v", domain.ErrInvalidReference, err)
		}
		return err
	}
	return tx.Commit()
}

func scanTask(sc interface{ Scan(...any) error }) (*domain.Task, error) {
	t := &domain.Task{}
	var status, created, updated string
	var project, assignee, waiting, due, sched, completed sql.NullString
	if err := sc.Scan(&t.ID, &t.Title, &t.Notes, &status, &project, &assignee, &waiting, &t.Context, &due, &sched, &completed, &t.Position, &t.HAList, &created, &updated); err != nil {
		return nil, err
	}
	t.Status, t.CreatedAt, t.UpdatedAt = domain.TaskStatus(status), parseTS(created), parseTS(updated)
	t.ProjectID, t.AssigneeActorID, t.WaitingOnActorID = project.String, assignee.String, waiting.String
	t.DueAt, t.ScheduledAt, t.CompletedAt = optTime(due), optTime(sched), optTime(completed)
	return t, nil
}

func (r *taskRepo) FindByID(ctx context.Context, id string) (*domain.Task, error) {
	t, err := scanTask(r.db.QueryRowContext(ctx, "SELECT "+taskCols+" FROM tasks WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return t, err
}

// where builds the WHERE clause (with a leading space) for a filter.
func (f taskFilterSQL) where() (string, []any) {
	var conds []string
	var args []any
	add := func(cond string, v any) {
		conds = append(conds, cond)
		args = append(args, v)
	}
	if f.Status != "" {
		add("status = ?", string(f.Status))
	}
	if f.ProjectID != "" {
		add("project_id = ?", f.ProjectID)
	}
	if f.AssigneeActorID != "" {
		add("assignee_actor_id = ?", f.AssigneeActorID)
	}
	if f.DueFrom != nil {
		add("due_at >= ?", fmtTS(*f.DueFrom))
	}
	if f.DueBefore != nil {
		add("due_at < ?", fmtTS(*f.DueBefore))
	}
	if f.ExcludeDone {
		conds = append(conds, "status <> 'done'")
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

type taskFilterSQL repositories.TaskFilter

func (r *taskRepo) List(ctx context.Context, f repositories.TaskFilter) ([]*domain.Task, error) {
	where, args := taskFilterSQL(f).where()
	q := "SELECT " + taskCols + " FROM tasks" + where + " ORDER BY position ASC, created_at ASC, id ASC"
	if f.Limit > 0 {
		q += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := r.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (r *taskRepo) Count(ctx context.Context, f repositories.TaskFilter) (int, error) {
	where, args := taskFilterSQL(f).where()
	var n int
	err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM tasks"+where, args...).Scan(&n)
	return n, err
}
