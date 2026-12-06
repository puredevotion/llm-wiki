package turso

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

type txCtxKey struct{}

// dbtx is the part of *sql.DB and *sql.Tx the repositories use.
type dbtx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// q returns the transaction carried by ctx (see WithTx), or the pool.
func (s *Store) q(ctx context.Context) dbtx {
	if tx, ok := ctx.Value(txCtxKey{}).(*sql.Tx); ok {
		return tx
	}
	return s.db
}

// WithTx runs fn in one transaction. Repositories of this store called with
// the ctx given to fn join it. A nested call joins the outer transaction.
func (s *Store) WithTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if _, ok := ctx.Value(txCtxKey{}).(*sql.Tx); ok {
		return fn(ctx)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(context.WithValue(ctx, txCtxKey{}, tx)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Events() repositories.EventOutbox { return &eventRepo{s} }

type eventRepo struct{ *Store }

func (r *eventRepo) Publish(ctx context.Context, e *domain.DomainEvent) error {
	payload := string(e.Payload)
	if payload == "" {
		payload = "{}"
	}
	_, err := r.q(ctx).ExecContext(ctx,
		"INSERT INTO domain_events (id, type, actor_id, subject_id, subject_kind, occurred_at, request_id, payload_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		e.ID, e.Type, e.ActorID, e.SubjectID, e.SubjectKind, fmtTS(e.OccurredAt), e.RequestID, payload)
	return err
}

const eventCols = "id, type, actor_id, subject_id, subject_kind, occurred_at, request_id, payload_json"

func scanEvent(sc interface{ Scan(...any) error }, extra ...any) (*domain.DomainEvent, error) {
	e := &domain.DomainEvent{}
	var occurred, payload string
	dest := append([]any{&e.ID, &e.Type, &e.ActorID, &e.SubjectID, &e.SubjectKind, &occurred, &e.RequestID, &payload}, extra...)
	if err := sc.Scan(dest...); err != nil {
		return nil, err
	}
	e.OccurredAt = parseTS(occurred)
	e.Payload = json.RawMessage(payload)
	return e, nil
}

func (r *eventRepo) Pending(ctx context.Context, limit, maxAttempts int) ([]*domain.DomainEvent, error) {
	rows, err := r.q(ctx).QueryContext(ctx,
		"SELECT "+eventCols+" FROM domain_events WHERE published_at IS NULL AND attempts < ? ORDER BY occurred_at ASC, rowid ASC LIMIT ?",
		maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.DomainEvent
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *eventRepo) MarkPublished(ctx context.Context, id string, at time.Time) error {
	_, err := r.q(ctx).ExecContext(ctx, "UPDATE domain_events SET published_at = ?, last_error = '' WHERE id = ?", fmtTS(at), id)
	return err
}

func (r *eventRepo) MarkFailed(ctx context.Context, id, errText string) error {
	_, err := r.q(ctx).ExecContext(ctx, "UPDATE domain_events SET attempts = attempts + 1, last_error = ? WHERE id = ?", errText, id)
	return err
}

func (r *eventRepo) Get(ctx context.Context, id string) (*repositories.OutboxRow, error) {
	var published sql.NullString
	row := &repositories.OutboxRow{}
	e, err := scanEvent(r.q(ctx).QueryRowContext(ctx,
		"SELECT "+eventCols+", published_at, attempts, last_error FROM domain_events WHERE id = ?", id),
		&published, &row.Attempts, &row.LastError)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	row.Event = e
	if published.Valid {
		t := parseTS(published.String)
		row.PublishedAt = &t
	}
	return row, nil
}

func (r *eventRepo) Query(ctx context.Context, f domain.EventFilter) ([]*domain.Activity, error) {
	where := []string{"1=1"}
	var args []any
	if f.ActorID != "" {
		where = append(where, "e.actor_id = ?")
		args = append(args, f.ActorID)
	}
	if f.Entity != "" {
		clause := "e.subject_id = ? OR e.actor_id = ?"
		args = append(args, f.Entity, f.Entity)
		if len(f.ActionKeys) > 0 {
			ph := strings.TrimSuffix(strings.Repeat("?,", len(f.ActionKeys)), ",")
			clause += " OR e.request_id IN (" + ph + ") OR e.id IN (" + ph + ")"
			for i := 0; i < 2; i++ {
				for _, k := range f.ActionKeys {
					args = append(args, k)
				}
			}
		}
		where = append(where, "("+clause+")")
	}
	if f.From != nil {
		where = append(where, "e.occurred_at >= ?")
		args = append(args, fmtTS(*f.From))
	}
	if f.To != nil {
		where = append(where, "e.occurred_at <= ?")
		args = append(args, fmtTS(*f.To))
	}
	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	args = append(args, limit)
	rows, err := r.q(ctx).QueryContext(ctx,
		"SELECT e.id, e.type, e.actor_id, e.subject_id, e.subject_kind, e.occurred_at, e.request_id, e.payload_json, COALESCE(a.display_name, '') "+
			"FROM domain_events e LEFT JOIN actors a ON a.id = e.actor_id WHERE "+strings.Join(where, " AND ")+
			" ORDER BY e.occurred_at DESC, e.rowid DESC LIMIT ?", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Activity
	for rows.Next() {
		var name string
		e, err := scanEvent(rows, &name)
		if err != nil {
			return nil, err
		}
		out = append(out, &domain.Activity{
			ID: e.ID, Type: e.Type, ActorID: e.ActorID, ActorName: name, SubjectKind: e.SubjectKind, SubjectID: e.SubjectID,
			OccurredAt: e.OccurredAt, RequestID: e.RequestID, Summary: e.Summary(name), Related: []domain.RelatedEntity{},
		})
	}
	return out, rows.Err()
}
