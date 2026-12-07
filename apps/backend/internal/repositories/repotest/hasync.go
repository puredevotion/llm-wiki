package repotest

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

// HASyncContract checks the mapping/snapshot store.
func HASyncContract(t *testing.T, repo repositories.HASyncRepository) {
	ctx := context.Background()
	if got, err := repo.List(ctx, domain.HASyncTask); err != nil || len(got) != 0 {
		t.Fatalf("empty list: %v %v", got, err)
	}
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	it := &domain.HASyncItem{Kind: domain.HASyncTask, KBID: "t2", HAEntity: "todo.house_tasks", HAUID: "u2",
		KBHash: "k", HAHash: "h", KBUpdatedAt: at, HAObservedAt: at.Add(time.Minute), LastSyncedAt: at.Add(2 * time.Minute)}
	if err := repo.Save(ctx, it); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, &domain.HASyncItem{Kind: domain.HASyncTask, KBID: "t1", HAEntity: "todo.house_tasks", HAUID: "u1"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.Save(ctx, &domain.HASyncItem{Kind: domain.HASyncEvent, KBID: "e1", HAEntity: "calendar.house_duties", HAUID: "c1"}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.List(ctx, domain.HASyncTask)
	if err != nil || len(got) != 2 || got[0].KBID != "t1" || got[1].KBID != "t2" {
		t.Fatalf("list: %+v %v", got, err)
	}
	if got[0].State != domain.HASyncSynced || !got[0].KBUpdatedAt.IsZero() {
		t.Errorf("defaults: %+v", got[0])
	}
	g := got[1]
	if g.HAUID != "u2" || g.KBHash != "k" || g.HAHash != "h" || !g.KBUpdatedAt.Equal(at) || !g.HAObservedAt.Equal(at.Add(time.Minute)) || !g.LastSyncedAt.Equal(at.Add(2*time.Minute)) {
		t.Errorf("round trip: %+v", g)
	}
	// Upsert replaces.
	it.State, it.Note, it.KBHash = domain.HASyncHADeleted, "gone in HA", "k2"
	if err := repo.Save(ctx, it); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.List(ctx, domain.HASyncTask)
	if len(got) != 2 || got[1].State != domain.HASyncHADeleted || got[1].Note != "gone in HA" || got[1].KBHash != "k2" {
		t.Errorf("upsert: %+v", got[1])
	}
	if err := repo.Delete(ctx, domain.HASyncTask, "t2"); err != nil {
		t.Fatal(err)
	}
	if err := repo.Delete(ctx, domain.HASyncTask, "nope"); err != nil {
		t.Errorf("deleting a missing row must not fail: %v", err)
	}
	got, _ = repo.List(ctx, domain.HASyncTask)
	if len(got) != 1 || got[0].KBID != "t1" {
		t.Errorf("after delete: %+v", got)
	}
	if ev, _ := repo.List(ctx, domain.HASyncEvent); len(ev) != 1 {
		t.Errorf("kinds must be separate: %+v", ev)
	}

	// Unlinked items.
	if got, err := repo.ListUnlinked(ctx, domain.HASyncTask); err != nil || len(got) != 0 {
		t.Fatalf("empty unlinked: %v %v", got, err)
	}
	for _, u := range []*domain.HASyncUnlinked{
		{Kind: domain.HASyncTask, HAEntity: "todo.b", HAUID: "u1", KBID: "t1", UnlinkedAt: at},
		{Kind: domain.HASyncTask, HAEntity: "todo.a", HAUID: "u2", KBID: "t2"},
		{Kind: domain.HASyncEvent, HAEntity: "calendar.a", HAUID: "c1", KBID: "e1"},
	} {
		if err := repo.SaveUnlinked(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	// Upsert replaces the kbase id.
	if err := repo.SaveUnlinked(ctx, &domain.HASyncUnlinked{Kind: domain.HASyncTask, HAEntity: "todo.b", HAUID: "u1", KBID: "t9", UnlinkedAt: at}); err != nil {
		t.Fatal(err)
	}
	un, err := repo.ListUnlinked(ctx, domain.HASyncTask)
	if err != nil || len(un) != 2 || un[0].HAEntity != "todo.a" || un[1].KBID != "t9" || !un[1].UnlinkedAt.Equal(at) || !un[0].UnlinkedAt.IsZero() {
		t.Fatalf("unlinked: %+v %v", un, err)
	}
	if err := repo.DeleteUnlinked(ctx, domain.HASyncTask, "todo.b", "u1"); err != nil {
		t.Fatal(err)
	}
	if err := repo.DeleteUnlinked(ctx, domain.HASyncTask, "todo.b", "nope"); err != nil {
		t.Errorf("deleting a missing unlinked row must not fail: %v", err)
	}
	if un, _ = repo.ListUnlinked(ctx, domain.HASyncTask); len(un) != 1 || un[0].HAUID != "u2" {
		t.Errorf("after delete: %+v", un)
	}
	if ev, _ := repo.ListUnlinked(ctx, domain.HASyncEvent); len(ev) != 1 {
		t.Errorf("unlinked kinds must be separate: %+v", ev)
	}
}
