package services

import (
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

func TestReconcile(t *testing.T) {
	t0 := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	later, earlier := t0.Add(time.Minute), t0.Add(-time.Minute)
	synced := func() *domain.HASyncItem {
		return &domain.HASyncItem{State: domain.HASyncSynced, KBHash: "A", HAHash: "A"}
	}
	withState := func(s string) *domain.HASyncItem { it := synced(); it.State = s; return it }
	present := func(h string, at time.Time) SyncSide { return SyncSide{Present: true, Hash: h, At: at} }
	absent := SyncSide{}

	cases := []struct {
		name   string
		kb, ha SyncSide
		snap   *domain.HASyncItem
		want   SyncAction
	}{
		{"nothing anywhere", absent, absent, nil, ActNone},
		{"new in kbase", present("A", t0), absent, nil, ActCreateInHA},
		{"new in HA", absent, present("A", t0), nil, ActCreateInKB},
		{"adopt identical", present("A", t0), present("A", t0), nil, ActRebaseline},
		{"adopt different, HA observed later wins", present("A", earlier), present("B", t0), nil, ActPullToKB},
		{"adopt different, kbase later wins", present("A", later), present("B", t0), nil, ActPushToHA},
		{"unchanged", present("A", t0), present("A", t0), synced(), ActNone},
		{"kbase changed", present("B", t0), present("A", t0), synced(), ActPushToHA},
		{"HA changed", present("A", t0), present("B", t0), synced(), ActPullToKB},
		{"both changed same content", present("B", t0), present("B", t0), synced(), ActRebaseline},
		{"both changed, HA later", present("B", earlier), present("C", t0), synced(), ActPullToKB},
		{"both changed, kbase later", present("B", later), present("C", t0), synced(), ActPushToHA},
		{"both changed, tie goes to kbase", present("B", t0), present("C", t0), synced(), ActPushToHA},
		{"deleted in kbase is marked, not propagated", absent, present("A", t0), synced(), ActMarkKBDeleted},
		{"deleted in HA is marked, not propagated", present("A", t0), absent, synced(), ActMarkHADeleted},
		{"both gone drops mapping", absent, absent, synced(), ActDropMapping},
		{"marked kb_deleted stays", absent, present("A", t0), withState(domain.HASyncKBDeleted), ActNone},
		{"marked kb_deleted, HA also gone", absent, absent, withState(domain.HASyncKBDeleted), ActDropMapping},
		{"marked ha_deleted stays even if kbase edits", present("Z", t0), absent, withState(domain.HASyncHADeleted), ActNone},
		{"marked ha_deleted, kbase also gone", absent, absent, withState(domain.HASyncHADeleted), ActDropMapping},
		{"marked ha_deleted but HA item is back", present("A", t0), present("A", t0), withState(domain.HASyncHADeleted), ActNone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Reconcile(tc.kb, tc.ha, tc.snap); got != tc.want {
				t.Errorf("got %v want %v", got, tc.want)
			}
		})
	}
}

func TestSyncActionString(t *testing.T) {
	seen := map[string]bool{}
	for a := ActNone; a <= ActDropMapping; a++ {
		s := a.String()
		if s == "" || s == "unknown" || seen[s] {
			t.Errorf("action %d has bad name %q", a, s)
		}
		seen[s] = true
	}
	if SyncAction(99).String() != "unknown" {
		t.Error("out of range must be unknown")
	}
}

func TestTaskHashIgnoresWhitespaceAndStatusDetail(t *testing.T) {
	a := taskHash(&domain.Task{Title: " Bins ", Notes: "x ", Status: domain.TaskNext})
	b := taskHash(&domain.Task{Title: "Bins", Notes: "x", Status: domain.TaskInbox})
	if a != b {
		t.Error("whitespace and non-done statuses must not change the hash")
	}
	if a == taskHash(&domain.Task{Title: "Bins", Notes: "x", Status: domain.TaskDone}) {
		t.Error("done must change the hash")
	}
	if a == taskHash(&domain.Task{Title: "Bins", Notes: "y"}) {
		t.Error("notes must change the hash")
	}
}
