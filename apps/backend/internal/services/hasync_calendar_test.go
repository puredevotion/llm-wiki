package services

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
)

func (e *syncEnv) event(t *testing.T, id, title string, start time.Time, meta map[string]any) *domain.Event {
	t.Helper()
	end := start.Add(time.Hour)
	ev := &domain.Event{ID: id, Kind: domain.EventMeeting, Title: title, StartsAt: &start, EndsAt: &end, RecordedAt: syncT0, Metadata: meta}
	if err := e.st.Timeline().Save(context.Background(), ev); err != nil {
		t.Fatal(err)
	}
	return ev
}

func (e *syncEnv) getEvent(t *testing.T, id string) *domain.Event {
	t.Helper()
	ev, err := e.st.Timeline().FindByID(context.Background(), id)
	if err != nil || ev == nil {
		t.Fatalf("event %s: %v %v", id, ev, err)
	}
	return ev
}

func flagged() map[string]any { return map[string]any{"ha_calendar": cal} }

func TestFlaggedEventGoesToHACalendar(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	e.event(t, "evt1", "Bins", start, map[string]any{"ha_calendar": cal, "location": "street"})
	e.event(t, "evt2", "Unflagged", start, nil)
	assertCounts(t, e.run(t), map[string]int{"event.create_in_ha": 1})
	got := e.ha.cal[cal]
	if len(got) != 1 || got[0].Summary != "Bins" || got[0].Location != "street" {
		t.Fatalf("HA: %+v", got)
	}
	if sn := e.snap(t, domain.HASyncEvent, "evt1"); sn == nil || sn.HAUID != "c1" {
		t.Errorf("snapshot: %+v", sn)
	}
	assertCounts(t, e.run(t), map[string]int{})
}

func TestHACalendarEventComesToTimeline(t *testing.T) {
	e := newSyncEnv(t)
	loc := e.ha.loc
	e.ha.cal[cal] = []homeassistant.CalendarEvent{
		{UID: "a", Summary: "Plumber", Description: "kitchen", Location: "home",
			Start: homeassistant.CalendarTime{DateTime: syncT0.Add(24 * time.Hour).In(loc).Format(time.RFC3339)},
			End:   homeassistant.CalendarTime{DateTime: syncT0.Add(25 * time.Hour).In(loc).Format(time.RFC3339)}},
		{UID: "b", Summary: "Holiday", Start: homeassistant.CalendarTime{Date: "2026-12-20"}, End: homeassistant.CalendarTime{Date: "2026-12-21"}},
		{UID: "r", Summary: "Weekly bins", RRule: "FREQ=WEEKLY", Start: homeassistant.CalendarTime{DateTime: syncT0.Add(24 * time.Hour).In(loc).Format(time.RFC3339)}, End: homeassistant.CalendarTime{DateTime: syncT0.Add(25 * time.Hour).In(loc).Format(time.RFC3339)}},
		{UID: "i", Summary: "Weekly bins", RecurrenceID: "x", Start: homeassistant.CalendarTime{DateTime: syncT0.Add(24 * time.Hour).In(loc).Format(time.RFC3339)}, End: homeassistant.CalendarTime{DateTime: syncT0.Add(25 * time.Hour).In(loc).Format(time.RFC3339)}},
		{UID: "n", Summary: "  ", Start: homeassistant.CalendarTime{Date: "2026-12-22"}, End: homeassistant.CalendarTime{Date: "2026-12-23"}},
		{UID: "bad", Summary: "Bad", Start: homeassistant.CalendarTime{DateTime: "garbage"}, End: homeassistant.CalendarTime{DateTime: "garbage"}},
	}
	assertCounts(t, e.run(t), map[string]int{"event.create_in_kb": 2})
	all, _ := e.st.Timeline().Fetch(context.Background(), nil, nil, 100)
	if len(all) != 2 {
		t.Fatalf("events: %+v", all)
	}
	for _, ev := range all {
		if eventFlag(ev) != cal || ev.Kind != domain.EventMeeting || metaString(ev, "ha_uid") == "" {
			t.Errorf("imported event: %+v", ev)
		}
		if ev.Title == "Holiday" && !metaBool(ev, "all_day") {
			t.Error("all-day flag missing")
		}
		if ev.Title == "Plumber" && (ev.Body != "kitchen" || metaString(ev, "location") != "home") {
			t.Errorf("plumber: %+v", ev)
		}
	}
	assertCounts(t, e.run(t), map[string]int{}) // recurring events stay out, nothing duplicates
	if e.ha.callsMatching("cal.") != 0 {
		t.Errorf("HA must not be written: %v", e.ha.calls)
	}
}

func TestEventEditsPropagate(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	e.event(t, "evt1", "Bins", start, flagged())
	e.run(t)

	// kbase edit -> HA (update over websocket in the real client)
	ev := e.getEvent(t, "evt1")
	ev.Title = "Bins out"
	_ = e.st.Timeline().Save(context.Background(), ev)
	assertCounts(t, e.run(t), map[string]int{"event.push_to_ha": 1})
	if got := e.ha.cal[cal][0]; got.Summary != "Bins out" {
		t.Errorf("HA: %+v", got)
	}

	// HA edit -> kbase
	e.ha.cal[cal][0].Summary = "Bins away"
	e.ha.cal[cal][0].Description = "d"
	assertCounts(t, e.run(t), map[string]int{"event.pull_to_kb": 1})
	if got := e.getEvent(t, "evt1"); got.Title != "Bins away" || got.Body != "d" {
		t.Errorf("kbase: %+v", got)
	}

	// time change in HA -> kbase
	newStart := start.Add(2 * time.Hour)
	e.ha.cal[cal][0].Start = homeassistant.CalendarTime{DateTime: newStart.In(e.ha.loc).Format(time.RFC3339)}
	e.ha.cal[cal][0].End = homeassistant.CalendarTime{DateTime: newStart.Add(time.Hour).In(e.ha.loc).Format(time.RFC3339)}
	e.ha.cal[cal][0].Location = "yard"
	e.run(t)
	got := e.getEvent(t, "evt1")
	if !got.StartsAt.Equal(newStart) || metaString(got, "location") != "yard" || eventFlag(got) != cal {
		t.Errorf("kbase after time change: %+v", got)
	}
	// clearing the HA location clears it in kbase; an all-day HA event sets the flag
	e.ha.cal[cal][0].Location = ""
	e.ha.cal[cal][0].Start = homeassistant.CalendarTime{Date: "2026-12-10"}
	e.ha.cal[cal][0].End = homeassistant.CalendarTime{Date: "2026-12-11"}
	e.run(t)
	got = e.getEvent(t, "evt1")
	if _, has := got.Metadata["location"]; has || !metaBool(got, "all_day") {
		t.Errorf("kbase after all-day: %+v", got.Metadata)
	}
	// and back to a timed event drops the flag
	e.ha.cal[cal][0].Start = homeassistant.CalendarTime{DateTime: newStart.In(e.ha.loc).Format(time.RFC3339)}
	e.ha.cal[cal][0].End = homeassistant.CalendarTime{DateTime: newStart.Add(time.Hour).In(e.ha.loc).Format(time.RFC3339)}
	e.run(t)
	if metaBool(e.getEvent(t, "evt1"), "all_day") {
		t.Error("all_day must be cleared")
	}
}

func TestAllDayEventPushedToHA(t *testing.T) {
	e := newSyncEnv(t)
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, e.ha.loc)
	e.event(t, "evt1", "Holiday", day, map[string]any{"ha_calendar": cal, "all_day": true})
	ev := e.getEvent(t, "evt1")
	ev.EndsAt = nil // an all-day event without an end lasts a day
	_ = e.st.Timeline().Save(context.Background(), ev)
	e.run(t)
	if got := e.ha.cal[cal]; len(got) != 1 || got[0].Start.Date != "2026-12-20" || got[0].End.Date != "2026-12-21" {
		t.Errorf("HA: %+v", got)
	}
}

func TestEventDeletionsAreMarked(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	e.event(t, "evt1", "Bins", start, flagged())
	e.run(t)
	e.ha.cal[cal] = nil
	assertCounts(t, e.run(t), map[string]int{"event.mark_ha_deleted": 1})
	if e.getEvent(t, "evt1").Title != "Bins" {
		t.Error("kbase event must survive")
	}
	assertCounts(t, e.run(t), map[string]int{})
	if e.ha.callsMatching("cal.create") != 1 {
		t.Error("must not recreate")
	}

	e = newSyncEnv(t)
	e.event(t, "evt1", "Bins", start, flagged())
	e.run(t)
	e.timeline.hidden["evt1"] = true
	assertCounts(t, e.run(t), map[string]int{"event.mark_kb_deleted": 1})
	if len(e.ha.cal[cal]) != 1 {
		t.Error("HA event must survive")
	}
	marked, _ := e.svc.Marked(context.Background())
	if len(marked) != 1 || marked[0].Kind != domain.HASyncEvent || marked[0].State != domain.HASyncKBDeleted {
		t.Errorf("marked: %+v", marked)
	}
	e.ha.cal[cal] = nil
	assertCounts(t, e.run(t), map[string]int{"event.drop_mapping": 1})
}

func TestEventOutsideWindowIsNeverMarked(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	e.event(t, "evt1", "Far", start, flagged())
	e.run(t)
	// The event is later moved far into the future, outside what is listed: missing from HA's
	// answer must not be read as a deletion.
	far := syncT0.Add(calendarFuture + 24*time.Hour)
	ev := e.getEvent(t, "evt1")
	ev.StartsAt = &far
	_ = e.st.Timeline().Save(context.Background(), ev)
	e.ha.cal[cal] = nil
	assertCounts(t, e.run(t), map[string]int{})
	// Flagged events outside the window are not created either.
	e.event(t, "evt2", "Ancient", syncT0.Add(-calendarPast-48*time.Hour), flagged())
	assertCounts(t, e.run(t), map[string]int{})
	// Events without a time are ignored.
	noTime := &domain.Event{ID: "evt3", Kind: domain.EventLog, Title: "No time", RecordedAt: syncT0, Metadata: flagged()}
	_ = e.st.Timeline().Save(context.Background(), noTime)
	assertCounts(t, e.run(t), map[string]int{})
}

func TestAdoptIdenticalEventInsteadOfDuplicating(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	e.event(t, "evt1", "Bins", start, flagged())
	e.ha.cal[cal] = []homeassistant.CalendarEvent{{UID: "x", Summary: "bins",
		Start: homeassistant.CalendarTime{DateTime: start.In(e.ha.loc).Format(time.RFC3339)},
		End:   homeassistant.CalendarTime{DateTime: start.Add(time.Hour).In(e.ha.loc).Format(time.RFC3339)}}}
	e.run(t)
	if e.ha.callsMatching("cal.create") != 0 || len(e.ha.cal[cal]) != 1 {
		t.Fatalf("must adopt: %v", e.ha.calls)
	}
	if sn := e.snap(t, domain.HASyncEvent, "evt1"); sn == nil || sn.HAUID != "x" {
		t.Errorf("snapshot: %+v", sn)
	}
	assertCounts(t, e.run(t), map[string]int{})
}

func TestUnflaggedEventAndSeriesBecomingRecurring(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	e.event(t, "evt1", "Bins", start, flagged())
	e.run(t)
	// The HA item turns into a series: both sides are left alone.
	e.ha.cal[cal][0].RRule = "FREQ=DAILY"
	assertCounts(t, e.run(t), map[string]int{})
	e.ha.cal[cal][0].RRule = ""
	// Unflagging drops the mapping and leaves HA alone.
	ev := e.getEvent(t, "evt1")
	ev.Metadata = map[string]any{}
	_ = e.st.Timeline().Save(context.Background(), ev)
	assertCounts(t, e.run(t), map[string]int{"event.drop_mapping": 1})
	if len(e.ha.cal[cal]) != 1 {
		t.Error("HA event must stay")
	}
}

func TestCalendarFailures(t *testing.T) {
	start := syncT0.Add(48 * time.Hour)
	// calendar list fails: nothing is marked
	e := newSyncEnv(t)
	e.event(t, "evt1", "Bins", start, flagged())
	e.run(t)
	e.ha.failList[cal] = true
	rep, _ := e.svc.RunOnce(context.Background())
	if len(rep.Errors) != 1 || e.snap(t, domain.HASyncEvent, "evt1").State != domain.HASyncSynced {
		t.Fatalf("%+v", rep)
	}
	// time zone unavailable
	e.ha.failList[cal] = false
	e.ha.failOp = "location"
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("%+v", rep)
	}
	// create fails
	e = newSyncEnv(t)
	e.event(t, "evt1", "Bins", start, flagged())
	e.ha.failOp = "create_event"
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) != 1 || e.snap(t, domain.HASyncEvent, "evt1") != nil {
		t.Fatalf("%+v", rep)
	}
	// update fails and is retried
	e.ha.failOp = ""
	e.run(t)
	ev := e.getEvent(t, "evt1")
	ev.Title = "Bins2"
	_ = e.st.Timeline().Save(context.Background(), ev)
	e.ha.failOp = "update_event"
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("%+v", rep)
	}
	e.ha.failOp = ""
	assertCounts(t, e.run(t), map[string]int{"event.push_to_ha": 1})
	// kbase write fails on pull and on import
	e.ha.cal[cal][0].Summary = "HA title"
	e.timeline.failOn = "record"
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("pull: %+v", rep)
	}
	e.ha.cal[cal] = append(e.ha.cal[cal], homeassistant.CalendarEvent{UID: "n", Summary: "New", Start: homeassistant.CalendarTime{Date: "2026-12-12"}, End: homeassistant.CalendarTime{Date: "2026-12-13"}})
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) != 2 {
		t.Fatalf("import: %+v", rep)
	}
	// timeline read errors
	e.timeline.failOn = "fetch"
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) != 1 {
		t.Fatalf("fetch: %+v", rep)
	}
	e.timeline.failOn = "get"
	e.timeline.hidden["evt1"] = false
	// "get" is only used for mapped events that fell out of the fetch; force that with a mapping
	// whose event is not in the newest-N list.
	_ = e.st.HASync().Save(context.Background(), &domain.HASyncItem{Kind: domain.HASyncEvent, KBID: "ghost", HAEntity: cal, HAUID: "zz"})
	// One unreadable mapped event is reported and the rest of the calendar still syncs.
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 || rep.Errors[0] != "event ghost: load: get failed" || len(rep.Counts) == 0 {
		t.Fatalf("get: %+v", rep)
	}
	// store failure
	e.svc.repo = failingSyncRepo{}
	if rep, _ = e.svc.RunOnce(context.Background()); len(rep.Errors) == 0 {
		t.Fatalf("repo: %+v", rep)
	}
}

func TestOldMappedEventIsLookedUpByID(t *testing.T) {
	e := newSyncEnv(t)
	start := syncT0.Add(48 * time.Hour)
	e.event(t, "evt1", "Bins", start, flagged())
	e.run(t)
	// Simulate the event dropping out of the fetched page but still existing.
	fetchHides := &hidingFetch{timelineAdapter: e.timeline, hide: "evt1"}
	e.svc.events = fetchHides
	assertCounts(t, e.run(t), map[string]int{})
	if fetchHides.gets == 0 {
		t.Error("expected a lookup by id")
	}
}

type hidingFetch struct {
	*timelineAdapter
	hide string
	gets int
}

func (h *hidingFetch) FetchTimeline(ctx context.Context, s, e *time.Time, limit int) ([]*domain.Event, error) {
	all, err := h.timelineAdapter.FetchTimeline(ctx, s, e, limit)
	var out []*domain.Event
	for _, ev := range all {
		if ev.ID != h.hide {
			out = append(out, ev)
		}
	}
	return out, err
}

func (h *hidingFetch) GetEvent(ctx context.Context, id string) (*domain.Event, error) {
	h.gets++
	return h.timelineAdapter.GetEvent(ctx, id)
}

func TestHAEventIDIsStable(t *testing.T) {
	if haEventID("calendar.a", "u1") != haEventID("calendar.a", "u1") || haEventID("calendar.a", "u1") == haEventID("calendar.b", "u1") {
		t.Error("ids must be stable and per calendar")
	}
}

func TestEventSpanDefaults(t *testing.T) {
	start := syncT0
	if _, end, ok := eventSpan(&domain.Event{StartsAt: &start}); !ok || end.Sub(start) != time.Hour {
		t.Error("default length is one hour")
	}
	if s, _, ok := eventSpan(&domain.Event{OccurredAt: &start}); !ok || !s.Equal(start) {
		t.Error("occurred_at is the fallback start")
	}
	back := start.Add(-time.Hour)
	if _, end, _ := eventSpan(&domain.Event{StartsAt: &start, EndsAt: &back}); end.Sub(start) != time.Hour {
		t.Error("an end before the start is ignored")
	}
}

func TestCalendarSkippedWithoutEventStore(t *testing.T) {
	e := newSyncEnv(t)
	e.svc.events = nil
	e.ha.cal[cal] = []homeassistant.CalendarEvent{{UID: "a", Summary: "X", Start: homeassistant.CalendarTime{Date: "2026-12-20"}, End: homeassistant.CalendarTime{Date: "2026-12-21"}}}
	assertCounts(t, e.run(t), map[string]int{})
}

// An all-day kbase event is stored at some instant of its day, not necessarily HA's local
// midnight. It still adopts the identical Home Assistant all-day event (same date and title)
// instead of creating a duplicate.
func TestAllDayEventAdoptsSameDateInHA(t *testing.T) {
	e := newSyncEnv(t)
	e.ha.cal[cal] = []homeassistant.CalendarEvent{{UID: "h1", Summary: "Holiday",
		Start: homeassistant.CalendarTime{Date: "2026-12-20"}, End: homeassistant.CalendarTime{Date: "2026-12-21"}}}
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC) // 01:00 in Amsterdam
	e.event(t, "evt1", "Holiday", day, map[string]any{"ha_calendar": cal, "all_day": true})
	rep := e.run(t)
	if rep.Counts["event.create_in_ha"] != 0 || rep.Counts["event.create_in_kb"] != 0 {
		t.Fatalf("duplicated: %v", rep.Counts)
	}
	if sn := e.snap(t, domain.HASyncEvent, "evt1"); sn == nil || sn.HAUID != "h1" {
		t.Fatalf("not linked: %+v", sn)
	}
	if len(e.ha.cal[cal]) != 1 {
		t.Fatalf("HA: %+v", e.ha.cal[cal])
	}
	// A timed event is still matched on its exact start only.
	e2 := newSyncEnv(t)
	at := syncT0.Add(48 * time.Hour)
	e2.ha.cal[cal] = []homeassistant.CalendarEvent{{UID: "h1", Summary: "Bins",
		Start: homeassistant.CalendarTime{DateTime: at.Add(time.Hour).In(e2.ha.loc).Format(time.RFC3339)},
		End:   homeassistant.CalendarTime{DateTime: at.Add(2 * time.Hour).In(e2.ha.loc).Format(time.RFC3339)}}}
	e2.event(t, "evt1", "Bins", at, flagged())
	if rep := e2.run(t); rep.Counts["event.create_in_ha"] != 1 {
		t.Fatalf("timed: %v", rep.Counts)
	}
}
