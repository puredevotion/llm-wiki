package services

import (
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

func TestReconcile(t *testing.T) {
	synced := func() *domain.HASyncItem {
		return &domain.HASyncItem{State: domain.HASyncSynced, KBHash: "A", HAHash: "A"}
	}
	withState := func(s string) *domain.HASyncItem { it := synced(); it.State = s; return it }
	present := func(h string) SyncSide { return SyncSide{Present: true, Hash: h} }
	absent := SyncSide{}

	cases := []struct {
		name   string
		kb, ha SyncSide
		snap   *domain.HASyncItem
		want   SyncAction
	}{
		{"nothing anywhere", absent, absent, nil, ActNone},
		{"new in kbase", present("A"), absent, nil, ActCreateInHA},
		{"new in HA", absent, present("A"), nil, ActCreateInKB},
		{"adopt identical", present("A"), present("A"), nil, ActRebaseline},
		{"adopt different merges without overwriting", present("A"), present("B"), nil, ActAdopt},
		{"unchanged", present("A"), present("A"), synced(), ActNone},
		{"kbase changed", present("B"), present("A"), synced(), ActPushToHA},
		{"HA changed", present("A"), present("B"), synced(), ActPullToKB},
		{"both changed same content", present("B"), present("B"), synced(), ActRebaseline},
		{"both changed: kbase wins", present("B"), present("C"), synced(), ActPushToHA},
		{"deleted in kbase is marked, not propagated", absent, present("A"), synced(), ActMarkKBDeleted},
		{"deleted in HA is marked, not propagated", present("A"), absent, synced(), ActMarkHADeleted},
		{"both gone drops mapping", absent, absent, synced(), ActDropMapping},
		{"marked kb_deleted stays", absent, present("A"), withState(domain.HASyncKBDeleted), ActNone},
		{"marked kb_deleted, HA also gone", absent, absent, withState(domain.HASyncKBDeleted), ActDropMapping},
		{"marked ha_deleted stays even if kbase edits", present("Z"), absent, withState(domain.HASyncHADeleted), ActNone},
		{"marked ha_deleted, kbase also gone", absent, absent, withState(domain.HASyncHADeleted), ActDropMapping},
		{"marked ha_deleted but HA item is back", present("A"), present("A"), withState(domain.HASyncHADeleted), ActNone},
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
	for a := ActNone; a <= ActAdopt; a++ {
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
	a := taskHash(&domain.Task{Title: " Bins ", Notes: "x ", Status: domain.TaskNext}, true)
	b := taskHash(&domain.Task{Title: "Bins", Notes: "x", Status: domain.TaskInbox}, true)
	if a != b {
		t.Error("whitespace and non-done statuses must not change the hash")
	}
	if a == taskHash(&domain.Task{Title: "Bins", Notes: "x", Status: domain.TaskDone}, true) {
		t.Error("done must change the hash")
	}
	if a == taskHash(&domain.Task{Title: "Bins", Notes: "y"}, true) {
		t.Error("notes must change the hash")
	}
	if taskHash(&domain.Task{Title: "Bins", Notes: "y"}, false) != taskHash(&domain.Task{Title: "Bins", Notes: "z"}, false) {
		t.Error("notes must not count for a list without descriptions")
	}
}
