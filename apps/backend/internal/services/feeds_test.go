package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type feedEnv struct {
	st    *memory.Store
	graph *propGraph
	ops   *mockOpRepo
	svc   *FeedImportService
	ctx   context.Context
}

func newFeedEnv(t *testing.T) *feedEnv {
	t.Helper()
	st := memory.NewStore()
	g := &propGraph{}
	ops := &mockOpRepo{ops: map[string]*domain.Operation{}}
	opts := []TaskOption{WithDomainEvents(st, st.Events()), withClock(func() time.Time { return taskNow })}
	companies := NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), g, opts...)
	projects := NewProjectService(st.Projects(), g, opts...)
	return &feedEnv{st: st, graph: g, ops: ops,
		svc: NewFeedImportService(companies, projects, st.Timeline(), st.EventLinks(), ops, g, opts...),
		ctx: WithCall(context.Background(), CallInfo{AgentID: "agent-1", RequestID: "req-1"})}
}

func samplePayload() FeedPayload {
	return FeedPayload{
		Feed:   "CRE Weekly",
		Window: FeedWindow{Start: "2026-11-30", End: "2026-12-06"},
		Events: []FeedEvent{
			{Title: "Rabobank finances Vonovia portfolio", OccurredAt: "2026-12-01", Summary: "EUR 500m loan.", Category: "Financing", Area: "DE",
				Companies: []FeedEventCompany{{Name: "Rabobank N.V.", Role: "lender"}, {Name: "Vonovia", Role: "borrower"}},
				SourceURL: "https://example.com/a", SourceName: "FD"},
			{Title: "Segro buys logistics park", OccurredAt: "2026-12-03T09:30:00+01:00", Summary: "Deal.",
				Companies: []FeedEventCompany{{Name: "SEGRO plc", Role: "buyer"}, {Name: "Unknown Seller BV"}}, ExternalID: "fd-123"},
		},
		Companies: []FeedCompany{
			{Name: "Rabobank", Country: "NL", Sector: "Banking", Website: "https://rabobank.com"},
			{Name: "Rabobank N.V.", Description: "Dutch cooperative bank"},
			{Name: "Vonovia SE", Country: "DE", Sector: "Residential"},
			{Name: "Deutsche Wohnen SE", Country: "DE", Parent: "Vonovia SE"},
			{Name: "Segro plc", Country: "UK", Parent: "Segro Group Holdings"},
		},
	}
}

func TestFeedImportCreatesProjectCompaniesAndEvents(t *testing.T) {
	e := newFeedEnv(t)
	res, err := e.svc.Import(e.ctx, samplePayload())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Errors) != 0 {
		t.Fatalf("errors: %+v", res.Errors)
	}
	// Rabobank, Vonovia, Deutsche Wohnen, Segro, Segro Group Holdings (parent), Unknown Seller.
	if res.CreatedEvents != 2 || res.UpdatedEvents != 0 || res.UnchangedEvents != 0 || res.CreatedCompanies != 6 || res.UpdatedCompanies != 0 {
		t.Fatalf("counts: %+v", res)
	}
	p, err := e.st.Projects().FindByID(e.ctx, res.ProjectID)
	if err != nil || p == nil || p.Name != "CRE Weekly" || p.Status != domain.ProjectActive || p.Description != "Imported news feed" {
		t.Fatalf("project: %+v %v", p, err)
	}
	rabo, _ := e.st.Companies().FindByNormalizedName(e.ctx, "rabobank")
	if rabo == nil || rabo.Name != "Rabobank" || rabo.Description != "Dutch cooperative bank" || rabo.Country != "NL" || len(rabo.Aliases) != 1 {
		t.Fatalf("one rabobank profile with alias: %+v", rabo)
	}
	dw, _ := e.st.Companies().FindByNormalizedName(e.ctx, "deutsche wohnen")
	von, _ := e.st.Companies().FindByNormalizedName(e.ctx, "vonovia")
	if dw == nil || von == nil || dw.ParentID != von.ID {
		t.Fatalf("parent link: %+v %+v", dw, von)
	}
	if hold, _ := e.st.Companies().FindByNormalizedName(e.ctx, "segro group holdings"); hold == nil {
		t.Fatal("bare parent profile must be created")
	}

	id := NewsEventID("CRE Weekly", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), "Rabobank finances Vonovia portfolio", "")
	if !strings.HasPrefix(id, "evt_") || len(id) != 20 {
		t.Fatalf("id: %q", id)
	}
	ev, _ := e.st.Timeline().FindByID(e.ctx, id)
	if ev == nil || ev.Kind != domain.EventNews || ev.Body != "EUR 500m loan." || ev.OccurredAt == nil || !ev.OccurredAt.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("event: %+v", ev)
	}
	md := ev.Metadata
	if md["category"] != "Financing" || md["area"] != "DE" || md["source_url"] != "https://example.com/a" || md["source_name"] != "FD" ||
		md["feed"] != "CRE Weekly" || md["project_id"] != res.ProjectID {
		t.Fatalf("metadata: %+v", md)
	}
	cos, _ := md["companies"].([]map[string]any)
	if len(cos) != 2 || cos[0]["id"] != rabo.ID || cos[0]["role"] != "lender" || cos[0]["name"] != "Rabobank" || cos[1]["id"] != von.ID {
		t.Fatalf("metadata companies: %#v", md["companies"])
	}
	// External ids drive the id when given; RFC3339 times are kept in UTC.
	extID := NewsEventID("CRE Weekly", time.Time{}, "", "fd-123")
	ext, _ := e.st.Timeline().FindByID(e.ctx, extID)
	if ext == nil || !ext.OccurredAt.Equal(time.Date(2026, 12, 3, 8, 30, 0, 0, time.UTC)) || ext.Metadata["external_id"] != "fd-123" {
		t.Fatalf("external id event: %+v", ext)
	}

	links, _ := e.st.EventLinks().CompanyEvents(e.ctx, rabo.ID, 0)
	if len(links) != 1 || links[0].EventID != id || links[0].Role != "lender" {
		t.Fatalf("company links: %+v", links)
	}
	pl, _ := e.st.EventLinks().ProjectEvents(e.ctx, res.ProjectID, 0)
	if len(pl) != 2 || pl[0].EventID != extID {
		t.Fatalf("project links newest first: %+v", pl)
	}
	evs, err := e.svc.ProjectEvents(e.ctx, res.ProjectID, 10)
	if err != nil || len(evs) != 2 || evs[0].ID != extID {
		t.Fatalf("project events: %+v %v", evs, err)
	}
	if _, err := e.svc.ProjectEvents(e.ctx, "proj_nope", 10); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}

	// Graph: event nodes, HAPPENED_DURING project, INVOLVES company with role.
	inv := fmt.Sprintf("Event:%s-INVOLVES->Company:%s", id, rabo.ID)
	if e.graph.edgeProps[inv]["role"] != "lender" {
		t.Fatalf("involves edge: %v", e.graph.edgeProps)
	}
	hasEdge := func(want string) bool {
		for _, x := range e.graph.edges {
			if x == want {
				return true
			}
		}
		return false
	}
	if !hasEdge(fmt.Sprintf("Event:%s-HAPPENED_DURING->Project:%s", id, res.ProjectID)) || e.graph.nodes[id] != "Event" {
		t.Fatalf("graph: %v", e.graph.edges)
	}
	if e.ops.ops["op_evt_"+id] == nil {
		t.Fatal("sync operation must be logged for clients")
	}

	// Domain events: project.created, company.* and one feed.imported with counts.
	pending, _ := e.st.Events().Pending(context.Background(), 1000, 10)
	var feed *domain.DomainEvent
	created := 0
	for _, ev := range pending {
		switch ev.Type {
		case domain.EventFeedImported:
			feed = ev
		case domain.EventCompanyCreated:
			created++
		}
	}
	if feed == nil || feed.SubjectID != res.ProjectID || feed.SubjectKind != "project" || feed.ActorID != "agent-1" ||
		feed.PayloadInt("created_events") != 2 || feed.PayloadString("feed") != "CRE Weekly" || feed.PayloadString("window_start") != "2026-11-30" {
		t.Fatalf("feed.imported: %+v", feed)
	}
	if created != 6 {
		t.Fatalf("company.created events: %d", created)
	}
}

func TestFeedImportIsIdempotent(t *testing.T) {
	e := newFeedEnv(t)
	first, err := e.svc.Import(e.ctx, samplePayload())
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.svc.Import(e.ctx, samplePayload())
	if err != nil {
		t.Fatal(err)
	}
	if second.CreatedEvents != 0 || second.UpdatedEvents != 0 || second.UnchangedEvents != 2 ||
		second.CreatedCompanies != 0 || second.UpdatedCompanies != 0 || second.ProjectID != first.ProjectID {
		t.Fatalf("second import must create nothing: %+v", second)
	}
	projects, _ := e.st.Projects().List(e.ctx, "", 0)
	if len(projects) != 1 {
		t.Fatalf("one project: %d", len(projects))
	}

	// Overlapping week with one changed summary and one new event.
	p := samplePayload()
	p.Events[0].Summary = "EUR 550m loan."
	p.Events = append(p.Events, FeedEvent{Title: "New one", OccurredAt: "2026-12-05", Companies: []FeedEventCompany{{Name: "Rabobank"}}})
	p.Companies = []FeedCompany{{Name: "Vonovia", Website: "https://vonovia.com"}}
	third, err := e.svc.Import(e.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if third.CreatedEvents != 1 || third.UpdatedEvents != 1 || third.UnchangedEvents != 1 || third.UpdatedCompanies != 1 || third.CreatedCompanies != 0 {
		t.Fatalf("overlap: %+v", third)
	}
	all, _ := e.st.Timeline().Fetch(e.ctx, nil, nil, 0)
	if len(all) != 3 {
		t.Fatalf("no duplicates: %d events", len(all))
	}
}

// Two spellings of one company in the same payload with different values
// are merged first (later non-empty values win), so re-importing the file
// does not flip the profile back and forth.
func TestFeedImportMergesDuplicateCompaniesInPayload(t *testing.T) {
	e := newFeedEnv(t)
	p := FeedPayload{Feed: "CRE Weekly", Window: FeedWindow{Start: "2026-12-01", End: "2026-12-07"},
		Companies: []FeedCompany{
			{Name: "Rabobank", Country: "NL", Description: "Dutch cooperative bank"},
			{Name: "Rabobank N.V.", Description: "Dutch cooperative bank (legal entity)", Sector: "Banking"},
			{Name: "rabobank nv", Website: "bad"},
		}}
	first, err := e.svc.Import(e.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if first.CreatedCompanies != 1 || first.UpdatedCompanies != 0 || len(first.Errors) != 1 || first.Errors[0].Index != 2 {
		t.Fatalf("first: %+v", first)
	}
	c, _ := e.st.Companies().FindByNormalizedName(e.ctx, "rabobank")
	if c.Name != "Rabobank" || c.Description != "Dutch cooperative bank (legal entity)" || c.Country != "NL" || c.Sector != "Banking" ||
		len(c.Aliases) != 1 || c.Aliases[0] != "Rabobank N.V." {
		t.Fatalf("merged profile: %+v", c)
	}
	second, err := e.svc.Import(e.ctx, p)
	if err != nil || second.UpdatedCompanies != 0 || second.CreatedCompanies != 0 {
		t.Fatalf("re-import must be unchanged: %+v %v", second, err)
	}
}

func TestFeedImportReusesExistingProjectByName(t *testing.T) {
	e := newFeedEnv(t)
	existing, err := e.svc.projects.Create(e.ctx, NewProject{Name: "cre weekly"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := e.svc.Import(e.ctx, FeedPayload{Feed: "CRE Weekly", Window: FeedWindow{Start: "2026-12-01", End: "2026-12-01"}})
	if err != nil || res.ProjectID != existing.ID {
		t.Fatalf("reuse: %+v %v", res, err)
	}
}

func TestFeedImportPartialFailures(t *testing.T) {
	e := newFeedEnv(t)
	p := FeedPayload{Feed: "AI Weekly", Window: FeedWindow{Start: "2026-12-01", End: "2026-12-07"},
		Events: []FeedEvent{
			{Title: "", OccurredAt: "2026-12-01"},
			{Title: "Bad date", OccurredAt: "next tuesday"},
			{Title: "Good", OccurredAt: "2026-12-02", Companies: []FeedEventCompany{{Name: "OpenAI"}}},
			{Title: "Bad company", OccurredAt: "2026-12-02", Companies: []FeedEventCompany{{Name: " "}}},
			{Title: "Bad url", OccurredAt: "2026-12-02", SourceURL: "javascript:alert(1)"},
			{Title: strings.Repeat("t", maxFeedTitleLen+1), OccurredAt: "2026-12-02"},
		},
		Companies: []FeedCompany{{Name: ""}, {Name: "Anthropic", Website: "not a url"}, {Name: "Figure AI Inc."}},
	}
	res, err := e.svc.Import(e.ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if res.CreatedEvents != 1 || res.CreatedCompanies != 2 {
		t.Fatalf("good items still imported: %+v", res)
	}
	want := map[string]bool{"company:0": true, "company:1": true, "event:0": true, "event:1": true, "event:3": true, "event:4": true, "event:5": true}
	if len(res.Errors) != len(want) {
		t.Fatalf("errors: %+v", res.Errors)
	}
	for _, er := range res.Errors {
		if !want[fmt.Sprintf("%s:%d", er.Item, er.Index)] || er.Message == "" {
			t.Fatalf("unexpected error %+v", er)
		}
	}
}

func TestFeedImportRejectsInvalidPayload(t *testing.T) {
	e := newFeedEnv(t)
	ok := FeedWindow{Start: "2026-12-01", End: "2026-12-07"}
	cases := map[string]FeedPayload{
		"no feed":        {Window: ok},
		"long feed":      {Feed: strings.Repeat("f", 201), Window: ok},
		"bad start":      {Feed: "f", Window: FeedWindow{Start: "2026-13-01", End: "2026-12-07"}},
		"missing end":    {Feed: "f", Window: FeedWindow{Start: "2026-12-01"}},
		"end < start":    {Feed: "f", Window: FeedWindow{Start: "2026-12-07", End: "2026-12-01"}},
		"many events":    {Feed: "f", Window: ok, Events: make([]FeedEvent, MaxFeedEvents+1)},
		"many companies": {Feed: "f", Window: ok, Companies: make([]FeedCompany, MaxFeedCompanies+1)},
	}
	for name, p := range cases {
		if _, err := e.svc.Import(e.ctx, p); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDecodeFeedPayload(t *testing.T) {
	p, err := DecodeFeedPayload([]byte(`{"feed":"X","window":{"start":"2026-12-01","end":"2026-12-02"},"events":[{"title":"t","occurred_at":"2026-12-01","companies":[{"name":"A","role":"r"}]}],"extra":1}`))
	if err != nil || p.Feed != "X" || len(p.Events) != 1 || p.Events[0].Companies[0].Role != "r" {
		t.Fatalf("decode: %+v %v", p, err)
	}
	for name, raw := range map[string]string{
		"not json":        `nope`,
		"top token":       `{"feed":"X","api_key":"s3cret"}`,
		"nested password": `{"feed":"X","events":[{"title":"t","source":{"password":"x"}}]}`,
		"wrong type":      `{"feed":1}`,
	} {
		if _, err := DecodeFeedPayload([]byte(raw)); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := RejectCredentialKeys([]byte(`[{"a":{"Authorization":"x"}}]`)); err == nil {
		t.Error("credential key in array")
	}
	if err := RejectCredentialKeys([]byte(`{"title":"token economics"}`)); err != nil {
		t.Errorf("values are not keys: %v", err)
	}
}

func TestParseFeedTime(t *testing.T) {
	for in, want := range map[string]time.Time{
		"2026-12-01":                time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC),
		"2026-12-01T10:00:00Z":      time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC),
		"2026-12-01T10:00:00-02:00": time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC),
	} {
		got, err := parseFeedTime(in)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
	if _, err := parseFeedTime("01-12-2026"); err == nil {
		t.Error("bad format")
	}
}

type downProjects struct{ memory.Projects }

func (downProjects) FindByID(context.Context, string) (*domain.Project, error) {
	return nil, errors.New("db down")
}

func TestFeedImportProjectFailureAbortsImport(t *testing.T) {
	st := memory.NewStore()
	companies := NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), nil)
	svc := NewFeedImportService(companies, NewProjectService(downProjects{st.Projects()}, nil), st.Timeline(), st.EventLinks(), nil, nil)
	if _, err := svc.Import(context.Background(), samplePayload()); err == nil || errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("project failure: %v", err)
	}
}

type failingTimeline struct{ memory.Timeline }

func (failingTimeline) Save(context.Context, *domain.Event) error { return errors.New("db down") }

func TestFeedImportEventStoreFailureIsPerItem(t *testing.T) {
	st := memory.NewStore()
	companies := NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), nil)
	svc := NewFeedImportService(companies, NewProjectService(st.Projects(), nil), failingTimeline{st.Timeline()}, st.EventLinks(), nil, &propGraph{recGraph: recGraph{fail: true}})
	res, err := svc.Import(context.Background(), samplePayload())
	if err != nil {
		t.Fatal(err)
	}
	if res.CreatedEvents != 0 || len(res.Errors) != 2 || res.CreatedCompanies == 0 {
		t.Fatalf("per-item failure: %+v", res)
	}
}
