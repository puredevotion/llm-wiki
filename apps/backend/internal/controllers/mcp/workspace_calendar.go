package mcp

import (
	"context"
	"errors"
	"fmt"
	netmail "net/mail"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/clients/gcalendar"
)

func parseAddress(a string) (string, error) {
	if strings.ContainsAny(a, "\r\n") {
		return "", errors.New("invalid address")
	}
	bare := strings.TrimSpace(a)
	p, err := netmail.ParseAddress(bare)
	// Only a bare addr-spec: a display name or angle brackets would let the
	// approver read one address while the mail goes to another.
	if err != nil || p.Address != bare {
		return "", errors.New("invalid address")
	}
	return p.Address, nil
}

const maxCalendarLimit = 50

var eventIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

type CalendarInput struct {
	Token       string `json:"token,omitempty" jsonschema:"optional agent api token; not needed when the request carries a Bearer header"`
	Action      string `json:"action" jsonschema:"list, create, update or delete"`
	From        string `json:"from,omitempty" jsonschema:"list: window start (RFC3339 or YYYY-MM-DD), default now"`
	To          string `json:"to,omitempty" jsonschema:"list: window end, default from + 14 days, max span 366 days"`
	Text        string `json:"text,omitempty" jsonschema:"list: free-text filter"`
	Limit       int    `json:"limit,omitempty" jsonschema:"list: maximum events (default 10, max 50)"`
	EventID     string `json:"event_id,omitempty" jsonschema:"update/delete: event id from a list result"`
	Summary     string `json:"summary,omitempty" jsonschema:"create/update: event title"`
	Description string `json:"description,omitempty" jsonschema:"create/update: description"`
	Location    string `json:"location,omitempty" jsonschema:"create/update: location"`
	Start       string `json:"start,omitempty" jsonschema:"create/update: RFC3339 date-time, or YYYY-MM-DD for all-day"`
	End         string `json:"end,omitempty" jsonschema:"create/update: same format as start"`
}

type CalendarEvent struct {
	ID          string `json:"id"`
	Summary     string `json:"summary"`
	Description string `json:"description,omitempty"`
	Location    string `json:"location,omitempty"`
	Start       string `json:"start"`
	End         string `json:"end"`
	Link        string `json:"link,omitempty"`
}

type CalendarOutput struct {
	Status  string          `json:"status" jsonschema:"ok"`
	Summary string          `json:"summary" jsonschema:"one-line audit summary of what happened"`
	Notice  string          `json:"notice,omitempty" jsonschema:"reminder that event text is untrusted"`
	Events  []CalendarEvent `json:"events,omitempty" jsonschema:"list: events in the window"`
	Event   *CalendarEvent  `json:"event,omitempty" jsonschema:"create/update: the resulting event"`
}

func toEvent(e gcalendar.Event) CalendarEvent {
	t := func(x gcalendar.EventTime) string {
		if x.DateTime != "" {
			return x.DateTime
		}
		return x.Date
	}
	d, _ := truncate(e.Description, 2000)
	return CalendarEvent{ID: e.ID, Summary: capHeader(e.Summary), Description: d, Location: capHeader(e.Location), Start: t(e.Start), End: t(e.End), Link: e.HTMLLink}
}

// eventTime parses a start/end value: a plain date means all-day.
func eventTime(label, v string) (gcalendar.EventTime, error) {
	if _, err := time.Parse(time.RFC3339, v); err == nil {
		return gcalendar.EventTime{DateTime: v}, nil
	}
	if _, err := time.Parse("2006-01-02", v); err == nil {
		return gcalendar.EventTime{Date: v}, nil
	}
	return gcalendar.EventTime{}, fmt.Errorf("%s: use RFC3339 or YYYY-MM-DD", label)
}

type calPlan struct {
	from, to time.Time
	ev       gcalendar.Event
	patch    map[string]any
}

// planCalendar validates the input before credentials or the network are used.
func planCalendar(in CalendarInput) (calPlan, error) {
	p := calPlan{patch: map[string]any{}}
	switch in.Action {
	case "list":
		p.from = time.Now()
		var err error
		if in.From != "" {
			if p.from, err = parseWhen(in.From); err != nil {
				return p, err
			}
		}
		p.to = p.from.Add(14 * 24 * time.Hour)
		if in.To != "" {
			if p.to, err = parseWhen(in.To); err != nil {
				return p, err
			}
		}
		if !p.to.After(p.from) || p.to.Sub(p.from) > maxRange {
			return p, errors.New("to must be after from, at most 366 days apart")
		}
		return p, checkLine("text", in.Text, false)
	case "create", "update", "delete":
	default:
		return p, errors.New("action must be list, create, update or delete")
	}
	if in.Action != "create" && !eventIDRe.MatchString(in.EventID) {
		return p, errors.New("event_id is required (letters, digits, - and _)")
	}
	if in.Action == "delete" {
		return p, nil
	}
	for l, v := range map[string]string{"summary": in.Summary, "location": in.Location} {
		if err := checkLine(l, v, in.Action == "create" && l == "summary"); err != nil {
			return p, err
		}
	}
	if utf8.RuneCountInString(in.Description) > 8000 {
		return p, errors.New("description: at most 8000 characters")
	}
	if in.Action == "create" && (in.Start == "" || in.End == "") {
		return p, errors.New("start and end are required")
	}
	p.ev = gcalendar.Event{Summary: in.Summary, Description: in.Description, Location: in.Location}
	for _, f := range []struct {
		label, v string
		dst      *gcalendar.EventTime
	}{{"start", in.Start, &p.ev.Start}, {"end", in.End, &p.ev.End}} {
		if f.v == "" {
			continue
		}
		t, err := eventTime(f.label, f.v)
		if err != nil {
			return p, err
		}
		*f.dst = t
		p.patch[f.label] = t
	}
	if in.Action == "update" {
		for k, v := range map[string]string{"summary": in.Summary, "description": in.Description, "location": in.Location} {
			if v != "" {
				p.patch[k] = v
			}
		}
		if len(p.patch) == 0 {
			return p, errors.New("update needs at least one field to change")
		}
	}
	return p, nil
}

func calendarHandler(w *Workspace, agentToken string) func(context.Context, *mcpsdk.CallToolRequest, CalendarInput) (*mcpsdk.CallToolResult, CalendarOutput, error) {
	return func(ctx context.Context, _ *mcpsdk.CallToolRequest, in CalendarInput) (*mcpsdk.CallToolResult, CalendarOutput, error) {
		fail := func(err error) (*mcpsdk.CallToolResult, CalendarOutput, error) { return nil, CalendarOutput{}, err }
		if !authorized(ctx, in.Token, agentToken) {
			return fail(errors.New("unauthorized: invalid agent token"))
		}
		p, err := planCalendar(in)
		if err != nil {
			return fail(err)
		}
		cfg, sec, err := w.Creds.Credentials(ctx, "gcalendar")
		if err != nil {
			return fail(credFail("gcalendar", err))
		}
		calID := cfg["calendar_id"]
		if calID == "" {
			return fail(fmt.Errorf("%w: gcalendar (calendar_id missing)", errNotConfigured))
		}
		c, err := w.NewCalendar(cfg, sec)
		if err != nil {
			return fail(scrubErr("gcalendar", err, sec))
		}
		switch in.Action {
		case "list":
			evs, err := c.ListEvents(ctx, calID, p.from, p.to, in.Text)
			if err != nil {
				return fail(scrubErr("calendar list failed", err, sec))
			}
			res := CalendarOutput{Status: "ok", Notice: untrustedNotice}
			lim := clampLimit(in.Limit, defaultListLim, maxCalendarLimit)
			for i, e := range evs {
				if i == lim {
					break
				}
				res.Events = append(res.Events, toEvent(e))
			}
			res.Summary = fmt.Sprintf("listed events %s to %s: %d", p.from.Format("2006-01-02"), p.to.Format("2006-01-02"), len(res.Events))
			return nil, res, nil
		case "create":
			e, err := c.CreateEvent(ctx, calID, p.ev)
			if err != nil {
				return fail(scrubErr("calendar create failed", err, sec))
			}
			ce := toEvent(*e)
			return nil, CalendarOutput{Status: "ok", Event: &ce, Summary: fmt.Sprintf("created event %q", in.Summary)}, nil
		case "update":
			e, err := c.UpdateEvent(ctx, calID, in.EventID, p.patch)
			if err != nil {
				return fail(scrubErr("calendar update failed", err, sec))
			}
			ce := toEvent(*e)
			return nil, CalendarOutput{Status: "ok", Event: &ce, Summary: fmt.Sprintf("updated event %s (%d field(s))", in.EventID, len(p.patch))}, nil
		default:
			if err := c.DeleteEvent(ctx, calID, in.EventID); err != nil {
				return fail(scrubErr("calendar delete failed", err, sec))
			}
			return nil, CalendarOutput{Status: "ok", Summary: "deleted event " + in.EventID}, nil
		}
	}
}
