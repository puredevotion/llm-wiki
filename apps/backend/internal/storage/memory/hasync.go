package memory

import (
	"context"
	"sort"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// HASync is the in-memory HASyncRepository.
type HASync struct{ *Store }

var _ repositories.HASyncRepository = HASync{}

func (s *Store) HASync() HASync { return HASync{s} }

func (r HASync) List(_ context.Context, kind string) ([]*domain.HASyncItem, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.HASyncItem
	for k, it := range r.haSync {
		if k.kind == kind {
			c := *it
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].KBID < out[j].KBID })
	return out, nil
}

func (r HASync) Save(_ context.Context, it *domain.HASyncItem) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := *it
	if c.State == "" {
		c.State = domain.HASyncSynced
	}
	r.haSync[haSyncKey{it.Kind, it.KBID}] = &c
	return nil
}

func (r HASync) Delete(_ context.Context, kind, kbID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.haSync, haSyncKey{kind, kbID})
	return nil
}

type haSyncKey struct{ kind, id string }

type haUnlinkedKey struct{ kind, entity, uid string }

func (r HASync) ListUnlinked(_ context.Context, kind string) ([]*domain.HASyncUnlinked, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []*domain.HASyncUnlinked
	for k, u := range r.haUnlinked {
		if k.kind == kind {
			c := *u
			out = append(out, &c)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].HAEntity != out[j].HAEntity {
			return out[i].HAEntity < out[j].HAEntity
		}
		return out[i].HAUID < out[j].HAUID
	})
	return out, nil
}

func (r HASync) SaveUnlinked(_ context.Context, u *domain.HASyncUnlinked) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := *u
	r.haUnlinked[haUnlinkedKey{u.Kind, u.HAEntity, u.HAUID}] = &c
	return nil
}

func (r HASync) DeleteUnlinked(_ context.Context, kind, entity, uid string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.haUnlinked, haUnlinkedKey{kind, entity, uid})
	return nil
}
