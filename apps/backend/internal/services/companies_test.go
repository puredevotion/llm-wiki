package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/storage/memory"
)

// propGraph records edges with their properties.
type propGraph struct {
	recGraph
	edgeProps map[string]map[string]any
}

func (g *propGraph) CreateRelationshipWithProps(_ context.Context, from, fromLabel, to, toLabel, rel string, props map[string]any) error {
	if g.fail {
		return fmt.Errorf("graph down")
	}
	key := fmt.Sprintf("%s:%s-%s->%s:%s", fromLabel, from, rel, toLabel, to)
	g.edges = append(g.edges, key)
	if g.edgeProps == nil {
		g.edgeProps = map[string]map[string]any{}
	}
	g.edgeProps[key] = props
	return nil
}

var _ repositories.GraphEdgeProps = (*propGraph)(nil)

type companyEnv struct {
	st    *memory.Store
	graph *propGraph
	svc   *CompanyService
	ctx   context.Context
}

func newCompanyEnv(t *testing.T) *companyEnv {
	t.Helper()
	st := memory.NewStore()
	g := &propGraph{}
	return &companyEnv{st: st, graph: g,
		svc: NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), g,
			WithDomainEvents(st, st.Events()), withClock(func() time.Time { return taskNow })),
		ctx: WithCall(context.Background(), CallInfo{AgentID: "agent-1", RequestID: "req-1"})}
}

func (e *companyEnv) eventTypes(t *testing.T) []string {
	t.Helper()
	pending, err := e.st.Events().Pending(context.Background(), 1000, 10)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, ev := range pending {
		out = append(out, ev.Type+":"+ev.SubjectID)
	}
	return out
}

func TestCompanyServiceUpsertDedupesAndEmits(t *testing.T) {
	e := newCompanyEnv(t)
	c, changes, err := e.svc.Upsert(e.ctx, CompanyInput{Name: "Rabobank N.V.", Country: "NL", Website: "https://rabobank.com"})
	if err != nil {
		t.Fatal(err)
	}
	if c.ID != domain.CompanyID("rabobank") || c.Name != "Rabobank N.V." || c.NormalizedName != "rabobank" || !c.CreatedAt.Equal(taskNow) {
		t.Fatalf("created: %+v", c)
	}
	if len(changes) != 1 || changes[0].Outcome != repositories.UpsertCreated || changes[0].ID != c.ID {
		t.Fatalf("changes: %+v", changes)
	}
	again, changes, err := e.svc.Upsert(e.ctx, CompanyInput{Name: "Rabobank", Sector: "Banking"})
	if err != nil || again.ID != c.ID || again.Sector != "Banking" || again.Country != "NL" || changes[0].Outcome != repositories.UpsertUpdated {
		t.Fatalf("merge: %+v %+v %v", again, changes, err)
	}
	if len(again.Aliases) != 1 || again.Aliases[0] != "Rabobank" {
		t.Fatalf("alias: %v", again.Aliases)
	}
	_, changes, _ = e.svc.Upsert(e.ctx, CompanyInput{Name: "rabobank"})
	if changes[0].Outcome != repositories.UpsertUnchanged {
		t.Fatalf("unchanged: %+v", changes)
	}
	got := e.eventTypes(t)
	want := []string{domain.EventCompanyCreated + ":" + c.ID, domain.EventCompanyUpdated + ":" + c.ID}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("events: %v want %v (no event when unchanged)", got, want)
	}
	pending, _ := e.st.Events().Pending(context.Background(), 10, 10)
	if pending[0].ActorID != "agent-1" || pending[0].RequestID != "req-1" || pending[0].SubjectKind != "company" || pending[0].PayloadString("name") != "Rabobank N.V." {
		t.Fatalf("event attribution: %+v", pending[0])
	}
	if e.graph.nodes[c.ID] != "Company" || e.graph.props[c.ID]["name"] != "Rabobank N.V." {
		t.Fatalf("graph node: %v %v", e.graph.nodes, e.graph.props)
	}
}

func TestCompanyServiceParentByName(t *testing.T) {
	e := newCompanyEnv(t)
	child, changes, err := e.svc.Upsert(e.ctx, CompanyInput{Name: "Deutsche Wohnen SE", Parent: "Vonovia SE"})
	if err != nil {
		t.Fatal(err)
	}
	parent, _ := e.st.Companies().FindByNormalizedName(e.ctx, "vonovia")
	if parent == nil || child.ParentID != parent.ID {
		t.Fatalf("parent: %+v child %+v", parent, child)
	}
	if len(changes) != 2 || changes[0].ID != parent.ID || changes[0].Outcome != repositories.UpsertCreated || changes[1].ID != child.ID {
		t.Fatalf("changes: %+v", changes)
	}
	edge := fmt.Sprintf("Company:%s-SUBSIDIARY_OF->Company:%s", child.ID, parent.ID)
	found := false
	for _, x := range e.graph.edges {
		found = found || x == edge
	}
	if !found {
		t.Fatalf("subsidiary edge missing: %v", e.graph.edges)
	}
	// A company is never its own parent.
	self, _, err := e.svc.Upsert(e.ctx, CompanyInput{Name: "Vonovia", Parent: "Vonovia SE"})
	if err != nil || self.ParentID != "" {
		t.Fatalf("self parent: %+v %v", self, err)
	}
	// Explicit parent id must exist.
	if _, _, err := e.svc.Upsert(e.ctx, CompanyInput{Name: "X", ParentID: "co_nope"}); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown parent id: %v", err)
	}
	if _, _, err := e.svc.Upsert(e.ctx, CompanyInput{Name: "Buwog", ParentID: parent.ID}); err != nil {
		t.Fatal(err)
	}

	prof, err := e.svc.Get(e.ctx, parent.ID, 0)
	if err != nil || prof.Company.ID != parent.ID || prof.Parent != nil || len(prof.Subsidiaries) != 2 {
		t.Fatalf("profile: %+v %v", prof, err)
	}
	cp, err := e.svc.Get(e.ctx, "Deutsche Wohnen", 0)
	if err != nil || cp.Company.ID != child.ID || cp.Parent == nil || cp.Parent.ID != parent.ID || cp.Events == nil || cp.Subsidiaries == nil {
		t.Fatalf("lookup by name: %+v %v", cp, err)
	}
	if _, err := e.svc.Get(e.ctx, "nobody", 0); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
	if _, err := e.svc.Get(e.ctx, " ", 0); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("empty: %v", err)
	}
}

func TestCompanyServiceValidationAndList(t *testing.T) {
	e := newCompanyEnv(t)
	for _, in := range []CompanyInput{{Name: ""}, {Name: "x", Website: "ftp://x"}, {Name: "x", Parent: strings.Repeat("p", 300)}} {
		if _, _, err := e.svc.Upsert(e.ctx, in); !errors.Is(err, domain.ErrInvalidInput) {
			t.Errorf("%+v: %v", in, err)
		}
	}
	for _, n := range []string{"Vonovia SE", "Rabobank", "Segro plc"} {
		if _, _, err := e.svc.Upsert(e.ctx, CompanyInput{Name: n}); err != nil {
			t.Fatal(err)
		}
	}
	all, err := e.svc.List(e.ctx, "", 0)
	if err != nil || len(all) != 3 || all[0].Name != "Rabobank" {
		t.Fatalf("list: %+v %v", all, err)
	}
	if hit, _ := e.svc.List(e.ctx, "segro", 1); len(hit) != 1 || hit[0].Name != "Segro plc" {
		t.Fatalf("query: %+v", hit)
	}
	if empty, _ := e.svc.List(e.ctx, "zzz", 5); empty == nil || len(empty) != 0 {
		t.Fatalf("empty list must be non-nil: %#v", empty)
	}
}

func TestCompanyServiceEventsNewestFirst(t *testing.T) {
	e := newCompanyEnv(t)
	c, _, _ := e.svc.Upsert(e.ctx, CompanyInput{Name: "Rabobank"})
	for i, id := range []string{"evt_1", "evt_2"} {
		at := taskNow.Add(time.Duration(i) * time.Hour)
		_ = e.st.Timeline().Save(e.ctx, &domain.Event{ID: id, Kind: domain.EventNews, Title: id, OccurredAt: &at})
		if err := e.st.EventLinks().LinkCompany(e.ctx, domain.EventLink{EventID: id, EntityID: c.ID, OccurredAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	prof, err := e.svc.Get(e.ctx, c.ID, 1)
	if err != nil || len(prof.Events) != 1 || prof.Events[0].ID != "evt_2" {
		t.Fatalf("events: %+v %v", prof, err)
	}
}

func TestCompanyServiceRollsBackWhenOutboxFails(t *testing.T) {
	st := memory.NewStore()
	svc := NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), nil, WithDomainEvents(st, downOutbox{st.Events()}))
	if _, _, err := svc.Upsert(context.Background(), CompanyInput{Name: "Rabobank"}); err == nil {
		t.Fatal("outbox failure must fail the write")
	}
	if c, _ := st.Companies().FindByNormalizedName(context.Background(), "rabobank"); c != nil {
		t.Fatal("company must be rolled back")
	}
}

func TestCompanyServiceGraphFailureIsBestEffort(t *testing.T) {
	st := memory.NewStore()
	g := &propGraph{recGraph: recGraph{fail: true}}
	svc := NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), g)
	if _, _, err := svc.Upsert(context.Background(), CompanyInput{Name: "A", Parent: "B"}); err != nil {
		t.Fatalf("graph failure must not fail the write: %v", err)
	}
}

type failingCompanies struct{ memory.Companies }

func (failingCompanies) Upsert(context.Context, *domain.Company) (*domain.Company, repositories.UpsertOutcome, error) {
	return nil, "", errors.New("db down")
}
func (failingCompanies) FindByID(context.Context, string) (*domain.Company, error) {
	return nil, errors.New("db down")
}
func (failingCompanies) List(context.Context, repositories.CompanyFilter) ([]*domain.Company, error) {
	return nil, errors.New("db down")
}

func TestCompanyServiceStoreErrorsSurface(t *testing.T) {
	st := memory.NewStore()
	svc := NewCompanyService(failingCompanies{st.Companies()}, st.EventLinks(), st.Timeline(), nil)
	ctx := context.Background()
	if _, _, err := svc.Upsert(ctx, CompanyInput{Name: "A"}); err == nil {
		t.Error("upsert")
	}
	if _, _, err := svc.Upsert(ctx, CompanyInput{Name: "A", Parent: "B"}); err == nil {
		t.Error("upsert parent")
	}
	if _, err := svc.Get(ctx, "co_x", 0); err == nil {
		t.Error("get")
	}
	if _, err := svc.List(ctx, "", 0); err == nil {
		t.Error("list")
	}
}
