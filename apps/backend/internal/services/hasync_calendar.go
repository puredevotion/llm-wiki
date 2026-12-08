package services

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

// pushedHAHash is the hash of an event as Home Assistant reports it back after kbase wrote it:
// an all-day span becomes dates read at midnight in loc (see homeassistant.AllDayDates). Storing
// it as the snapshot keeps that normalisation from looking like an edit in Home Assistant.
func pushedHAHash(e *domain.Event, loc *time.Location) string {
	n := newCalendarEvent(e)
	start, end := n.Start, n.End
	if n.AllDay {
		sd, ed := homeassistant.AllDayDates(start, end, loc)
		start, _ = time.ParseInLocation(time.DateOnly, sd, loc)
		end, _ = time.ParseInLocation(time.DateOnly, ed, loc)
	}
	return calendarHash(n.Summary, n.Description, n.Location, start, end, n.AllDay)
}

func newCalendarEvent(e *domain.Event) homeassistant.NewCalendarEvent {
	start, end, _ := eventSpan(e)
	return homeassistant.NewCalendarEvent{Summary: e.Title, Description: e.Body, Location: metaString(e, "location"),
		Start: start, End: end, AllDay: metaBool(e, "all_day")}
}

const haEventIDPrefix = "evt_ha_"

// haEventID is the kbase id of an event imported from Home Assistant: stable per calendar and uid.
func haEventID(entity, uid string) string {
	sum := sha256.Sum256([]byte(entity + "\x00" + uid))
	return haEventIDPrefix + hex.EncodeToString(sum[:])[:16]
}

func (s *HASyncService) syncCalendar(ctx context.Context, c HAClient, rep *HASyncReport) {
	now := s.now().UTC()
	winStart, winEnd := now.Add(-calendarPast), now.Add(calendarFuture)
	snaps, err := s.repo.List(ctx, domain.HASyncEvent)
	if err != nil {
		rep.fail("list event mappings: %v", err)
		return
	}
	unlinked, err := s.repo.ListUnlinked(ctx, domain.HASyncEvent)
	if err != nil {
		rep.fail("list unlinked events: %v", err)
		return
	}
	all, err := s.events.FetchTimeline(ctx, nil, nil, calendarFetchLimit)
	if err != nil {
		rep.fail("list events: %v", err)
		return
	}
	eventByID := make(map[string]*domain.Event, len(all))
	// Only configured calendars are ever written: a flag naming any other entity is ignored.
	entities := s.allowedEntities(s.calendars)
	for _, e := range all {
		eventByID[e.ID] = e
		if f := eventFlag(e); f != "" && !entities[f] {
			s.warnUnconfigured(ctx, f)
		}
	}
	failed := map[string]bool{}
	for _, sn := range snaps {
		if _, ok := eventByID[sn.KBID]; !ok {
			// An old mapped event can fall out of the newest-N fetch; look it up by id.
			e, err := s.events.GetEvent(ctx, sn.KBID)
			if err != nil {
				// One unreadable row must not stop every calendar: this item is skipped below.
				rep.fail("event %s: load: %v", sn.KBID, err)
				failed[sn.KBID] = true
				continue
			}
			if e != nil {
				eventByID[e.ID] = e
			}
		}
	}
	// Unflagged or moved events stop syncing first, so a moved event is created in its new calendar
	// in the same run. Nothing is changed in Home Assistant.
	live := snaps[:0:0]
	for _, sn := range snaps {
		if e := eventByID[sn.KBID]; e != nil && eventFlag(e) != sn.HAEntity {
			if u := s.unlink(ctx, rep, domain.HASyncEvent, sn, now); u != nil {
				unlinked = append(unlinked, u)
				continue
			}
		}
		live = append(live, sn)
	}
	snaps = live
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
		s.syncCalendarEntity(ctx, c, entity, events, snaps, unlinked, failed, winStart, winEnd, rep, now)
	}
}

func (s *HASyncService) syncCalendarEntity(ctx context.Context, c HAClient, entity string, events []*domain.Event, snaps []*domain.HASyncItem, unlinked []*domain.HASyncUnlinked, failed map[string]bool, winStart, winEnd time.Time, rep *HASyncReport, now time.Time) {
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

	// 0. unlinked events are never imported again (events outside the listed window cannot be
	// told apart from deleted ones, so they are kept); they are linked back when their event is
	// flagged for this calendar again.
	relink := map[string]string{} // kbase id -> uid
	for _, u := range unlinked {
		if u.HAEntity == entity {
			usedUID[u.HAUID] = true
			relink[u.KBID] = u.HAUID
		}
	}

	// 1. events that were synced before.
	for _, sn := range snaps {
		if sn.HAEntity != entity {
			continue
		}
		usedUID[sn.HAUID] = true
		if recurring[sn.HAUID] || failed[sn.KBID] {
			continue // part of a series, or unreadable this run: leave both sides alone
		}
		e := eventByID[sn.KBID]
		if e != nil && eventFlag(e) != entity {
			continue // unflagged or moved, but the unlink could not be stored: wait for a later run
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
		uid, relinked := relink[e.ID]
		if relinked {
			ev, haOK = haByUID[uid]
			// Only a relink that really uses the old event may forget its unlink row: one outside
			// the window (or now recurring) must stay marked, or it is imported later.
			relinked = haOK
		}
		if !haOK {
			allDay := metaBool(e, "all_day")
			for _, cand := range sortedEvents(haByUID) {
				cs, _, err := cand.Times(loc)
				if err == nil && !usedUID[cand.UID] && sameStart(start, cs, allDay, cand.AllDay(), loc) && strings.EqualFold(strings.TrimSpace(cand.Summary), strings.TrimSpace(e.Title)) {
					ev, haOK = cand, true
					usedUID[cand.UID] = true
					break
				}
			}
		}
		sn := &domain.HASyncItem{Kind: domain.HASyncEvent, KBID: e.ID, HAEntity: entity, HAUID: ev.UID}
		if s.doEvent(ctx, c, entity, loc, e, ev, haOK, sn, false, rep, now) && relinked {
			if err := s.repo.DeleteUnlinked(ctx, domain.HASyncEvent, entity, uid); err != nil {
				rep.fail("event %s: relink: %v", e.ID, err)
			}
		}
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

// sameStart reports whether a kbase event and a Home Assistant event start together: all-day
// events on the same date in Home Assistant's time zone (a kbase all-day event may be stored at
// any instant of its day), timed events at the same instant.
func sameStart(kb, ha time.Time, kbAllDay, haAllDay bool, loc *time.Location) bool {
	if kbAllDay && haAllDay {
		return kb.In(loc).Format(time.DateOnly) == ha.In(loc).Format(time.DateOnly)
	}
	return kbAllDay == haAllDay && kb.Equal(ha)
}

// sortedEvents returns the events in uid order, so adoption is deterministic.
func sortedEvents(m map[string]homeassistant.CalendarEvent) []homeassistant.CalendarEvent {
	out := make([]homeassistant.CalendarEvent, 0, len(m))
	for _, ev := range m {
		out = append(out, ev)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })
	return out
}

func eventSide(e *domain.Event) SyncSide {
	if e == nil {
		return SyncSide{}
	}
	return SyncSide{Present: true, Hash: eventHash(e)}
}

func calendarSide(ev homeassistant.CalendarEvent, ok bool, loc *time.Location) (SyncSide, time.Time, time.Time) {
	if !ok {
		return SyncSide{}, time.Time{}, time.Time{}
	}
	start, end, err := ev.Times(loc)
	if err != nil {
		return SyncSide{}, time.Time{}, time.Time{}
	}
	return SyncSide{Present: true, Hash: calendarEventHash(ev, start, end)}, start, end
}

// doEvent reconciles one event and reports whether the mapping was saved. known says the
// snapshot is real; otherwise the item was never synced (Reconcile gets nil).
func (s *HASyncService) doEvent(ctx context.Context, c HAClient, entity string, loc *time.Location, e *domain.Event, ev homeassistant.CalendarEvent, haOK bool, sn *domain.HASyncItem, known bool, rep *HASyncReport, now time.Time) bool {
	haSide, haStart, haEnd := calendarSide(ev, haOK, loc)
	var snap *domain.HASyncItem
	if known {
		snap = sn
	}
	if e != nil {
		if _, _, ok := eventSpan(e); !ok {
			return false
		}
	}
	note := ""
	if isConflict(eventSide(e), haSide, snap) {
		if haChangedOnlyTime(e, ev, haStart, haEnd, snap) {
			// Moved in Home Assistant while kbase changed the text: keep both.
			upd := *e
			st, en := haStart, haEnd
			upd.StartsAt, upd.EndsAt = &st, &en
			if err := s.events.RecordEvent(ctx, &upd); err != nil {
				rep.fail("event %s: merge time: %v", sn.KBID, err)
				return false
			}
			e = &upd
			note = mergeNote(now, "time")
			s.logger.InfoContext(ctx, "home assistant sync: conflict merged per field", "kind", domain.HASyncEvent, "kb_id", sn.KBID)
		} else {
			note = conflictNote(now, calendarVersion(ev, haStart, haEnd))
			s.logger.WarnContext(ctx, "home assistant sync: conflict, kbase kept", "kind", domain.HASyncEvent, "kb_id", sn.KBID)
		}
	}
	act := Reconcile(eventSide(e), haSide, snap)
	saved := false
	fail := func(what string, err error) { rep.fail("event %s: %s: %v", sn.KBID, what, err) }
	save := func(kbHash, haHash string) {
		sn.KBHash, sn.HAHash, sn.KBUpdatedAt, sn.HAObservedAt, sn.LastSyncedAt = kbHash, haHash, now, now, now
		sn.State, sn.Note = domain.HASyncSynced, note
		if err := s.repo.Save(ctx, sn); err != nil {
			fail("save mapping", err)
			return
		}
		saved = true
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
	case ActAdopt:
		// Fill empty kbase fields from Home Assistant, then make Home Assistant match kbase; a
		// field set on both sides keeps the kbase value.
		upd := *e
		upd.Metadata = cloneMeta(e.Metadata)
		changed := false
		if strings.TrimSpace(upd.Body) == "" && strings.TrimSpace(ev.Description) != "" {
			upd.Body, changed = ev.Description, true
		}
		if strings.TrimSpace(metaString(e, "location")) == "" && strings.TrimSpace(ev.Location) != "" {
			upd.Metadata["location"], changed = ev.Location, true
		}
		if changed {
			if err := s.events.RecordEvent(ctx, &upd); err != nil {
				fail("adopt into kbase", err)
				return false
			}
		}
		pushed := pushedHAHash(&upd, loc)
		if calendarEventHash(ev, haStart, haEnd) != pushed {
			if err := c.UpdateCalendarEvent(ctx, entity, ev.UID, newCalendarEvent(&upd)); err != nil {
				fail("adopt in Home Assistant", err)
				return false
			}
		}
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = ev.UID
		save(eventHash(&upd), pushed)
	case ActCreateInHA:
		uid, err := c.CreateCalendarEvent(ctx, entity, newCalendarEvent(e))
		if err != nil {
			fail("create in Home Assistant", err)
			return false
		}
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = uid
		save(eventHash(e), pushedHAHash(e, loc))
	case ActPushToHA:
		if err := c.UpdateCalendarEvent(ctx, entity, ev.UID, newCalendarEvent(e)); err != nil {
			fail("push to Home Assistant", err)
			return false
		}
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = ev.UID
		save(eventHash(e), pushedHAHash(e, loc))
	case ActPullToKB:
		upd := *e
		if title := strings.TrimSpace(ev.Summary); title != "" {
			upd.Title = title
		}
		upd.Body = ev.Description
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
			return false
		}
		rep.inc(domain.HASyncEvent, act)
		sn.HAUID = ev.UID
		save(eventHash(&upd), calendarEventHash(ev, haStart, haEnd))
	}
	return saved
}

// haChangedOnlyTime reports whether, in a conflict, Home Assistant moved a timed event and changed
// nothing else while kbase kept its time: the Home Assistant text with the kbase times matches the
// snapshot. All-day events are left to the plain conflict rule (their dates are normalised).
func haChangedOnlyTime(e *domain.Event, ev homeassistant.CalendarEvent, haStart, haEnd time.Time, snap *domain.HASyncItem) bool {
	if ev.AllDay() || metaBool(e, "all_day") {
		return false
	}
	start, end, ok := eventSpan(e)
	if !ok || (start.Equal(haStart) && end.Equal(haEnd)) {
		return false
	}
	return calendarHash(ev.Summary, ev.Description, ev.Location, start, end, false) == snap.HAHash
}

// calendarVersion describes a calendar event for a conflict note.
func calendarVersion(ev homeassistant.CalendarEvent, start, end time.Time) string {
	return fmt.Sprintf("%q / %q at %q, %s to %s", ev.Summary, ev.Description, ev.Location,
		start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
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
	// Never overwrite an existing kbase event: one with this id that is not synced was unlinked
	// earlier (or re-recorded without the flag). Remember the item as unlinked instead.
	existing, err := s.events.GetEvent(ctx, e.ID)
	if err != nil {
		rep.fail("calendar %s/%s: check existing: %v", entity, ev.UID, err)
		return
	}
	if existing != nil {
		if err := s.repo.SaveUnlinked(ctx, &domain.HASyncUnlinked{Kind: domain.HASyncEvent, HAEntity: entity, HAUID: ev.UID, KBID: e.ID, UnlinkedAt: now}); err != nil {
			rep.fail("calendar %s/%s: unlink: %v", entity, ev.UID, err)
		}
		return
	}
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

// SyncsWithHA reports whether an event is part of the Home Assistant calendar sync: flagged with
// metadata.ha_calendar, or imported from Home Assistant (id prefix evt_ha_).
func SyncsWithHA(e *domain.Event) bool {
	return e != nil && (eventFlag(e) != "" || strings.HasPrefix(e.ID, haEventIDPrefix))
}

// CheckEventWritable refuses an agent write to event id when that event syncs with Home Assistant
// (existing is the stored event, nil when there is none): the next sync run would change or move
// the item in the household calendar without the owner, an approve-tier action (ADR 0004). Ids
// with the evt_ha_ prefix are reserved for imports. Every agent-facing event writer shares it.
func CheckEventWritable(id string, existing *domain.Event) error {
	if strings.HasPrefix(id, haEventIDPrefix) {
		return fmt.Errorf("event ids starting with %s are reserved for events imported from Home Assistant", haEventIDPrefix)
	}
	if SyncsWithHA(existing) {
		return fmt.Errorf("event %s syncs with Home Assistant and cannot be changed this way; ask the owner to change it", id)
	}
	return nil
}
