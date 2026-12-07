package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strconv"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/clients/homeassistant"
	"llm-wiki/apps/backend/internal/domain"
)

// Calendar half of the Home Assistant sync: timeline events with metadata.ha_calendar <-> events of
// that calendar entity. Home Assistant events have no modified time either, so the same snapshot
// approach applies; recurring series and their instances are skipped in both directions (kbase has
// no recurrence, and writing one side of a series would break it).

const (
	calendarPast       = 30 * 24 * time.Hour  // how far back events sync
	calendarFuture     = 365 * 24 * time.Hour // and forward
	calendarFetchLimit = 5000
	defaultEventLength = time.Hour
)

// eventFlag returns the calendar entity an event is flagged for, or "".
func eventFlag(e *domain.Event) string {
	v, _ := e.Metadata["ha_calendar"].(string)
	return strings.TrimSpace(v)
}

func metaString(e *domain.Event, key string) string {
	v, _ := e.Metadata[key].(string)
	return v
}

func metaBool(e *domain.Event, key string) bool {
	v, _ := e.Metadata[key].(bool)
	return v
}

// eventSpan returns the start and end of an event; ok is false when it has no time.
func eventSpan(e *domain.Event) (start, end time.Time, ok bool) {
	switch {
	case e.StartsAt != nil:
		start = *e.StartsAt
	case e.OccurredAt != nil:
		start = *e.OccurredAt
	default:
		return start, end, false
	}
	switch {
	case e.EndsAt != nil && e.EndsAt.After(start):
		end = *e.EndsAt
	case metaBool(e, "all_day"):
		end = start.Add(24 * time.Hour)
	default:
		end = start.Add(defaultEventLength)
	}
	return start, end, true
}

func calendarHash(title, body, location string, start, end time.Time, allDay bool) string {
	return contentHash(strings.TrimSpace(title), strings.TrimSpace(body), strings.TrimSpace(location),
		strconv.FormatInt(start.Unix(), 10), strconv.FormatInt(end.Unix(), 10), strconv.FormatBool(allDay))
}

func eventHash(e *domain.Event) string {
	start, end, _ := eventSpan(e)
	return calendarHash(e.Title, e.Body, metaString(e, "location"), start, end, metaBool(e, "all_day"))
}

func calendarEventHash(ev homeassistant.CalendarEvent, start, end time.Time) string {
	return calendarHash(ev.Summary, ev.Description, ev.Location, start, end, ev.AllDay())
}

func newCalendarEvent(e *domain.Event) homeassistant.NewCalendarEvent {
	start, end, _ := eventSpan(e)
	return homeassistant.NewCalendarEvent{Summary: e.Title, Description: e.Body, Location: metaString(e, "location"),
		Start: start, End: end, AllDay: metaBool(e, "all_day")}
}

// haEventID is the kbase id of an event imported from Home Assistant: stable per calendar and uid.
func haEventID(entity, uid string) string {
	sum := sha256.Sum256([]byte(entity + "\x00" + uid))
	return "evt_ha_" + hex.EncodeToString(sum[:])[:16]
}

func (s *HASyncService) syncCalendar(ctx context.Context, c HAClient, rep *HASyncReport) {
	now := s.now().UTC()
	winStart, winEnd := now.Add(-calendarPast), now.Add(calendarFuture)
	snaps, err := s.repo.List(ctx, domain.HASyncEvent)
	if err != nil {
		rep.fail("list event mappings: %v", err)
		return
	}
	all, err := s.events.FetchTimeline(ctx, nil, nil, calendarFetchLimit)
	if err != nil {
		rep.fail("list events: %v", err)
		return
	}
	eventByID := make(map[string]*domain.Event, len(all))
	entities := map[string]bool{}
	for _, e := range s.calendars {
		entities[e] = true
	}
	for _, e := range all {
		eventByID[e.ID] = e
		if f := eventFlag(e); f != "" {
			entities[f] = true
		}
	}
	for _, sn := range snaps {
		entities[sn.HAEntity] = true
		if _, ok := eventByID[sn.KBID]; !ok {
			// An old mapped event can fall out of the newest-N fetch; look it up by id.
			e, err := s.events.GetEvent(ctx, sn.KBID)
			if err != nil {
				rep.fail("event %s: load: %v", sn.KBID, err)
				return
			}
			if e != nil {
				eventByID[e.ID] = e
			}
		}
	}
	names := make([]string, 0, len(entities))
	for e := range entities {
		names = append(names, e)
	}
	sort.Strings(names)
	var events []*domain.Event
	for _, e := range eventByID {
		events = append(events, e)
	}
	sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })
	for _, entity := range names {
		s.syncCalendarEntity(ctx, c, entity, events, snaps, winStart, winEnd, rep, now)
	}
}

func (s *HASyncService) syncCalendarEntity(ctx context.Context, c HAClient, entity string, events []*domain.Event, snaps []*domain.HASyncItem, winStart, winEnd time.Time, rep *HASyncReport, now time.Time) {
	loc, err := c.HALocation(ctx)
	if err != nil {
		rep.fail("calendar %s: time zone: %v", entity, err)
		return
	}
	haEvents, err := c.CalendarEvents(ctx, entity, winStart, winEnd)
	if err != nil {
		// Without the list nothing can be said about deletions, so nothing is changed.
		rep.fail("calendar %s: %v", entity, err)
		return
	}
	haByUID := make(map[string]homeassistant.CalendarEvent, len(haEvents))
	recurring := map[string]bool{}
	for _, ev := range haEvents {
		if ev.UID == "" {
			continue
		}
		if ev.Recurring() {
			recurring[ev.UID] = true
			continue
		}
		haByUID[ev.UID] = ev
	}
	eventByID := make(map[string]*domain.Event, len(events))
	for _, e := range events {
		eventByID[e.ID] = e
	}
	mapped := make(map[string]bool, len(snaps))
	for _, sn := range snaps {
		mapped[sn.KBID] = true
	}
	usedUID := map[string]bool{}
	inWindow := func(t time.Time) bool { return !t.Before(winStart) && t.Before(winEnd) }

	// 1. events that were synced before.
	for _, sn := range snaps {
		if sn.HAEntity != entity {
			continue
		}
		usedUID[sn.HAUID] = true
		if recurring[sn.HAUID] {
			continue // the item became part of a series: leave both sides alone
		}
		e := eventByID[sn.KBID]
		if e != nil && eventFlag(e) != entity {
			rep.inc(domain.HASyncEvent, ActDropMapping)
			if err := s.repo.Delete(ctx, domain.HASyncEvent, sn.KBID); err != nil {
				rep.fail("event %s: unlink: %v", sn.KBID, err)
			}
			continue
		}
		ev, haOK := haByUID[sn.HAUID]
		if e != nil && !haOK {
			// Missing from Home Assistant only counts when the event lies inside the window listed.
			if start, _, ok := eventSpan(e); !ok || !inWindow(start) {
				continue
			}
		}
		s.doEvent(ctx, c, entity, loc, e, ev, haOK, sn, true, rep, now)
	}
	// 2. flagged events without a mapping: link to an identical event or create it.
	for _, e := range events {
		if eventFlag(e) != entity || mapped[e.ID] {
			continue
		}
		start, _, ok := eventSpan(e)
		if !ok || !inWindow(start) {
			continue
		}
		var ev homeassistant.CalendarEvent
		haOK := false
		for _, cand := range haByUID {
			cs, _, err := cand.Times(loc)
			if err == nil && !usedUID[cand.UID] && cs.Equal(start) && strings.EqualFold(strings.TrimSpace(cand.Summary), strings.TrimSpace(e.Title)) {
				ev, haOK = cand, true
				usedUID[cand.UID] = true
				break
			}
		}
		sn := &domain.HASyncItem{Kind: domain.HASyncEvent, KBID: e.ID, HAEntity: entity, HAUID: ev.UID}
		s.doEvent(ctx, c, entity, loc, e, ev, haOK, sn, false, rep, now)
	}
	// 3. Home Assistant events kbase does not know yet.
	uids := make([]string, 0, len(haByUID))
	for uid := range haByUID {
		uids = append(uids, uid)
	}
	sort.Strings(uids)
	for _, uid := range uids {
		if usedUID[uid] {
			continue
		}
		s.createEventFromHA(ctx, entity, loc, haByUID[uid], rep, now)
	}
}

func eventSide(e *domain.Event, now time.Time) SyncSide {
	if e == nil {
		return SyncSide{}
	}
	return SyncSide{Present: true, Hash: eventHash(e), At: now}
}

func calendarSide(ev homeassistant.CalendarEvent, ok bool, loc *time.Location, now time.Time) (SyncSide, time.Time, time.Time) {
	if !ok {
		return SyncSide{}, time.Time{}, time.Time{}
	}
	start, end, err := ev.Times(loc)
	if err != nil {
		return SyncSide{}, time.Time{}, time.Time{}
	}
	return SyncSide{Present: true, Hash: calendarEventHash(ev, start, end), At: now}, start, end
}

// doEvent reconciles one event. known says the snapshot is real; otherwise the item was never
// synced (Reconcile gets nil).
func (s *HASyncService) doEvent(ctx context.Context, c HAClient, entity string, loc *time.Location, e *domain.Event, ev homeassistant.CalendarEvent, haOK bool, sn *domain.HASyncItem, known bool, rep *HASyncReport, now time.Time) {
	haSide, haStart, haEnd := calendarSide(ev, haOK, loc, now)
	var snap *domain.HASyncItem
	if known {
		snap = sn
	}
	if e != nil {
		if _, _, ok := eventSpan(e); !ok {
			return
		}
	}
	act := Reconcile(eventSide(e, now), haSide, snap)
	fail := func(what string, err error) { rep.fail("event %s: %s: %v", sn.KBID, what, err) }
	save := func(kbHash, haHash string) {
		sn.KBHash, sn.HAHash, sn.KBUpdatedAt, sn.HAObservedAt, sn.LastSyncedAt = kbHash, haHash, now, now, now
		sn.State, sn.Note = domain.HASyncSynced, ""
		if err := s.repo.Save(ctx, sn); err != nil {
			fail("save mapping", err)
		}
	}
	switch act {
	case ActNone:
	case ActDropMapping:
		s.drop(ctx, rep, domain.HASyncEvent, sn)
	case ActMarkKBDeleted, ActMarkHADeleted:
		s.mark(ctx, rep, domain.HASyncEvent, sn, act)
	case ActRebaseline:
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = ev.UID
		save(eventHash(e), calendarEventHash(ev, haStart, haEnd))
	case ActCreateInHA:
		uid, err := c.CreateCalendarEvent(ctx, entity, newCalendarEvent(e))
		if err != nil {
			fail("create in Home Assistant", err)
			return
		}
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = uid
		h := eventHash(e)
		save(h, h)
	case ActPushToHA:
		if err := c.UpdateCalendarEvent(ctx, entity, ev.UID, newCalendarEvent(e)); err != nil {
			fail("push to Home Assistant", err)
			return
		}
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = ev.UID
		h := eventHash(e)
		save(h, h)
	case ActPullToKB:
		upd := *e
		upd.Title, upd.Body = strings.TrimSpace(ev.Summary), ev.Description
		st, en := haStart, haEnd
		upd.StartsAt, upd.EndsAt = &st, &en
		upd.Metadata = cloneMeta(e.Metadata)
		setMeta(upd.Metadata, "location", ev.Location)
		if ev.AllDay() {
			upd.Metadata["all_day"] = true
		} else {
			delete(upd.Metadata, "all_day")
		}
		if err := s.events.RecordEvent(ctx, &upd); err != nil {
			fail("pull into kbase", err)
			return
		}
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = ev.UID
		save(eventHash(&upd), calendarEventHash(ev, haStart, haEnd))
	}
}

func cloneMeta(m map[string]any) map[string]any {
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

func setMeta(m map[string]any, key, v string) {
	if v == "" {
		delete(m, key)
		return
	}
	m[key] = v
}

func (s *HASyncService) createEventFromHA(ctx context.Context, entity string, loc *time.Location, ev homeassistant.CalendarEvent, rep *HASyncReport, now time.Time) {
	start, end, err := ev.Times(loc)
	title := strings.TrimSpace(ev.Summary)
	if err != nil || title == "" {
		return
	}
	meta := map[string]any{"ha_calendar": entity, "ha_uid": ev.UID}
	setMeta(meta, "location", ev.Location)
	if ev.AllDay() {
		meta["all_day"] = true
	}
	e := &domain.Event{ID: haEventID(entity, ev.UID), Kind: domain.EventMeeting, Title: title, Body: ev.Description,
		StartsAt: &start, EndsAt: &end, RecordedAt: now, Metadata: meta}
	if err := s.events.RecordEvent(ctx, e); err != nil {
		rep.fail("calendar %s/%s: create in kbase: %v", entity, ev.UID, err)
		return
	}
	rep.inc(domain.HASyncEvent, ActCreateInKB)
	sn := &domain.HASyncItem{Kind: domain.HASyncEvent, KBID: e.ID, HAEntity: entity, HAUID: ev.UID,
		KBHash: eventHash(e), HAHash: calendarEventHash(ev, start, end), KBUpdatedAt: now, HAObservedAt: now, LastSyncedAt: now, State: domain.HASyncSynced}
	if err := s.repo.Save(ctx, sn); err != nil {
		rep.fail("event %s: save mapping: %v", e.ID, err)
	}
}
