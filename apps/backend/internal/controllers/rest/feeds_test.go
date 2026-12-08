package rest

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type feedEnv struct {
	*taskEnv
}

func newFeedEnv(t *testing.T) *feedEnv {
	t.Helper()
	base, _, _, _ := setupServerWith([]*domain.Actor{{ID: "act_ann", Kind: "person", DisplayName: "Ann"}})
	st := memory.NewStore()
	audit := &flakyAudit{Audit: st.Audit()}
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), audit)
	opts := services.WithDomainEvents(st, st.Events())
	projects := services.NewProjectService(st.Projects(), nil, opts)
	companies := services.NewCompanyService(st.Companies(), st.EventLinks(), st.Timeline(), nil, opts)
	feeds := services.NewFeedImportService(companies, projects, st.Timeline(), st.EventLinks(), nil, nil, opts)
	base.WithAgents(agents, gw).
		WithTasks(projects, services.NewTaskService(st.Tasks(), nil), services.NewOverviewService(st.Tasks(), st.Projects(), &stubActors{}, gw.CountPending)).
		WithFeeds(companies, feeds)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	return &feedEnv{&taskEnv{guardEnv: &guardEnv{h: base.Handler(), agents: agents, gw: gw, audit: audit, owner: owner}, st: st}}
}

const feedBody = `{"feed":"CRE Weekly","window":{"start":"2026-11-30","end":"2026-12-06"},
 "events":[{"title":"Rabobank finances Vonovia","occurred_at":"2026-12-01","summary":"Loan.","category":"Financing","area":"DE",
   "companies":[{"name":"Rabobank N.V.","role":"lender"},{"name":"Vonovia","role":"borrower"}],"source_url":"https://example.com/a","source_name":"FD"},
  {"title":"","occurred_at":"2026-12-02"}],
 "companies":[{"name":"Rabobank","country":"NL"},{"name":"Deutsche Wohnen SE","parent":"Vonovia SE"}]}`

func TestFeedImportRoute(t *testing.T) {
	e := newFeedEnv(t)
	rec := e.do(t, "POST", "/api/v1/feeds/import", feedBody, http.StatusOK)
	res := decode[map[string]any](t, rec)
	for _, k := range []string{"created_events", "updated_events", "unchanged_events", "created_companies", "updated_companies", "project_id", "errors"} {
		if _, ok := res[k]; !ok {
			t.Fatalf("result missing %q: %v", k, res)
		}
	}
	if res["created_events"] != 1.0 || res["created_companies"] != 3.0 {
		t.Fatalf("counts: %v", res)
	}
	errs, _ := res["errors"].([]any)
	if len(errs) != 1 || errs[0].(map[string]any)["index"] != 1.0 || errs[0].(map[string]any)["item"] != "event" {
		t.Fatalf("errors: %v", res["errors"])
	}
	again := decode[map[string]any](t, e.do(t, "POST", "/api/v1/feeds/import", feedBody, http.StatusOK))
	if again["created_events"] != 0.0 || again["unchanged_events"] != 1.0 || again["created_companies"] != 0.0 || again["updated_companies"] != 0.0 {
		t.Fatalf("second import: %v", again)
	}

	e.do(t, "POST", "/api/v1/feeds/import", `not json`, http.StatusBadRequest)
	e.do(t, "POST", "/api/v1/feeds/import", `{"feed":"","window":{"start":"2026-12-01","end":"2026-12-01"}}`, http.StatusBadRequest)
	e.do(t, "POST", "/api/v1/feeds/import", `{"feed":"x","window":{"start":"2026-12-01","end":"2026-12-01"},"token":"abc"}`, http.StatusBadRequest)
	big := `{"feed":"x","pad":"` + strings.Repeat("a", 2<<20) + `"}`
	e.do(t, "POST", "/api/v1/feeds/import", big, http.StatusRequestEntityTooLarge)
	e.do(t, "GET", "/api/v1/feeds/import", "", http.StatusNotFound)

	// Companies list, search and detail.
	list := decode[[]domain.Company](t, e.do(t, "GET", "/api/v1/companies", "", http.StatusOK))
	if len(list) != 3 {
		t.Fatalf("companies: %+v", list)
	}
	hits := decode[[]map[string]any](t, e.do(t, "GET", "/api/v1/companies?q=rabobank+n.v.&limit=5", "", http.StatusOK))
	if len(hits) != 1 || hits[0]["name"] != "Rabobank" || hits[0]["normalized_name"] != "rabobank" {
		t.Fatalf("search: %+v", hits)
	}
	if empty := e.do(t, "GET", "/api/v1/companies?q=zzz", "", http.StatusOK); strings.TrimSpace(empty.Body.String()) != "[]" {
		t.Fatalf("empty list must be []: %s", empty.Body)
	}
	vonovia := decode[[]domain.Company](t, e.do(t, "GET", "/api/v1/companies?q=vonovia", "", http.StatusOK))[0]
	prof := decode[map[string]any](t, e.do(t, "GET", "/api/v1/companies/"+vonovia.ID, "", http.StatusOK))
	subs, _ := prof["subsidiaries"].([]any)
	evs, _ := prof["events"].([]any)
	if prof["company"] == nil || prof["parent"] != nil || len(subs) != 1 || len(evs) != 1 {
		t.Fatalf("profile: %v", prof)
	}
	ev := evs[0].(map[string]any)
	if ev["kind"] != "news" || ev["metadata"].(map[string]any)["feed"] != "CRE Weekly" {
		t.Fatalf("event: %v", ev)
	}
	e.do(t, "GET", "/api/v1/companies/co_nope", "", http.StatusNotFound)

	// Project news events.
	pid := res["project_id"].(string)
	pe := decode[[]map[string]any](t, e.do(t, "GET", "/api/v1/projects/"+pid+"/events?limit=10", "", http.StatusOK))
	if len(pe) != 1 || pe[0]["kind"] != "news" {
		t.Fatalf("project events: %v", pe)
	}
	e.do(t, "GET", "/api/v1/projects/proj_nope/events", "", http.StatusNotFound)
}

func TestFeedRoutesAreGuarded(t *testing.T) {
	e := newFeedEnv(t)
	reader := e.token(t, "reader", domain.Grant{Pattern: "kb.companies:read", Tier: domain.TierAllow})
	if rec := serve(e.h, "POST", "/api/v1/feeds/import", reader, feedBody); rec.Code != http.StatusForbidden {
		t.Fatalf("import without kb.feeds:write: %d %q %s", rec.Code, reader, rec.Body)
	}
	if rec := serve(e.h, "GET", "/api/v1/companies", reader, ""); rec.Code != http.StatusOK {
		t.Fatalf("read with kb.companies:read: %d", rec.Code)
	}
	writer := e.token(t, "importer", domain.Grant{Pattern: "kb.feeds:write", Tier: domain.TierAllow})
	if rec := serve(e.h, "GET", "/api/v1/companies/x", writer, ""); rec.Code != http.StatusForbidden {
		t.Fatalf("companies without read grant: %d", rec.Code)
	}
	if rec := serve(e.h, "POST", "/api/v1/feeds/import", writer, feedBody); rec.Code != http.StatusOK {
		t.Fatalf("import with kb.feeds:write: %d %s", rec.Code, rec.Body)
	}
	if rec := serve(e.h, "POST", "/api/v1/feeds/import", "", feedBody); rec.Code != http.StatusUnauthorized {
		t.Fatalf("anonymous: %d", rec.Code)
	}
	// Every call is audited with the route capability; bodies are never stored.
	rows, err := e.gw.ListAudit(context.Background(), "", 200)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range rows {
		seen[r.Tool+" "+r.Capability+" "+r.ResultStatus] = true
		if strings.Contains(r.ArgsSummary, "Rabobank") {
			t.Fatalf("audit must not contain body content: %+v", r)
		}
	}
	for _, want := range []string{
		"POST /api/v1/feeds/import kb.feeds:write denied",
		"POST /api/v1/feeds/import kb.feeds:write ok",
		"GET /api/v1/companies kb.companies:read ok",
		"GET /api/v1/companies/{id} kb.companies:read denied",
	} {
		if !seen[want] {
			t.Errorf("missing audit row %q in %v", want, seen)
		}
	}
	// The import's domain event is attributed to the importing agent.
	acts, _ := e.st.Events().Query(context.Background(), domain.EventFilter{Limit: 100})
	found := false
	for _, a := range acts {
		if a.Type == domain.EventFeedImported && a.ActorID != "" {
			found = true
		}
	}
	if !found {
		b, _ := json.Marshal(acts)
		t.Fatalf("feed.imported not attributed: %s", b)
	}
}

func TestTimelineRoutesListOnlyLinkedHumanEvents(t *testing.T) {
	e := newFeedEnv(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	proj := &domain.Project{ID: "proj_t", Name: "AI traineeship", Status: domain.ProjectActive, CreatedAt: day, UpdatedAt: day}
	if err := e.st.Projects().Save(ctx, proj); err != nil {
		t.Fatal(err)
	}
	save := func(id, title string, md map[string]any) {
		at := day
		if err := e.st.Timeline().Save(ctx, &domain.Event{ID: id, Kind: domain.EventMeeting, Title: title, StartsAt: &at, RecordedAt: day, Metadata: md}); err != nil {
			t.Fatal(err)
		}
	}
	save("evt_s1", "Sessie 1", map[string]any{})
	save("evt_log", "admin updated task", map[string]any{"domain_event_id": "d1", "type": "task.updated"})
	l := domain.EventLink{EventID: "evt_s1", EntityID: "proj_t", OccurredAt: day}
	if err := e.st.EventLinks().LinkProject(ctx, l); err != nil {
		t.Fatal(err)
	}
	l.EntityID = "act_ann"
	if err := e.st.EventLinks().LinkActor(ctx, l); err != nil {
		t.Fatal(err)
	}

	pe := decode[[]map[string]any](t, e.do(t, "GET", "/api/v1/projects/proj_t/events", "", http.StatusOK))
	if len(pe) != 1 || pe[0]["id"] != "evt_s1" {
		t.Fatalf("project timeline must hold the session and no technical log: %v", pe)
	}
	ae := decode[[]map[string]any](t, e.do(t, "GET", "/api/v1/actors/act_ann/events?limit=5", "", http.StatusOK))
	if len(ae) != 1 || ae[0]["id"] != "evt_s1" {
		t.Fatalf("actor timeline: %v", ae)
	}
	e.do(t, "GET", "/api/v1/actors/act_nope/events", "", http.StatusNotFound)
	e.do(t, "GET", "/api/v1/actors/act_ann/events?limit=x", "", http.StatusOK)
}
