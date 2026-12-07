package services

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

// After kbase writes an all-day event to Home Assistant, the snapshot holds what Home Assistant
// reports back (dates at its local midnight), so the next run sees no change and pulls nothing.
func TestAllDayEventCreatedInHAIsStableOnNextRun(t *testing.T) {
	e := newSyncEnv(t)
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC) // 01:00 in Amsterdam
	e.event(t, "evtA", "Holiday", day, map[string]any{"ha_calendar": cal, "all_day": true})
	assertCounts(t, e.run(t), map[string]int{"event.create_in_ha": 1})
	assertCounts(t, e.run(t), map[string]int{})
	if got := e.getEvent(t, "evtA").StartsAt; !got.Equal(day) {
		t.Fatalf("kbase start rewritten: %v", got)
	}
}

// An owner edit between runs is pushed, not reported as a conflict.
func TestAllDayEventOwnerEditAfterCreateIsNoConflict(t *testing.T) {
	e := newSyncEnv(t)
	day := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	e.event(t, "evtA", "Holiday", day, map[string]any{"ha_calendar": cal, "all_day": true})
	e.run(t)
	ev := e.getEvent(t, "evtA")
	ev.Body = "pack the car"
	if err := e.st.Timeline().Save(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	assertCounts(t, e.run(t), map[string]int{"event.push_to_ha": 1})
	if sn := e.snap(t, domain.HASyncEvent, "evtA"); sn == nil || sn.Note != "" {
		t.Fatalf("no conflict expected: %+v", sn)
	}
	assertCounts(t, e.run(t), map[string]int{})
	if got := e.getEvent(t, "evtA"); !got.StartsAt.Equal(day) || got.Body != "pack the car" {
		t.Fatalf("kbase changed: %+v", got)
	}
}
