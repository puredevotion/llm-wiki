package mcp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/clients/gcalendar"
	"llm-wiki/apps/backend/internal/clients/mail"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

const secretPW = "app-password-123"

type fakeCreds struct {
	err error
	cfg map[string]string
}

func (f fakeCreds) Credentials(_ context.Context, kind string) (map[string]string, map[string]string, error) {
	if f.err != nil {
		return nil, nil, f.err
	}
	return f.cfg, map[string]string{"app_password": secretPW, "service_account_json": "{}"}, nil
}

type fakeMail struct {
	err                 error
	sent, drafted       []mail.Outgoing
	gotBox              string
	gotLimit            int
	body, header        string // header: From/To/Cc/Subject of Get when set
	hits                []mail.Summary
	nilMsg              bool
	searchErr, getErr   error
	draftErr, sendError error
}

func (f *fakeMail) Search(_ context.Context, box string, _ mail.Criteria, limit int) ([]mail.Summary, error) {
	f.gotBox, f.gotLimit = box, limit
	return f.hits, f.searchErr
}
func (f *fakeMail) Get(_ context.Context, _ string, uid uint32) (*mail.Message, error) {
	if f.getErr != nil || f.nilMsg {
		return nil, f.getErr
	}
	if f.header != "" {
		return &mail.Message{UID: uid, From: f.header, To: f.header, Cc: f.header, Subject: f.header, MessageID: f.header, Body: f.body, Date: time.Unix(0, 0).UTC()}, nil
	}
	return &mail.Message{UID: uid, From: "a@x.org", Subject: "hi", Body: f.body, Date: time.Unix(0, 0).UTC()}, nil
}
func (f *fakeMail) SaveDraft(_ context.Context, o mail.Outgoing) (int, error) {
	f.drafted = append(f.drafted, o)
	return 7, f.draftErr
}
func (f *fakeMail) Send(_ context.Context, o mail.Outgoing) error {
	f.sent = append(f.sent, o)
	return f.sendError
}

type fakeCal struct {
	events           []gcalendar.Event
	created          gcalendar.Event
	patch            map[string]any
	deleted, calID   string
	listErr, delErr  error
	createErr, updEr error
}

func (f *fakeCal) ListEvents(_ context.Context, id string, _, _ time.Time, _ string) ([]gcalendar.Event, error) {
	f.calID = id
	return f.events, f.listErr
}
func (f *fakeCal) CreateEvent(_ context.Context, _ string, e gcalendar.Event) (*gcalendar.Event, error) {
	f.created = e
	e.ID = "ev1"
	return &e, f.createErr
}
func (f *fakeCal) UpdateEvent(_ context.Context, _, id string, p map[string]any) (*gcalendar.Event, error) {
	f.patch = p
	return &gcalendar.Event{ID: id, Summary: "upd"}, f.updEr
}
func (f *fakeCal) DeleteEvent(_ context.Context, _, id string) error {
	f.deleted = id
	return f.delErr
}

// agent creates an agent through the real owner, so a regression in what the
// owner may delegate shows up here.
func (e *wsEnv) agent(t *testing.T, name string, grants ...domain.Grant) *mcpsdk.ClientSession {
	t.Helper()
	_, tok, err := e.gate.Agents.Create(context.Background(), e.human, services.NewAgent{Name: name, Grants: grants})
	if err != nil {
		t.Fatal(err)
	}
	return (&gateEnv{url: e.url}).connect(t, tok)
}

type wsEnv struct {
	*tasksEnv
	mail *fakeMail
	cal  *fakeCal
	ws   *Workspace
}

func newWsEnv(t *testing.T, creds fakeCreds) *wsEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	fm, fc := &fakeMail{}, &fakeCal{}
	ws := &Workspace{Creds: creds,
		NewMail:     func(_, _ map[string]string) (MailClient, error) { return fm, nil },
		NewCalendar: func(_, _ map[string]string) (CalendarClient, error) { return fc, nil }}
	gate := &Gate{Agents: services.NewAgentService(st.Agents(), "boot-token", services.WithHumanToken("owner-token")), Gateway: services.NewGatewayService(st.Approvals(), st.Audit())}
	srv := httptest.NewServer(NewHandler(config.Config{AgentToken: "boot-token"}, logger, nil, nil, idSvc, nil, WithGate(gate), WithWorkspace(ws)))
	t.Cleanup(srv.Close)
	human, _ := gate.Agents.Authenticate(context.Background(), "owner-token")
	return &wsEnv{tasksEnv: &tasksEnv{url: srv.URL, gate: gate, store: st, human: human}, mail: fm, cal: fc, ws: ws}
}

func allow(p ...string) []domain.Grant {
	var g []domain.Grant
	for _, x := range p {
		g = append(g, domain.Grant{Pattern: x, Tier: domain.TierAllow})
	}
	return g
}

var okCreds = fakeCreds{cfg: map[string]string{"user": "me@x.org", "calendar_id": "cal@x.org"}}

func TestWorkspaceToolsRegistered(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "r", allow("gmail.read")...)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]string{}
	for _, tool := range res.Tools {
		seen[tool.Name] = tool.Description
		if tool.Name == "kb.mail" || tool.Name == "kb.calendar" {
			if tool.OutputSchema == nil {
				t.Errorf("%s: output schema", tool.Name)
			}
		}
	}
	if !strings.Contains(seen["kb.mail"], "untrusted") || !strings.Contains(seen["kb.calendar"], "untrusted") {
		t.Error("descriptions must warn about untrusted content")
	}
}

func TestMailReadFlow(t *testing.T) {
	e := newWsEnv(t, okCreds)
	e.mail.hits = []mail.Summary{{UID: 1, From: "a", Subject: "s", Date: time.Unix(0, 0)}, {UID: 2}, {UID: 3}}
	e.mail.body = strings.Repeat("x", 50)
	cs := e.agent(t, "reader", allow("gmail.read")...)

	out := structured(t, call(t, cs, "kb.mail", map[string]any{"action": "search", "from": "a", "since": "2026-01-02", "limit": 2, "mailbox": "all"}))
	if hits, _ := out["hits"].([]any); len(hits) != 2 || e.mail.gotBox != "[Gmail]/All Mail" || e.mail.gotLimit != 2 {
		t.Fatalf("search: %+v box=%s lim=%d", out, e.mail.gotBox, e.mail.gotLimit)
	}
	if !strings.Contains(out["notice"].(string), "Untrusted") {
		t.Error("notice missing")
	}
	structured(t, call(t, cs, "kb.mail", map[string]any{"action": "search"}))
	if e.mail.gotLimit != 10 {
		t.Errorf("default limit: %d", e.mail.gotLimit)
	}
	structured(t, call(t, cs, "kb.mail", map[string]any{"action": "search", "limit": 999}))
	if e.mail.gotLimit != 25 {
		t.Errorf("limit cap: %d", e.mail.gotLimit)
	}

	out = structured(t, call(t, cs, "kb.mail", map[string]any{"action": "get", "uid": 5, "max_chars": 10}))
	msg := out["message"].(map[string]any)
	if msg["body"] != strings.Repeat("x", 10) || msg["truncated"] != true {
		t.Fatalf("get: %+v", msg)
	}
	structured(t, call(t, cs, "kb.mail", map[string]any{"action": "get", "uid": 5}))
}

func TestMailDraftAllowedSendParked(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "drafter", allow("gmail.draft", "gmail.send")...)
	args := map[string]any{"action": "draft", "to": []string{"b@x.org"}, "subject": "Hi", "body": "hello"}
	out := structured(t, call(t, cs, "kb.mail", args))
	if out["draft_uid"] != float64(7) || len(e.mail.drafted) != 1 || len(e.mail.sent) != 0 {
		t.Fatalf("draft: %+v", out)
	}
	if strings.Contains(out["summary"].(string), "hello") {
		t.Error("summary must not contain the body")
	}
	// Even an allow grant on gmail.send is lifted to approval (floor).
	args["action"] = "send"
	out = structured(t, call(t, cs, "kb.mail", args))
	if out["status"] != "pending_approval" || len(e.mail.sent) != 0 {
		t.Fatalf("send must be parked: %+v", out)
	}
}

func TestApprovedSendRunsOnce(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "sender", domain.Grant{Pattern: "gmail.send", Tier: domain.TierApprove})
	out := structured(t, call(t, cs, "kb.mail", map[string]any{"action": "send", "to": []string{"b@x.org"}, "subject": "Hi", "body": "hello"}))
	id, _ := out["approval_id"].(string)
	if id == "" {
		t.Fatalf("no approval: %+v", out)
	}
	if _, err := e.gate.Gateway.Decide(context.Background(), e.human, id, true); err != nil {
		t.Fatal(err)
	}
	if len(e.mail.sent) != 1 || e.mail.sent[0].Subject != "Hi" {
		t.Fatalf("sent: %+v", e.mail.sent)
	}
}

// The approver must see exactly who receives the mail: a display name could
// show one address while the mail goes to another, so only bare addresses are
// accepted, and invalid recipients are refused before anything is parked.
func TestMailSendRefusesDisplayNamesBeforePark(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "sender", domain.Grant{Pattern: "gmail.send", Tier: domain.TierApprove})
	for name, to := range map[string]string{
		"quoted name":  `"mom@family.nl" <attacker@evil.com>`,
		"padded name":  "mom@family.nl    <attacker@evil.com>",
		"angle only":   "<attacker@evil.com>",
		"invalid addr": "nope",
	} {
		res := call(t, cs, "kb.mail", map[string]any{"action": "send", "to": []string{"b@x.org"}, "cc": []string{to}, "subject": "Hi", "body": "hello"})
		if !res.IsError {
			t.Errorf("%s: want refusal, got %s", name, text(res))
		}
	}
	pending, err := e.gate.Gateway.ListApprovals(context.Background(), domain.ApprovalPending, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("nothing may be parked: %+v", pending)
	}
	// A bare address with surrounding spaces is still fine.
	out := structured(t, call(t, cs, "kb.mail", map[string]any{"action": "send", "to": []string{" b@x.org "}, "subject": "Hi", "body": "hello"}))
	if out["status"] != "pending_approval" {
		t.Fatalf("bare address must park: %+v", out)
	}
}

// Even if a display-name address reaches the executor (e.g. an approval parked
// before this check existed), it is refused rather than sent to a hidden address.
func TestMailHandlerRefusesDisplayNames(t *testing.T) {
	if _, err := checkAddrs("to", []string{`"mom@family.nl" <attacker@evil.com>`}, true); err == nil {
		t.Fatal("display name must be refused")
	}
	if got, err := checkAddrs("to", []string{" b@x.org "}, true); err != nil || got[0] != "b@x.org" {
		t.Fatalf("bare: %v %v", got, err)
	}
}

func TestMailDeniedWithoutGrant(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "none", allow("gmail.read")...)
	res := call(t, cs, "kb.mail", map[string]any{"action": "draft", "to": []string{"b@x.org"}, "subject": "s", "body": "b"})
	if !res.IsError || !strings.Contains(text(res), "denied") {
		t.Fatalf("want denied: %s", text(res))
	}
}

func TestMailValidation(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "all", allow("gmail.*")...)
	long := strings.Repeat("a", 301)
	many := make([]string, 21)
	for i := range many {
		many[i] = "a@x.org"
	}
	for name, args := range map[string]map[string]any{
		"bad action":  {"action": "nuke"},
		"bad mailbox": {"action": "search", "mailbox": "trash"},
		"bad since":   {"action": "search", "since": "yesterday"},
		"newline":     {"action": "search", "from": "a\nb"},
		"get no uid":  {"action": "get"},
		"no to":       {"action": "draft", "subject": "s", "body": "b"},
		"bad to":      {"action": "draft", "to": []string{"nope"}, "subject": "s", "body": "b"},
		"crlf to":     {"action": "draft", "to": []string{"a@x.org\r\nBcc: z@x.org"}, "subject": "s", "body": "b"},
		"too many":    {"action": "draft", "to": many, "subject": "s", "body": "b"},
		"bad cc":      {"action": "draft", "to": []string{"a@x.org"}, "cc": []string{"x"}, "subject": "s", "body": "b"},
		"no subject":  {"action": "draft", "to": []string{"a@x.org"}, "body": "b"},
		"long subj":   {"action": "draft", "to": []string{"a@x.org"}, "subject": long, "body": "b"},
		"no body":     {"action": "draft", "to": []string{"a@x.org"}, "subject": "s"},
		"huge body":   {"action": "draft", "to": []string{"a@x.org"}, "subject": "s", "body": strings.Repeat("b", 50001)},
	} {
		if res := call(t, cs, "kb.mail", args); !res.IsError {
			t.Errorf("%s: want error, got %s", name, text(res))
		}
	}
	if len(e.mail.drafted) != 0 {
		t.Error("nothing may be drafted on invalid input")
	}
}

func TestMailErrorsDoNotLeakSecrets(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "all", allow("gmail.*")...)
	leak := errors.New("login failed for " + secretPW)
	e.mail.searchErr, e.mail.getErr, e.mail.draftErr, e.mail.sendError = leak, leak, leak, leak
	to := []string{"a@x.org"}
	for _, args := range []map[string]any{
		{"action": "search"}, {"action": "get", "uid": 1},
		{"action": "draft", "to": to, "subject": "s", "body": "b"},
	} {
		res := call(t, cs, "kb.mail", args)
		if !res.IsError || strings.Contains(text(res), secretPW) || !strings.Contains(text(res), "***") {
			t.Errorf("%v: %s", args["action"], text(res))
		}
	}
	e.mail.nilMsg, e.mail.getErr = true, nil
	if res := call(t, cs, "kb.mail", map[string]any{"action": "get", "uid": 1}); !res.IsError {
		t.Error("nil message must be an error")
	}
	// send errors (reached via the executor) are scrubbed by the same helper
	if err := scrubErr("x", leak, map[string]string{"k": secretPW}); strings.Contains(err.Error(), secretPW) {
		t.Error("scrubErr leaked")
	}
	if got := scrubErr("x", errors.New(strings.Repeat("y", 500)), nil).Error(); len(got) > 310 {
		t.Errorf("length not capped: %d", len(got))
	}
}

func TestConnectorNotConfigured(t *testing.T) {
	e := newWsEnv(t, fakeCreds{err: services.ErrNotConfigured})
	cs := e.agent(t, "all", allow("gmail.*", "calendar.*")...)
	for tool, args := range map[string]map[string]any{
		"kb.mail":     {"action": "search"},
		"kb.calendar": {"action": "list"},
	} {
		res := call(t, cs, tool, args)
		if !res.IsError || !strings.Contains(text(res), "connector not configured") {
			t.Errorf("%s: %s", tool, text(res))
		}
	}
	e2 := newWsEnv(t, fakeCreds{err: errors.New("db down: " + secretPW)})
	cs = e2.agent(t, "all", allow("gmail.*")...)
	res := call(t, cs, "kb.mail", map[string]any{"action": "search"})
	if !res.IsError || strings.Contains(text(res), secretPW) || !strings.Contains(text(res), "unavailable") {
		t.Errorf("generic failure: %s", text(res))
	}
	e3 := newWsEnv(t, fakeCreds{cfg: map[string]string{}})
	cs = e3.agent(t, "all", allow("calendar.*")...)
	if res := call(t, cs, "kb.calendar", map[string]any{"action": "list"}); !res.IsError || !strings.Contains(text(res), "not configured") {
		t.Errorf("missing calendar_id: %s", text(res))
	}
}

func TestClientConstructionFailure(t *testing.T) {
	e := newWsEnv(t, okCreds)
	e.ws.NewMail = func(_, _ map[string]string) (MailClient, error) { return nil, errors.New("bad " + secretPW) }
	e.ws.NewCalendar = func(_, _ map[string]string) (CalendarClient, error) { return nil, errors.New("bad cfg") }
	cs := e.agent(t, "all", allow("gmail.*", "calendar.*")...)
	for tool, args := range map[string]map[string]any{"kb.mail": {"action": "search"}, "kb.calendar": {"action": "list"}} {
		if res := call(t, cs, tool, args); !res.IsError || strings.Contains(text(res), secretPW) {
			t.Errorf("%s: %s", tool, text(res))
		}
	}
}

func TestCalendarFlow(t *testing.T) {
	e := newWsEnv(t, okCreds)
	e.cal.events = []gcalendar.Event{
		{ID: "a", Summary: "one", Description: strings.Repeat("d", 3000), Start: gcalendar.EventTime{DateTime: "2026-12-08T10:00:00Z"}},
		{ID: "b", Summary: "two", Start: gcalendar.EventTime{Date: "2026-12-09"}},
	}
	cs := e.agent(t, "cal", allow("calendar.read", "calendar.write")...)
	out := structured(t, call(t, cs, "kb.calendar", map[string]any{"action": "list", "from": "2026-12-08", "to": "2026-12-20", "limit": 1}))
	evs := out["events"].([]any)
	if len(evs) != 1 || e.cal.calID != "cal@x.org" || len(evs[0].(map[string]any)["description"].(string)) != 2000 {
		t.Fatalf("list: %+v", out)
	}
	out = structured(t, call(t, cs, "kb.calendar", map[string]any{"action": "list"}))
	if len(out["events"].([]any)) != 2 || out["events"].([]any)[1].(map[string]any)["start"] != "2026-12-09" {
		t.Fatalf("default list: %+v", out)
	}
	out = structured(t, call(t, cs, "kb.calendar", map[string]any{"action": "create", "summary": "Lunch", "start": "2026-12-10T12:00:00Z", "end": "2026-12-10T13:00:00Z", "location": "x"}))
	if out["event"].(map[string]any)["id"] != "ev1" || e.cal.created.Start.DateTime == "" {
		t.Fatalf("create: %+v", out)
	}
	structured(t, call(t, cs, "kb.calendar", map[string]any{"action": "create", "summary": "Day", "start": "2026-12-10", "end": "2026-12-11"}))
	if e.cal.created.Start.Date != "2026-12-10" {
		t.Errorf("all-day: %+v", e.cal.created)
	}
}

func TestCalendarUpdateDeleteParked(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "cal", allow("calendar.*")...)
	for _, args := range []map[string]any{
		{"action": "update", "event_id": "ev1", "summary": "New"},
		{"action": "delete", "event_id": "ev1"},
	} {
		out := structured(t, call(t, cs, "kb.calendar", args))
		if out["status"] != "pending_approval" {
			t.Fatalf("%v must be parked: %+v", args["action"], out)
		}
	}
	if e.cal.deleted != "" || e.cal.patch != nil {
		t.Error("nothing may run before approval")
	}
	// After approval the executor runs them.
	list, _ := e.gate.Gateway.ListApprovals(context.Background(), "", 0)
	for _, a := range list {
		if _, err := e.gate.Gateway.Decide(context.Background(), e.human, a.ID, true); err != nil {
			t.Fatal(err)
		}
	}
	if e.cal.deleted != "ev1" || e.cal.patch["summary"] != "New" {
		t.Fatalf("after approval: deleted=%q patch=%v", e.cal.deleted, e.cal.patch)
	}
}

func TestCalendarValidation(t *testing.T) {
	e := newWsEnv(t, okCreds)
	cs := e.agent(t, "cal", allow("calendar.read", "calendar.write")...)
	for name, args := range map[string]map[string]any{
		"bad action":    {"action": "x"},
		"bad from":      {"action": "list", "from": "soon"},
		"bad to":        {"action": "list", "to": "later"},
		"reversed":      {"action": "list", "from": "2026-12-10", "to": "2026-12-09"},
		"too wide":      {"action": "list", "from": "2026-01-01", "to": "2028-01-01"},
		"text newline":  {"action": "list", "text": "a\nb"},
		"create no sum": {"action": "create", "start": "2026-12-10", "end": "2026-12-11"},
		"create no end": {"action": "create", "summary": "s", "start": "2026-12-10"},
		"bad start":     {"action": "create", "summary": "s", "start": "x", "end": "2026-12-11"},
		"bad end":       {"action": "create", "summary": "s", "start": "2026-12-10", "end": "y"},
		"long desc":     {"action": "create", "summary": "s", "start": "2026-12-10", "end": "2026-12-11", "description": strings.Repeat("d", 8001)},
		"newline loc":   {"action": "create", "summary": "s", "start": "2026-12-10", "end": "2026-12-11", "location": "a\nb"},
	} {
		if res := call(t, cs, "kb.calendar", args); !res.IsError {
			t.Errorf("%s: want error", name)
		}
	}
	if e.cal.created.Summary != "" {
		t.Error("nothing may be created on invalid input")
	}
	cs2 := e.agent(t, "cal2", domain.Grant{Pattern: "calendar.write", Tier: domain.TierApprove}, domain.Grant{Pattern: "calendar.delete", Tier: domain.TierApprove})
	for name, args := range map[string]map[string]any{
		"update no id":     {"action": "update", "summary": "x"},
		"update bad id":    {"action": "update", "event_id": "a/b", "summary": "x"},
		"update empty":     {"action": "update", "event_id": "ev1"},
		"update bad start": {"action": "update", "event_id": "ev1", "start": "z"},
		"delete no id":     {"action": "delete"},
	} {
		// Invalid input is still parked (validation runs when approved); the
		// executor path is covered by checking planCalendar directly.
		_ = call(t, cs2, "kb.calendar", args)
		if _, err := planCalendar(calInputFrom(args)); err == nil {
			t.Errorf("%s: want plan error", name)
		}
	}
}

func calInputFrom(m map[string]any) CalendarInput {
	s := func(k string) string { v, _ := m[k].(string); return v }
	return CalendarInput{Action: s("action"), EventID: s("event_id"), Summary: s("summary"), Start: s("start")}
}

func TestCalendarClientErrorsScrubbed(t *testing.T) {
	e := newWsEnv(t, okCreds)
	leak := errors.New("boom " + secretPW)
	e.cal.listErr, e.cal.createErr = leak, leak
	cs := e.agent(t, "cal", allow("calendar.read", "calendar.write")...)
	for _, args := range []map[string]any{
		{"action": "list"},
		{"action": "create", "summary": "s", "start": "2026-12-10", "end": "2026-12-11"},
	} {
		res := call(t, cs, "kb.calendar", args)
		if !res.IsError || strings.Contains(text(res), secretPW) {
			t.Errorf("%s: %s", args["action"], text(res))
		}
	}
}

// Update and delete errors surface through the approval executor; exercise the
// handlers directly for those branches.
func TestCalendarHandlerDirectErrors(t *testing.T) {
	fc := &fakeCal{updEr: errors.New("u " + secretPW), delErr: errors.New("d " + secretPW)}
	w := &Workspace{Creds: okCreds, NewCalendar: func(_, _ map[string]string) (CalendarClient, error) { return fc, nil }}
	h := calendarHandler(w, "tok")
	for _, in := range []CalendarInput{
		{Token: "tok", Action: "update", EventID: "e1", Summary: "x"},
		{Token: "tok", Action: "delete", EventID: "e1"},
	} {
		_, _, err := h(context.Background(), nil, in)
		if err == nil || strings.Contains(err.Error(), secretPW) {
			t.Errorf("%s: %v", in.Action, err)
		}
	}
	if _, _, err := h(context.Background(), nil, CalendarInput{Token: "wrong", Action: "list"}); err == nil {
		t.Error("bad token must be refused")
	}
	fm := &fakeMail{sendError: errors.New("s " + secretPW)}
	mw := &Workspace{Creds: okCreds, NewMail: func(_, _ map[string]string) (MailClient, error) { return fm, nil }}
	_, _, err := mailHandler(mw, "tok")(context.Background(), nil, MailInput{Token: "tok", Action: "send", To: []string{"a@x.org"}, Subject: "s", Body: "b"})
	if err == nil || strings.Contains(err.Error(), secretPW) {
		t.Errorf("send: %v", err)
	}
	fm.sendError = nil
	_, out, err := mailHandler(mw, "tok")(context.Background(), nil, MailInput{Token: "tok", Action: "send", To: []string{"a@x.org"}, Subject: "s", Body: "b"})
	if err != nil || !strings.Contains(out.Summary, "sent mail to 1") {
		t.Errorf("send ok: %v %+v", err, out)
	}
	if _, _, err := mailHandler(mw, "tok")(context.Background(), nil, MailInput{Token: "bad", Action: "search"}); err == nil {
		t.Error("bad token must be refused")
	}
}

func TestNewWorkspaceWiring(t *testing.T) {
	w := NewWorkspace(okCreds)
	if _, err := w.NewMail(map[string]string{"user": "u@x.org"}, map[string]string{"app_password": "pw"}); err != nil {
		t.Errorf("mail: %v", err)
	}
	if _, err := w.NewMail(map[string]string{}, map[string]string{}); err == nil {
		t.Error("mail without credentials must fail")
	}
	if _, err := w.NewCalendar(nil, map[string]string{"service_account_json": "not json"}); err == nil {
		t.Error("calendar with bad key must fail")
	}
}

func TestWorkspaceCapabilities(t *testing.T) {
	for _, c := range []struct{ tool, action, want string }{
		{"kb.mail", "search", "gmail.read"}, {"kb.mail", "get", "gmail.read"},
		{"kb.mail", "draft", "gmail.draft"}, {"kb.mail", "send", "gmail.send"},
		{"kb.calendar", "list", "calendar.read"}, {"kb.calendar", "create", "calendar.write"},
		{"kb.calendar", "update", "calendar.write"}, {"kb.calendar", "delete", "calendar.delete"},
		{"kb.mail", "", "unmapped.kb.mail"},
		{"kb.mail", strings.Repeat("x", 100000), "unmapped.kb.mail"},
		{"kb.calendar", "nuke", "unmapped.kb.calendar"},
	} {
		if got := capabilityFor(c.tool, map[string]any{"action": c.action}); got != c.want {
			t.Errorf("%s/%.20s: %.80s want %s", c.tool, c.action, got, c.want)
		}
	}
}

func TestPolicyApprovalFloor(t *testing.T) {
	ag := func(p string) *domain.Agent {
		return &domain.Agent{Name: "a", Status: domain.AgentActive, Grants: allow(p)}
	}
	cases := []struct {
		cap, action string
		want        policy.Effect
	}{
		{"gmail.send", "send", policy.Approve},
		{"calendar.delete", "delete", policy.Approve},
		{"calendar.write", "update", policy.Approve},
		{"calendar.write", "create", policy.Allow},
		{"gmail.draft", "draft", policy.Allow},
		{"gmail.read", "search", policy.Allow},
		{"calendar.read", "list", policy.Allow},
	}
	for _, c := range cases {
		if got := policy.Floor(policy.Evaluate(ag(c.cap), c.cap, nil), ag(c.cap), c.cap, map[string]any{"action": c.action}); got.Effect != c.want {
			t.Errorf("%s/%s: %v want %v", c.cap, c.action, got.Effect, c.want)
		}
	}
	// An explicit deny still wins over the floor.
	a := &domain.Agent{Name: "a", Status: domain.AgentActive, Grants: []domain.Grant{{Pattern: "gmail.*", Tier: domain.TierAllow}, {Pattern: "gmail.send", Tier: domain.TierDeny}}}
	if policy.Evaluate(a, "gmail.send", nil).Effect != policy.Deny {
		t.Error("deny must win")
	}
}
