package homeassistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

var calendarEntityRe = regexp.MustCompile(`^calendar\.[a-z0-9_]+$`)

// CalendarTime is a start or end as Home Assistant returns it: a date for all-day events, else a
// date-time with an offset.
type CalendarTime struct {
	DateTime string `json:"dateTime,omitempty"`
	Date     string `json:"date,omitempty"`
}

// CalendarEvent is one event of a calendar entity. RRule is set on a recurring series and
// RecurrenceID on one instance of a series.
type CalendarEvent struct {
	UID          string       `json:"uid,omitempty"`
	RecurrenceID string       `json:"recurrence_id,omitempty"`
	RRule        string       `json:"rrule,omitempty"`
	Summary      string       `json:"summary"`
	Description  string       `json:"description,omitempty"`
	Location     string       `json:"location,omitempty"`
	Start        CalendarTime `json:"start"`
	End          CalendarTime `json:"end"`
}

// Recurring reports whether the event is a series master or an instance of a series.
func (e CalendarEvent) Recurring() bool { return e.RRule != "" || e.RecurrenceID != "" }

// AllDay reports whether the event spans whole days.
func (e CalendarEvent) AllDay() bool { return e.Start.Date != "" }

// Times returns the start and end; all-day dates are read at midnight in loc.
func (e CalendarEvent) Times(loc *time.Location) (start, end time.Time, err error) {
	if start, err = e.Start.parse(loc); err != nil {
		return start, end, err
	}
	end, err = e.End.parse(loc)
	return start, end, err
}

func (t CalendarTime) parse(loc *time.Location) (time.Time, error) {
	switch {
	case t.DateTime != "":
		ts, err := time.Parse(time.RFC3339, t.DateTime)
		if err != nil {
			// Home Assistant may omit the offset for calendars that use its own time zone.
			if ts, err = time.ParseInLocation("2006-01-02T15:04:05", t.DateTime, loc); err != nil {
				return time.Time{}, fmt.Errorf("home assistant: bad calendar time %q", t.DateTime)
			}
		}
		return ts, nil
	case t.Date != "":
		ts, err := time.ParseInLocation("2006-01-02", t.Date, loc)
		if err != nil {
			return time.Time{}, fmt.Errorf("home assistant: bad calendar date %q", t.Date)
		}
		return ts, nil
	}
	return time.Time{}, errors.New("home assistant: calendar event has no time")
}

// NewCalendarEvent describes an event to create or to write over an existing one. For AllDay the
// dates of Start (inclusive) and End (exclusive) are used.
type NewCalendarEvent struct {
	Summary     string
	Description string
	Location    string
	Start, End  time.Time
	AllDay      bool
}

func (n NewCalendarEvent) validate() error {
	if strings.TrimSpace(n.Summary) == "" {
		return errors.New("home assistant: calendar summary is required")
	}
	if !n.End.After(n.Start) {
		return errors.New("home assistant: calendar end must be after start")
	}
	return nil
}

// AllDayDates returns the start and (exclusive) end date of an all-day event in loc. The end is
// at least the day after the start: a 24-hour span across the DST fall-back day would otherwise
// end on the start date, and Home Assistant rejects a zero-length all-day event.
func AllDayDates(start, end time.Time, loc *time.Location) (string, string) {
	s, e := start.In(loc), end.In(loc)
	sd := time.Date(s.Year(), s.Month(), s.Day(), 0, 0, 0, 0, loc)
	ed := time.Date(e.Year(), e.Month(), e.Day(), 0, 0, 0, 0, loc)
	if !ed.After(sd) {
		ed = sd.AddDate(0, 0, 1)
	}
	return sd.Format("2006-01-02"), ed.Format("2006-01-02")
}

func checkCalendarEntity(entity string) error {
	if !calendarEntityRe.MatchString(entity) {
		return fmt.Errorf("home assistant: invalid calendar entity %q", entity)
	}
	return nil
}

// location returns Home Assistant's own time zone, in which it reads zone-less times.
func (c *Client) location(ctx context.Context) (*time.Location, error) {
	cfg, err := c.Config(ctx)
	if err != nil {
		return nil, err
	}
	loc, err := time.LoadLocation(cfg.TimeZone)
	if err != nil {
		return nil, fmt.Errorf("home assistant: unknown time zone %q", cfg.TimeZone)
	}
	return loc, nil
}

// HALocation returns the time zone of the Home Assistant instance.
func (c *Client) HALocation(ctx context.Context) (*time.Location, error) { return c.location(ctx) }

// CalendarEvents lists the events of a calendar entity that overlap [start, end).
func (c *Client) CalendarEvents(ctx context.Context, entity string, start, end time.Time) ([]CalendarEvent, error) {
	if err := checkCalendarEntity(entity); err != nil {
		return nil, err
	}
	q := url.Values{}
	q.Set("start", start.UTC().Format(time.RFC3339))
	q.Set("end", end.UTC().Format(time.RFC3339))
	var out []CalendarEvent
	if err := c.do(ctx, http.MethodGet, "/api/calendars/"+entity+"?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreateCalendarEvent creates an event and returns its uid. Home Assistant does not return the uid
// of a new event, so the uid is the one that was not in the list before.
func (c *Client) CreateCalendarEvent(ctx context.Context, entity string, ev NewCalendarEvent) (string, error) {
	if err := checkCalendarEntity(entity); err != nil {
		return "", err
	}
	if err := ev.validate(); err != nil {
		return "", err
	}
	loc, err := c.location(ctx)
	if err != nil {
		return "", err
	}
	from, to := ev.Start.Add(-24*time.Hour), ev.End.Add(24*time.Hour)
	before, err := c.CalendarEvents(ctx, entity, from, to)
	if err != nil {
		return "", err
	}
	known := make(map[string]bool, len(before))
	for _, e := range before {
		known[e.UID] = true
	}
	data := map[string]any{"entity_id": entity, "summary": strings.TrimSpace(ev.Summary)}
	if ev.AllDay {
		data["start_date"], data["end_date"] = AllDayDates(ev.Start, ev.End, loc)
	} else {
		data["start_date_time"] = ev.Start.In(loc).Format("2006-01-02 15:04:05")
		data["end_date_time"] = ev.End.In(loc).Format("2006-01-02 15:04:05")
	}
	if ev.Description != "" {
		data["description"] = ev.Description
	}
	if ev.Location != "" {
		data["location"] = ev.Location
	}
	body, _ := json.Marshal(data)
	if err := c.do(ctx, http.MethodPost, "/api/services/calendar/create_event", body, nil); err != nil {
		return "", err
	}
	after, err := c.CalendarEvents(ctx, entity, from, to)
	if err != nil {
		return "", err
	}
	for _, e := range after {
		if !known[e.UID] && e.Summary == strings.TrimSpace(ev.Summary) {
			return e.UID, nil
		}
	}
	return "", errors.New("home assistant: the created calendar event was not found afterwards")
}

// UpdateCalendarEvent overwrites a non-recurring event (websocket calendar/event/update).
func (c *Client) UpdateCalendarEvent(ctx context.Context, entity, uid string, ev NewCalendarEvent) error {
	if err := checkCalendarEntity(entity); err != nil {
		return err
	}
	if uid == "" {
		return errors.New("home assistant: calendar uid is required")
	}
	if err := ev.validate(); err != nil {
		return err
	}
	loc, err := c.location(ctx)
	if err != nil {
		return err
	}
	event := map[string]any{"summary": strings.TrimSpace(ev.Summary), "description": ev.Description, "location": ev.Location}
	if ev.AllDay {
		event["dtstart"], event["dtend"] = AllDayDates(ev.Start, ev.End, loc)
	} else {
		event["dtstart"] = ev.Start.In(loc).Format("2006-01-02T15:04:05")
		event["dtend"] = ev.End.In(loc).Format("2006-01-02T15:04:05")
	}
	return c.wsCommand(ctx, map[string]any{"type": "calendar/event/update", "entity_id": entity, "uid": uid, "event": event})
}

// DeleteCalendarEvent deletes a non-recurring event (websocket calendar/event/delete). The sync
// never calls this on its own: a deletion on one side is surfaced, not propagated.
func (c *Client) DeleteCalendarEvent(ctx context.Context, entity, uid string) error {
	if err := checkCalendarEntity(entity); err != nil {
		return err
	}
	if uid == "" {
		return errors.New("home assistant: calendar uid is required")
	}
	return c.wsCommand(ctx, map[string]any{"type": "calendar/event/delete", "entity_id": entity, "uid": uid})
}
