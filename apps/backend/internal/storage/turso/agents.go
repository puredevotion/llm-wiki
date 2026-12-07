package turso

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// tsLayout is fixed width and UTC so timestamps compare correctly as text.
const tsLayout = "2006-01-02T15:04:05.000000000Z"

func fmtTS(t time.Time) string { return t.UTC().Format(tsLayout) }

func parseTS(s string) time.Time {
	t, _ := time.Parse(tsLayout, s)
	return t
}

func (s *Store) Agents() repositories.AgentRepository       { return &agentRepo{s} }
func (s *Store) Approvals() repositories.ApprovalRepository { return &approvalRepo{s} }
func (s *Store) Audit() repositories.AuditRepository        { return &auditRepo{s} }

type agentRepo struct{ *Store }

func kindOrDefault(k domain.AgentKind) domain.AgentKind {
	if k == "" {
		return domain.AgentMachine
	}
	return k
}

func (r *agentRepo) Save(ctx context.Context, a *domain.Agent) error {
	return r.WithTx(ctx, func(ctx context.Context) error {
		q := r.q(ctx)
		if _, err := q.ExecContext(ctx,
			"INSERT INTO agents (id, name, token_hash, status, created_at, kind, created_by) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT(id) DO UPDATE SET name=excluded.name, token_hash=excluded.token_hash, status=excluded.status, kind=excluded.kind",
			a.ID, a.Name, a.TokenHash, string(a.Status), fmtTS(a.CreatedAt), string(kindOrDefault(a.Kind)), a.CreatedBy); err != nil {
			return err
		}
		if _, err := q.ExecContext(ctx, "DELETE FROM agent_grants WHERE agent_id = ?", a.ID); err != nil {
			return err
		}
		for _, g := range a.Grants {
			if _, err := q.ExecContext(ctx, "INSERT INTO agent_grants (agent_id, pattern, tier) VALUES (?, ?, ?) ON CONFLICT(agent_id, pattern) DO UPDATE SET tier=excluded.tier", a.ID, g.Pattern, string(g.Tier)); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *agentRepo) load(ctx context.Context, where string, args ...any) ([]*domain.Agent, error) {
	rows, err := r.q(ctx).QueryContext(ctx, "SELECT id, name, token_hash, status, created_at, kind, created_by FROM agents "+where+" ORDER BY created_at ASC, id ASC", args...)
	if err != nil {
		return nil, err
	}
	var out []*domain.Agent
	for rows.Next() {
		a := &domain.Agent{}
		var status, created, kind string
		if err := rows.Scan(&a.ID, &a.Name, &a.TokenHash, &status, &created, &kind, &a.CreatedBy); err != nil {
			rows.Close()
			return nil, err
		}
		a.Status, a.CreatedAt, a.Kind = domain.AgentStatus(status), parseTS(created), domain.AgentKind(kind)
		out = append(out, a)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, a := range out {
		grows, err := r.q(ctx).QueryContext(ctx, "SELECT pattern, tier FROM agent_grants WHERE agent_id = ? ORDER BY pattern", a.ID)
		if err != nil {
			return nil, err
		}
		for grows.Next() {
			var g domain.Grant
			var tier string
			if err := grows.Scan(&g.Pattern, &tier); err != nil {
				grows.Close()
				return nil, err
			}
			g.Tier = domain.Tier(tier)
			a.Grants = append(a.Grants, g)
		}
		if err := grows.Close(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *agentRepo) FindByID(ctx context.Context, id string) (*domain.Agent, error) {
	list, err := r.load(ctx, "WHERE id = ?", id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

func (r *agentRepo) FindByTokenHash(ctx context.Context, tokenHash string) (*domain.Agent, error) {
	list, err := r.load(ctx, "WHERE token_hash = ?", tokenHash)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

func (r *agentRepo) List(ctx context.Context) ([]*domain.Agent, error) {
	return r.load(ctx, "")
}

func (r *agentRepo) SetStatus(ctx context.Context, id string, status domain.AgentStatus) (bool, error) {
	res, err := r.q(ctx).ExecContext(ctx, "UPDATE agents SET status = ? WHERE id = ?", string(status), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

type approvalRepo struct{ *Store }

const approvalCols = "id, agent_id, tool, capability, args_json, status, created_at, expires_at, decided_by, decided_at, result_status, args_hash"

func scanApproval(sc interface{ Scan(...any) error }) (*domain.Approval, error) {
	a := &domain.Approval{}
	var args, status, created, expires string
	var decidedAt sql.NullString
	if err := sc.Scan(&a.ID, &a.AgentID, &a.Tool, &a.Capability, &args, &status, &created, &expires, &a.DecidedBy, &decidedAt, &a.ResultStatus, &a.ArgsHash); err != nil {
		return nil, err
	}
	a.Args = json.RawMessage(args)
	a.Status = domain.ApprovalStatus(status)
	a.CreatedAt, a.ExpiresAt = parseTS(created), parseTS(expires)
	if decidedAt.Valid {
		t := parseTS(decidedAt.String)
		a.DecidedAt = &t
	}
	return a, nil
}

func (r *approvalRepo) Create(ctx context.Context, a *domain.Approval) error {
	_, err := r.q(ctx).ExecContext(ctx,
		"INSERT INTO approvals (id, agent_id, tool, capability, args_json, status, created_at, expires_at, args_hash) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)",
		a.ID, a.AgentID, a.Tool, a.Capability, string(a.Args), string(a.Status), fmtTS(a.CreatedAt), fmtTS(a.ExpiresAt), a.ArgsHash)
	return err
}

func (r *approvalRepo) FindByID(ctx context.Context, id string) (*domain.Approval, error) {
	a, err := scanApproval(r.q(ctx).QueryRowContext(ctx, "SELECT "+approvalCols+" FROM approvals WHERE id = ?", id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return a, err
}

func (r *approvalRepo) List(ctx context.Context, status domain.ApprovalStatus, limit int) ([]*domain.Approval, error) {
	q := "SELECT " + approvalCols + " FROM approvals"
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
	rows, err := r.q(ctx).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (r *approvalRepo) Decide(ctx context.Context, id string, status domain.ApprovalStatus, by string, at time.Time) (bool, error) {
	res, err := r.q(ctx).ExecContext(ctx, "UPDATE approvals SET status = ?, decided_by = ?, decided_at = ? WHERE id = ? AND status = 'pending'", string(status), by, fmtTS(at), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *approvalRepo) SetResult(ctx context.Context, id, resultStatus string) error {
	_, err := r.q(ctx).ExecContext(ctx, "UPDATE approvals SET result_status = ? WHERE id = ?", resultStatus, id)
	return err
}

func (r *approvalRepo) Reopen(ctx context.Context, id string) (bool, error) {
	res, err := r.q(ctx).ExecContext(ctx, "UPDATE approvals SET status = 'pending', decided_by = '', decided_at = NULL, result_status = '' WHERE id = ? AND status = 'approved'", id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (r *approvalRepo) ExpirePending(ctx context.Context, now time.Time) ([]*domain.Approval, error) {
	rows, err := r.q(ctx).QueryContext(ctx, "UPDATE approvals SET status = 'expired' WHERE status = 'pending' AND expires_at <= ? RETURNING "+approvalCols, fmtTS(now))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Approval
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

type auditRepo struct{ *Store }

func (r *auditRepo) Append(ctx context.Context, e *domain.AuditEntry) error {
	_, err := r.q(ctx).ExecContext(ctx,
		"INSERT INTO audit_log (id, agent_id, tool, capability, decision, args_hash, args_summary, result_status, request_id, approval_id, decided_by, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
		e.ID, e.AgentID, e.Tool, e.Capability, e.Decision, e.ArgsHash, e.ArgsSummary, e.ResultStatus, e.RequestID, e.ApprovalID, e.DecidedBy, fmtTS(e.CreatedAt))
	return err
}

func (r *auditRepo) List(ctx context.Context, agentID string, limit int) ([]*domain.AuditEntry, error) {
	q := "SELECT id, agent_id, tool, capability, decision, args_hash, args_summary, result_status, request_id, approval_id, decided_by, created_at FROM audit_log"
	var args []any
	if agentID != "" {
		q += " WHERE agent_id = ?"
		args = append(args, agentID)
	}
	q += " ORDER BY created_at DESC, rowid DESC"
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := r.q(ctx).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.AuditEntry
	for rows.Next() {
		e := &domain.AuditEntry{}
		var created string
		if err := rows.Scan(&e.ID, &e.AgentID, &e.Tool, &e.Capability, &e.Decision, &e.ArgsHash, &e.ArgsSummary, &e.ResultStatus, &e.RequestID, &e.ApprovalID, &e.DecidedBy, &created); err != nil {
			return nil, err
		}
		e.CreatedAt = parseTS(created)
		out = append(out, e)
	}
	return out, rows.Err()
}
