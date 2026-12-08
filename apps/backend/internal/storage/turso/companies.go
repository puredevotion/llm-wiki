package turso

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func (s *Store) Companies() repositories.CompanyRepository    { return &companyRepo{s} }
func (s *Store) EventLinks() repositories.EventLinkRepository { return &eventLinkRepo{s} }

type companyRepo struct{ *Store }

const companyCols = "id, name, normalized_name, country, sector, website, description, aliases_json, parent_id, metadata_json, created_at, updated_at"

func scanCompany(sc interface{ Scan(...any) error }) (*domain.Company, error) {
	c := &domain.Company{}
	var aliases, meta, created, updated string
	var parent sql.NullString
	if err := sc.Scan(&c.ID, &c.Name, &c.NormalizedName, &c.Country, &c.Sector, &c.Website, &c.Description,
		&aliases, &parent, &meta, &created, &updated); err != nil {
		return nil, err
	}
	c.ParentID, c.CreatedAt, c.UpdatedAt = parent.String, parseTS(created), parseTS(updated)
	if err := json.Unmarshal([]byte(aliases), &c.Aliases); err != nil || c.Aliases == nil {
		c.Aliases = []string{}
	}
	if err := json.Unmarshal([]byte(meta), &c.Metadata); err != nil || c.Metadata == nil {
		c.Metadata = map[string]any{}
	}
	return c, nil
}

func (r *companyRepo) findOne(ctx context.Context, where string, arg any) (*domain.Company, error) {
	c, err := scanCompany(r.q(ctx).QueryRowContext(ctx, "SELECT "+companyCols+" FROM companies WHERE "+where, arg))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (r *companyRepo) FindByID(ctx context.Context, id string) (*domain.Company, error) {
	return r.findOne(ctx, "id = ?", id)
}

func (r *companyRepo) FindByNormalizedName(ctx context.Context, normalized string) (*domain.Company, error) {
	return r.findOne(ctx, "normalized_name = ?", normalized)
}

// checkParent verifies an optional parent reference explicitly, so a dangling
// one is a domain error whether or not foreign keys are enforced.
func (r *companyRepo) checkParent(ctx context.Context, parentID string) error {
	if parentID == "" {
		return nil
	}
	var n int
	if err := r.q(ctx).QueryRowContext(ctx, "SELECT COUNT(*) FROM companies WHERE id = ?", parentID).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("%w: parent company %q", domain.ErrInvalidReference, parentID)
	}
	return nil
}

func jsonOr(v any, empty string) string {
	b, err := json.Marshal(v)
	if err != nil || string(b) == "null" {
		return empty
	}
	return string(b)
}

func (r *companyRepo) Upsert(ctx context.Context, in *domain.Company) (*domain.Company, repositories.UpsertOutcome, error) {
	var (
		out     *domain.Company
		outcome repositories.UpsertOutcome
	)
	err := r.WithTx(ctx, func(ctx context.Context) error {
		stored, err := r.FindByNormalizedName(ctx, in.NormalizedName)
		if err != nil {
			return err
		}
		if stored == nil {
			c := domain.CloneCompany(in)
			if err := r.checkParent(ctx, c.ParentID); err != nil {
				return err
			}
			if _, err := r.q(ctx).ExecContext(ctx,
				"INSERT INTO companies ("+companyCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)",
				c.ID, c.Name, c.NormalizedName, c.Country, c.Sector, c.Website, c.Description,
				jsonOr(c.Aliases, "[]"), nullable(c.ParentID), jsonOr(c.Metadata, "{}"), fmtTS(c.CreatedAt), fmtTS(c.UpdatedAt)); err != nil {
				return err
			}
			out, outcome = c, repositories.UpsertCreated
			return nil
		}
		merged, changed := domain.MergeCompany(stored, in)
		if !changed {
			out, outcome = stored, repositories.UpsertUnchanged
			return nil
		}
		if merged.ParentID != stored.ParentID {
			if err := r.checkParent(ctx, merged.ParentID); err != nil {
				return err
			}
		}
		merged.UpdatedAt = in.UpdatedAt
		if _, err := r.q(ctx).ExecContext(ctx,
			"UPDATE companies SET country = ?, sector = ?, website = ?, description = ?, aliases_json = ?, parent_id = ?, metadata_json = ?, updated_at = ? WHERE id = ?",
			merged.Country, merged.Sector, merged.Website, merged.Description, jsonOr(merged.Aliases, "[]"),
			nullable(merged.ParentID), jsonOr(merged.Metadata, "{}"), fmtTS(merged.UpdatedAt), merged.ID); err != nil {
			return err
		}
		out, outcome = merged, repositories.UpsertUpdated
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, outcome, nil
}

func (r *companyRepo) List(ctx context.Context, f repositories.CompanyFilter) ([]*domain.Company, error) {
	var conds []string
	var args []any
	if f.ParentID != "" {
		conds = append(conds, "parent_id = ?")
		args = append(args, f.ParentID)
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		pat := "%" + escapeLike(q) + "%"
		clause := `name LIKE ? ESCAPE '\' OR aliases_json LIKE ? ESCAPE '\'`
		args = append(args, pat, pat)
		if n := domain.NormalizeCompanyName(q); n != "" {
			clause += ` OR normalized_name LIKE ? ESCAPE '\'`
			args = append(args, "%"+escapeLike(n)+"%")
		}
		conds = append(conds, "("+clause+")")
	}
	query := "SELECT " + companyCols + " FROM companies"
	if len(conds) > 0 {
		query += " WHERE " + strings.Join(conds, " AND ")
	}
	query += " ORDER BY name COLLATE NOCASE ASC, id ASC"
	if f.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, f.Limit)
	}
	rows, err := r.q(ctx).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Company
	for rows.Next() {
		c, err := scanCompany(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

type eventLinkRepo struct{ *Store }

// linkTables maps an entity kind to its link table and columns (fixed names,
// never user input).
var linkTables = map[string]struct{ table, col, ref string }{
	"company": {"event_companies", "company_id", "companies"},
	"project": {"event_projects", "project_id", "projects"},
	"actor":   {"event_actors", "actor_id", "actors"},
}

func (r *eventLinkRepo) link(ctx context.Context, kind string, l domain.EventLink) error {
	t := linkTables[kind]
	return r.WithTx(ctx, func(ctx context.Context) error {
		for _, ref := range []struct{ table, id, what string }{{"events", l.EventID, "event"}, {t.ref, l.EntityID, kind}} {
			var n int
			if err := r.q(ctx).QueryRowContext(ctx, "SELECT COUNT(*) FROM "+ref.table+" WHERE id = ?", ref.id).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				return fmt.Errorf("%w: %s %q", domain.ErrInvalidReference, ref.what, ref.id)
			}
		}
		if kind == "company" {
			_, err := r.q(ctx).ExecContext(ctx,
				"INSERT INTO event_companies (event_id, company_id, role, occurred_at) VALUES (?, ?, ?, ?) ON CONFLICT(event_id, company_id) DO UPDATE SET role = excluded.role, occurred_at = excluded.occurred_at",
				l.EventID, l.EntityID, l.Role, fmtTS(l.OccurredAt))
			return err
		}
		_, err := r.q(ctx).ExecContext(ctx,
			"INSERT INTO "+t.table+" (event_id, "+t.col+", occurred_at) VALUES (?, ?, ?) ON CONFLICT(event_id, "+t.col+") DO UPDATE SET occurred_at = excluded.occurred_at",
			l.EventID, l.EntityID, fmtTS(l.OccurredAt))
		return err
	})
}

func (r *eventLinkRepo) LinkCompany(ctx context.Context, l domain.EventLink) error {
	return r.link(ctx, "company", l)
}

func (r *eventLinkRepo) LinkProject(ctx context.Context, l domain.EventLink) error {
	return r.link(ctx, "project", l)
}

func (r *eventLinkRepo) list(ctx context.Context, kind, entityID string, limit int) ([]domain.EventLink, error) {
	t := linkTables[kind]
	role := "role"
	if kind != "company" {
		role = "''"
	}
	q := "SELECT event_id, " + t.col + ", " + role + ", occurred_at FROM " + t.table + " WHERE " + t.col + " = ? ORDER BY occurred_at DESC, event_id DESC"
	args := []any{entityID}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := r.q(ctx).QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []domain.EventLink{}
	for rows.Next() {
		var l domain.EventLink
		var at string
		if err := rows.Scan(&l.EventID, &l.EntityID, &l.Role, &at); err != nil {
			return nil, err
		}
		l.OccurredAt = parseTS(at)
		out = append(out, l)
	}
	return out, rows.Err()
}

func (r *eventLinkRepo) CompanyEvents(ctx context.Context, companyID string, limit int) ([]domain.EventLink, error) {
	return r.list(ctx, "company", companyID, limit)
}

func (r *eventLinkRepo) ProjectEvents(ctx context.Context, projectID string, limit int) ([]domain.EventLink, error) {
	return r.list(ctx, "project", projectID, limit)
}

func (r *eventLinkRepo) LinkActor(ctx context.Context, l domain.EventLink) error {
	return r.link(ctx, "actor", l)
}

func (r *eventLinkRepo) ActorEvents(ctx context.Context, actorID string, limit int) ([]domain.EventLink, error) {
	return r.list(ctx, "actor", actorID, limit)
}

func (r *eventLinkRepo) unlink(ctx context.Context, kind, eventID, entityID string) error {
	t := linkTables[kind]
	_, err := r.q(ctx).ExecContext(ctx, "DELETE FROM "+t.table+" WHERE event_id = ? AND "+t.col+" = ?", eventID, entityID)
	return err
}

func (r *eventLinkRepo) UnlinkProject(ctx context.Context, eventID, projectID string) error {
	return r.unlink(ctx, "project", eventID, projectID)
}

func (r *eventLinkRepo) UnlinkActor(ctx context.Context, eventID, actorID string) error {
	return r.unlink(ctx, "actor", eventID, actorID)
}
