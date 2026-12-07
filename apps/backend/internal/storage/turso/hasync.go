package turso

import (
	"context"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func (s *Store) HASync() repositories.HASyncRepository { return &haSyncRepo{s} }

type haSyncRepo struct{ *Store }

const haSyncCols = "kind, kb_id, ha_entity, ha_uid, kb_hash, ha_hash, kb_updated_at, ha_observed_at, state, note, last_synced_at"

// optTS stores a zero time as an empty string.
func optTS(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return fmtTS(t)
}

func readTS(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	return parseTS(s)
}

func (r *haSyncRepo) List(ctx context.Context, kind string) ([]*domain.HASyncItem, error) {
	rows, err := r.q(ctx).QueryContext(ctx, "SELECT "+haSyncCols+" FROM ha_sync_items WHERE kind = ? ORDER BY kb_id", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.HASyncItem
	for rows.Next() {
		it := &domain.HASyncItem{}
		var kbAt, haAt, last string
		if err := rows.Scan(&it.Kind, &it.KBID, &it.HAEntity, &it.HAUID, &it.KBHash, &it.HAHash, &kbAt, &haAt, &it.State, &it.Note, &last); err != nil {
			return nil, err
		}
		it.KBUpdatedAt, it.HAObservedAt, it.LastSyncedAt = readTS(kbAt), readTS(haAt), readTS(last)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (r *haSyncRepo) Save(ctx context.Context, it *domain.HASyncItem) error {
	state := it.State
	if state == "" {
		state = domain.HASyncSynced
	}
	_, err := r.q(ctx).ExecContext(ctx,
		"INSERT INTO ha_sync_items ("+haSyncCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(kind, kb_id) DO UPDATE SET ha_entity=excluded.ha_entity, ha_uid=excluded.ha_uid, kb_hash=excluded.kb_hash, ha_hash=excluded.ha_hash, kb_updated_at=excluded.kb_updated_at, ha_observed_at=excluded.ha_observed_at, state=excluded.state, note=excluded.note, last_synced_at=excluded.last_synced_at",
		it.Kind, it.KBID, it.HAEntity, it.HAUID, it.KBHash, it.HAHash, optTS(it.KBUpdatedAt), optTS(it.HAObservedAt), state, it.Note, optTS(it.LastSyncedAt))
	return err
}

func (r *haSyncRepo) Delete(ctx context.Context, kind, kbID string) error {
	_, err := r.q(ctx).ExecContext(ctx, "DELETE FROM ha_sync_items WHERE kind = ? AND kb_id = ?", kind, kbID)
	return err
}

func (r *haSyncRepo) ListUnlinked(ctx context.Context, kind string) ([]*domain.HASyncUnlinked, error) {
	rows, err := r.q(ctx).QueryContext(ctx, "SELECT kind, ha_entity, ha_uid, kb_id, unlinked_at FROM ha_sync_unlinked WHERE kind = ? ORDER BY ha_entity, ha_uid", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*domain.HASyncUnlinked
	for rows.Next() {
		u := &domain.HASyncUnlinked{}
		var at string
		if err := rows.Scan(&u.Kind, &u.HAEntity, &u.HAUID, &u.KBID, &at); err != nil {
			return nil, err
		}
		u.UnlinkedAt = readTS(at)
		out = append(out, u)
	}
	return out, rows.Err()
}

func (r *haSyncRepo) SaveUnlinked(ctx context.Context, u *domain.HASyncUnlinked) error {
	_, err := r.q(ctx).ExecContext(ctx,
		"INSERT INTO ha_sync_unlinked (kind, ha_entity, ha_uid, kb_id, unlinked_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT(kind, ha_entity, ha_uid) DO UPDATE SET kb_id=excluded.kb_id, unlinked_at=excluded.unlinked_at",
		u.Kind, u.HAEntity, u.HAUID, u.KBID, optTS(u.UnlinkedAt))
	return err
}

func (r *haSyncRepo) DeleteUnlinked(ctx context.Context, kind, entity, uid string) error {
	_, err := r.q(ctx).ExecContext(ctx, "DELETE FROM ha_sync_unlinked WHERE kind = ? AND ha_entity = ? AND ha_uid = ?", kind, entity, uid)
	return err
}
