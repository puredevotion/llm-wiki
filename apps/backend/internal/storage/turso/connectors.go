package turso

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func (s *Store) Connectors() repositories.ConnectorRepository { return &connectorRepo{s} }

type connectorRepo struct{ *Store }

const connectorCols = "kind, config_json, secrets_enc, status, last_checked_at, last_error, updated_at"

func scanConnector(sc interface{ Scan(...any) error }) (*domain.Connector, error) {
	c := &domain.Connector{}
	var cfg, updated string
	var checked sql.NullString
	if err := sc.Scan(&c.Kind, &cfg, &c.SecretsSealed, &c.Status, &checked, &c.LastError, &updated); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(cfg), &c.Config); err != nil || c.Config == nil {
		c.Config = map[string]string{}
	}
	if checked.Valid && checked.String != "" {
		t := parseTS(checked.String)
		c.LastCheckedAt = &t
	}
	c.UpdatedAt = parseTS(updated)
	return c, nil
}

func (r *connectorRepo) Get(ctx context.Context, kind string) (*domain.Connector, error) {
	c, err := scanConnector(r.q(ctx).QueryRowContext(ctx, "SELECT "+connectorCols+" FROM connectors WHERE kind = ?", kind))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return c, err
}

func (r *connectorRepo) List(ctx context.Context) ([]*domain.Connector, error) {
	rows, err := r.q(ctx).QueryContext(ctx, "SELECT "+connectorCols+" FROM connectors ORDER BY kind")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.Connector
	for rows.Next() {
		c, err := scanConnector(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (r *connectorRepo) Save(ctx context.Context, c *domain.Connector) error {
	cfg, err := json.Marshal(c.Config)
	if err != nil {
		return err
	}
	if c.Config == nil {
		cfg = []byte("{}")
	}
	var checked any
	if c.LastCheckedAt != nil {
		checked = fmtTS(*c.LastCheckedAt)
	}
	_, err = r.q(ctx).ExecContext(ctx, `INSERT INTO connectors (`+connectorCols+`) VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(kind) DO UPDATE SET config_json = excluded.config_json, secrets_enc = excluded.secrets_enc,
  status = excluded.status, last_checked_at = excluded.last_checked_at, last_error = excluded.last_error, updated_at = excluded.updated_at`,
		c.Kind, string(cfg), c.SecretsSealed, c.Status, checked, c.LastError, fmtTS(c.UpdatedAt))
	return err
}

func (r *connectorRepo) RecordCheck(ctx context.Context, expected *domain.Connector, status, lastError string, checkedAt time.Time) (bool, error) {
	cfg, err := json.Marshal(expected.Config)
	if err != nil {
		return false, err
	}
	if expected.Config == nil {
		cfg = []byte("{}")
	}
	res, err := r.q(ctx).ExecContext(ctx, `UPDATE connectors SET status = ?, last_error = ?, last_checked_at = ?
WHERE kind = ? AND updated_at = ? AND config_json = ? AND secrets_enc IS ?`,
		status, lastError, fmtTS(checkedAt), expected.Kind, fmtTS(expected.UpdatedAt), string(cfg), expected.SecretsSealed)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (r *connectorRepo) Delete(ctx context.Context, kind string) error {
	_, err := r.q(ctx).ExecContext(ctx, "DELETE FROM connectors WHERE kind = ?", kind)
	return err
}
