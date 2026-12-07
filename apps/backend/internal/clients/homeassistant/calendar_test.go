package homeassistant

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCal struct {
	mu      sync.Mutex
	events  []CalendarEvent
	created []map[string]any
	seq     int
	failGet bool
}

func (f *fakeCal) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.URL.Path == "/api/config":
		_, _ = w.Write([]byte(`{"time_zone":"Europe/Amsterdam"}`))
	case strings.HasPrefix(r.URL.Path, "/api/calendars/"):
		if f.failGet {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if r.URL.Query().Get("start") == "" || r.URL.Query().Get("end") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(f.events)
	case r.URL.Path == "/api/services/calendar/create_event":
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.created = append(f.created, body)
		f.seq++
		ev := CalendarEvent{UID: "e" + string(rune('0'+f.seq)), Summary: body["summary"].(string)}
		if s, ok := body["start_date_time"].(string); ok {
			ev.Start = CalendarTime{DateTime: strings.Replace(s, " ", "T", 1) + "+01:00"}
			ev.End = CalendarTime{DateTime: strings.Replace(body["end_date_time"].(string), " ", "T", 1) + "+01:00"}
		} else {
			ev.Start = CalendarTime{Date: body["start_date"].(string)}
			ev.End = CalendarTime{Date: body["end_date"].(string)}
		}
		f.events = append(f.events, ev)
		_, _ = w.Write([]byte("[]"))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func calClient(t *testing.T, f *fakeCal) *Client {
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	c, _ := New(srv.URL, "s3cr3t")
	return c
}

func TestCalendarEventsDecode(t *testing.T) {
	f := &fakeCal{events: []CalendarEvent{
		{UID: "a", Summary: "Bins", Start: CalendarTime{DateTime: "2026-12-08T10:00:00+01:00"}, End: CalendarTime{DateTime: "2026-12-08T11:00:00+01:00"}},
		{UID: "b", Summary: "Holiday", Start: CalendarTime{Date: "2026-12-20"}, End: CalendarTime{Date: "2026-12-21"}},
		{UID: "c", Summary: "Weekly", RRule: "FREQ=WEEKLY", Start: CalendarTime{DateTime: "2026-12-08T10:00:00+01:00"}, End: CalendarTime{DateTime: "2026-12-08T11:00:00+01:00"}},
		{UID: "c", RecurrenceID: "20261215T100000", Summary: "Weekly", Start: CalendarTime{DateTime: "2026-12-15T10:00:00+01:00"}, End: CalendarTime{DateTime: "2026-12-15T11:00:00+01:00"}},
	}}
	c := calClient(t, f)
	got, err := c.CalendarEvents(context.Background(), "calendar.house_duties", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(got) != 4 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].Recurring() || got[1].Recurring() || !got[2].Recurring() || !got[3].Recurring() {
		t.Error("Recurring misclassified")
	}
	if got[0].AllDay() || !got[1].AllDay() {
		t.Error("AllDay misclassified")
	}
	s, e, err := got[0].Times(time.UTC)
	if err != nil || !s.Equal(time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)) || e.Sub(s) != time.Hour {
		t.Errorf("times: %v %v %v", s, e, err)
	}
	s, e, err = got[1].Times(time.UTC)
	if err != nil || !s.Equal(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)) || e.Sub(s) != 24*time.Hour {
		t.Errorf("all-day times: %v %v %v", s, e, err)
	}
	if _, _, err := (CalendarEvent{}).Times(time.UTC); err == nil {
		t.Error("event without times must error")
	}
	if _, _, err := (CalendarEvent{Start: CalendarTime{DateTime: "x"}, End: CalendarTime{DateTime: "y"}}).Times(time.UTC); err == nil {
		t.Error("garbage times must error")
	}
}

func TestCalendarValidationAndFailure(t *testing.T) {
	f := &fakeCal{}
	c := calClient(t, f)
	ctx := context.Background()
	now := time.Now()
	if _, err := c.CalendarEvents(ctx, "todo.x", now, now); err == nil {
		t.Error("non-calendar entity must be rejected")
	}
	if _, err := c.CreateCalendarEvent(ctx, "calendar.x", NewCalendarEvent{Summary: " ", Start: now, End: now.Add(time.Hour)}); err == nil {
		t.Error("empty summary must be rejected")
	}
	if _, err := c.CreateCalendarEvent(ctx, "calendar.x", NewCalendarEvent{Summary: "x", Start: now, End: now.Add(-time.Hour)}); err == nil {
		t.Error("end before start must be rejected")
	}
	if err := c.DeleteCalendarEvent(ctx, "calendar.x", ""); err == nil {
		t.Error("empty uid must be rejected")
	}
	if err := c.UpdateCalendarEvent(ctx, "light.x", "u", NewCalendarEvent{Summary: "x", Start: now, End: now.Add(time.Hour)}); err == nil {
		t.Error("non-calendar entity must be rejected")
	}
	if err := c.UpdateCalendarEvent(ctx, "calendar.x", "", NewCalendarEvent{Summary: "x", Start: now, End: now.Add(time.Hour)}); err == nil {
		t.Error("empty uid must be rejected")
	}
	if err := c.UpdateCalendarEvent(ctx, "calendar.x", "u", NewCalendarEvent{Start: now, End: now.Add(time.Hour)}); err == nil {
		t.Error("empty summary must be rejected")
	}
	f.failGet = true
	if _, err := c.CalendarEvents(ctx, "calendar.x", now, now.Add(time.Hour)); err == nil {
		t.Error("list failure must surface")
	}
	if _, err := c.CreateCalendarEvent(ctx, "calendar.x", NewCalendarEvent{Summary: "x", Start: now, End: now.Add(time.Hour)}); err == nil {
		t.Error("create must surface a failing pre-read")
	}
}

func TestCreateCalendarEventTimedAndAllDay(t *testing.T) {
	f := &fakeCal{}
	c := calClient(t, f)
	ctx := context.Background()
	start := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC) // 10:00 in Amsterdam
	uid, err := c.CreateCalendarEvent(ctx, "calendar.house_duties", NewCalendarEvent{Summary: "Bins", Description: "d", Location: "street", Start: start, End: start.Add(time.Hour)})
	if err != nil || uid != "e1" {
		t.Fatalf("%q %v", uid, err)
	}
	got := f.created[0]
	if got["start_date_time"] != "2026-12-08 10:00:00" || got["end_date_time"] != "2026-12-08 11:00:00" || got["description"] != "d" || got["location"] != "street" || got["entity_id"] != "calendar.house_duties" {
		t.Errorf("payload: %+v", got)
	}
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	uid, err = c.CreateCalendarEvent(ctx, "calendar.house_duties", NewCalendarEvent{Summary: "Holiday", AllDay: true, Start: day, End: day.Add(24 * time.Hour)})
	if err != nil || uid != "e2" {
		t.Fatalf("%q %v", uid, err)
	}
	if f.created[1]["start_date"] != "2026-12-20" || f.created[1]["end_date"] != "2026-12-21" {
		t.Errorf("all-day payload: %+v", f.created[1])
	}
}

func TestCreateCalendarEventNotFoundAfterwards(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/config":
			_, _ = w.Write([]byte(`{"time_zone":"UTC"}`))
		case strings.HasPrefix(r.URL.Path, "/api/calendars/"):
			_, _ = w.Write([]byte("[]"))
		default:
			_, _ = w.Write([]byte("[]"))
		}
	}))
	defer srv.Close()
	c, _ := New(srv.URL, "s3cr3t")
	now := time.Now()
	if _, err := c.CreateCalendarEvent(context.Background(), "calendar.x", NewCalendarEvent{Summary: "x", Start: now, End: now.Add(time.Hour)}); err == nil {
		t.Error("expected not-found-afterwards error")
	}
}

func TestUpdateAndDeleteCalendarEventOverWebsocket(t *testing.T) {
	ws := &fakeWS{token: "s3cr3t"}
	c2 := wsClient(t, ws)
	start := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	err := c2.UpdateCalendarEvent(context.Background(), "calendar.house_duties", "e1", NewCalendarEvent{Summary: "Bins", Description: "x", Start: start, End: start.Add(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	cmds := ws.Commands()
	ev, _ := cmds[0]["event"].(map[string]any)
	if cmds[0]["type"] != "calendar/event/update" || cmds[0]["uid"] != "e1" || ev["summary"] != "Bins" || ev["dtstart"] != "2026-12-08T10:00:00" || ev["dtend"] != "2026-12-08T11:00:00" {
		t.Errorf("update command: %+v", cmds[0])
	}
	ws2 := &fakeWS{token: "s3cr3t"}
	c3 := wsClient(t, ws2)
	if err := c3.DeleteCalendarEvent(context.Background(), "calendar.house_duties", "e1"); err != nil {
		t.Fatal(err)
	}
	if got := ws2.Commands(); got[0]["type"] != "calendar/event/delete" || got[0]["uid"] != "e1" || got[0]["entity_id"] != "calendar.house_duties" {
		t.Errorf("delete command: %+v", got[0])
	}
	// All-day update uses dates.
	ws3 := &fakeWS{token: "s3cr3t"}
	c4 := wsClient(t, ws3)
	day := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	_ = c4.UpdateCalendarEvent(context.Background(), "calendar.x", "e1", NewCalendarEvent{Summary: "H", AllDay: true, Start: day, End: day.Add(24 * time.Hour)})
	if cmds := ws3.Commands(); len(cmds) == 1 {
		ev := cmds[0]["event"].(map[string]any)
		if ev["dtstart"] != "2026-12-20" || ev["dtend"] != "2026-12-21" {
			t.Errorf("all-day update: %+v", ev)
		}
	} else {
		t.Error("no command seen")
	}
}

// An all-day event that spans 24 hours across the DST fall-back day ends on the same local date;
// Home Assistant rejects a zero-length all-day event, so the end date is the day after the start.
func TestAllDayEventOnDSTFallBackDayEndsNextDay(t *testing.T) {
	loc, _ := time.LoadLocation("Europe/Amsterdam")
	start := time.Date(2026, 10, 25, 0, 0, 0, 0, loc)
	end := start.Add(24 * time.Hour) // 2026-10-25 23:00 local
	f := &fakeCal{}
	c := calClient(t, f)
	if _, err := c.CreateCalendarEvent(context.Background(), "calendar.house_duties", NewCalendarEvent{Summary: "Clocks", AllDay: true, Start: start, End: end}); err != nil {
		t.Fatal(err)
	}
	if f.created[0]["start_date"] != "2026-10-25" || f.created[0]["end_date"] != "2026-10-26" {
		t.Errorf("create: %+v", f.created[0])
	}
	ws := &fakeWS{token: "s3cr3t"}
	if err := wsClient(t, ws).UpdateCalendarEvent(context.Background(), "calendar.house_duties", "e1", NewCalendarEvent{Summary: "Clocks", AllDay: true, Start: start, End: end}); err != nil {
		t.Fatal(err)
	}
	if ev, _ := ws.Commands()[0]["event"].(map[string]any); ev["dtstart"] != "2026-10-25" || ev["dtend"] != "2026-10-26" {
		t.Errorf("update: %+v", ev)
	}
}
