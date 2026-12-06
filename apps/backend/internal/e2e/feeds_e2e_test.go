package e2e

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

const e2eFeed = `{"feed":"CRE Weekly","window":{"start":"2026-11-30","end":"2026-12-06"},
 "events":[
  {"title":"Rabobank finances Vonovia portfolio","occurred_at":"2026-12-01","summary":"EUR 500m green loan to Vonovia.","category":"Financing","area":"DE",
   "companies":[{"name":"Rabobank N.V.","role":"lender"},{"name":"Vonovia","role":"borrower"}],"source_url":"https://example.com/1","source_name":"FD"},
  {"title":"Deutsche Wohnen sells Berlin blocks","occurred_at":"2026-12-03T10:00:00Z","summary":"2,000 units.",
   "companies":[{"name":"Deutsche Wohnen SE","role":"seller"}],"external_id":"fd-42"}],
 "companies":[{"name":"Rabobank","country":"NL","sector":"Banking"},{"name":"Vonovia SE","country":"DE"},
  {"name":"Deutsche Wohnen","country":"DE","parent":"Vonovia SE"}]}`

// An agent imports a feed over REST twice against real SQLite + LadybugDB;
// the second run creates nothing, companies have profiles with their events,
// search finds the company, and activity says who imported what.
func TestFeedImportEndToEnd(t *testing.T) {
	s := newStack(t)
	_, token := s.newAgent(t, "news-cron",
		domain.Grant{Pattern: "kb.feeds:write", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.companies:read", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.timeline:read", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.search:read", Tier: domain.TierAllow},
		domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	var first, second map[string]any
	for i, dst := range []*map[string]any{&first, &second} {
		code, body := s.rest(t, "POST", "/api/v1/feeds/import", token, e2eFeed)
		if code != http.StatusOK {
			t.Fatalf("import %d: %d %s", i+1, code, body)
		}
		_ = json.Unmarshal(body, dst)
	}
	if first["created_events"] != 2.0 || first["created_companies"] != 3.0 {
		t.Fatalf("first: %v", first)
	}
	if second["created_events"] != 0.0 || second["updated_events"] != 0.0 || second["unchanged_events"] != 2.0 ||
		second["created_companies"] != 0.0 || second["updated_companies"] != 0.0 {
		t.Fatalf("second import must change nothing: %v", second)
	}
	s.drain(t)

	code, body := s.rest(t, "GET", "/api/v1/companies?q=vonovia", token, "")
	var cos []domain.Company
	if code != http.StatusOK || json.Unmarshal(body, &cos) != nil || len(cos) != 1 {
		t.Fatalf("companies: %d %s", code, body)
	}
	code, body = s.rest(t, "GET", "/api/v1/companies/"+cos[0].ID, token, "")
	var prof struct {
		Company      domain.Company   `json:"company"`
		Subsidiaries []domain.Company `json:"subsidiaries"`
		Events       []domain.Event   `json:"events"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &prof) != nil || len(prof.Subsidiaries) != 1 || len(prof.Events) != 1 || prof.Events[0].Kind != domain.EventNews {
		t.Fatalf("profile: %d %s", code, body)
	}
	code, body = s.rest(t, "GET", "/api/v1/projects/"+first["project_id"].(string)+"/events", token, "")
	var pe []domain.Event
	if code != http.StatusOK || json.Unmarshal(body, &pe) != nil || len(pe) != 2 || pe[0].Title != "Deutsche Wohnen sells Berlin blocks" {
		t.Fatalf("project events newest first: %d %s", code, body)
	}
	code, body = s.rest(t, "GET", "/api/v1/search?q=rabobank", token, "")
	if code != http.StatusOK || !strings.Contains(string(body), `"kind":"company"`) || !strings.Contains(string(body), `"kind":"event"`) {
		t.Fatalf("search: %d %s", code, body)
	}

	// Timeline: the news events once each, plus one log entry per import, no
	// company.* noise.
	events, err := s.timeline.FetchTimeline(t.Context(), nil, nil, 200)
	if err != nil {
		t.Fatal(err)
	}
	news, imports := 0, 0
	for _, e := range events {
		switch {
		case e.Kind == domain.EventNews:
			news++
		case strings.Contains(e.Title, "imported feed"):
			imports++
		case strings.Contains(e.Title, "company"):
			t.Fatalf("company events must not reach the timeline: %+v", e)
		}
	}
	if news != 2 || imports != 2 {
		t.Fatalf("timeline news=%d imports=%d", news, imports)
	}

	rows := s.activity(t, token, "?entity="+first["project_id"].(string))
	found := false
	for _, r := range rows {
		if r.Type == domain.EventFeedImported && r.ActorName == "news-cron" && strings.Contains(r.Summary, `imported feed "CRE Weekly"`) {
			found = true
		}
	}
	if !found {
		t.Fatalf("activity lacks who imported what: %+v", rows)
	}
	rows = s.activity(t, token, "?entity="+cos[0].ID)
	if !anyType(rows, domain.EventCompanyCreated) {
		t.Fatalf("company activity: %+v", rows)
	}
}
