package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

type fakeActivity struct {
	got domain.EventFilter
	out []*domain.Activity
	err error
}

func (f *fakeActivity) Query(_ context.Context, fl domain.EventFilter) ([]*domain.Activity, error) {
	f.got = fl
	return f.out, f.err
}

func activityHandler(t *testing.T, q *fakeActivity) (*guardEnv, http.Handler) {
	t.Helper()
	e := newGuardEnv(t)
	srv, _, _, _ := setupServer()
	srv.WithAgents(e.agents, e.gw).WithActivity(services.NewActivityService(q))
	return e, srv.Handler()
}

func TestActivityEndpointReturnsContractShape(t *testing.T) {
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	q := &fakeActivity{out: []*domain.Activity{{ID: "e1", Type: "knowledge.ingested", ActorID: "a", ActorName: "claude", SubjectKind: "zettel", SubjectID: "z1",
		OccurredAt: at, RequestID: "r1", Summary: "claude ingested X", Related: []domain.RelatedEntity{{Kind: "zettel", ID: "z1", Name: "X"}}}}}
	e, h := activityHandler(t, q)
	tok := e.token(t, "reader", domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})

	rec := serve(h, "GET", "/api/v1/activity?entity=z1&actor=a&from=2026-12-06T09:00:00Z&to=2026-12-06T11:00:00Z&limit=5", tok, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var got []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got) != 1 {
		t.Fatalf("%v %s", err, rec.Body)
	}
	for _, k := range []string{"id", "type", "actor_id", "actor_name", "subject_kind", "subject_id", "occurred_at", "request_id", "summary", "related"} {
		if _, ok := got[0][k]; !ok {
			t.Errorf("missing contract field %q in %v", k, got[0])
		}
	}
	if got[0]["occurred_at"] != "2026-12-06T10:00:00Z" {
		t.Errorf("RFC3339 time: %v", got[0]["occurred_at"])
	}
	rel := got[0]["related"].([]any)[0].(map[string]any)
	if rel["kind"] != "zettel" || rel["id"] != "z1" || rel["name"] != "X" {
		t.Errorf("related: %v", rel)
	}
	f := q.got
	if f.Entity != "z1" || f.ActorID != "a" || f.Limit != 5 || f.From == nil || !f.From.Equal(at.Add(-time.Hour)) || f.To == nil || !f.To.Equal(at.Add(time.Hour)) {
		t.Fatalf("filter: %+v", f)
	}
}

func TestActivityEndpointEmptyListIsArray(t *testing.T) {
	e, h := activityHandler(t, &fakeActivity{})
	tok := e.token(t, "reader", domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	rec := serve(h, "GET", "/api/v1/activity", tok, "")
	if rec.Code != 200 || rec.Body.String() != "[]\n" {
		t.Fatalf("%d %q", rec.Code, rec.Body)
	}
}

func TestActivityEndpointValidation(t *testing.T) {
	e, h := activityHandler(t, &fakeActivity{})
	tok := e.token(t, "reader", domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	for _, p := range []string{"?from=yesterday", "?to=nope", "?limit=abc", "?limit=-1", "?from=2026-12-06T11:00:00Z&to=2026-12-06T09:00:00Z"} {
		if rec := serve(h, "GET", "/api/v1/activity"+p, tok, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", p, rec.Code)
		}
	}
	if rec := serve(h, "POST", "/api/v1/activity", tok, ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestActivityEndpointErrorsAndGuard(t *testing.T) {
	e, h := activityHandler(t, &fakeActivity{err: errors.New("graph down")})
	tok := e.token(t, "reader", domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	if rec := serve(h, "GET", "/api/v1/activity", tok, ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("backend error: %d", rec.Code)
	}
	none := e.token(t, "none", domain.Grant{Pattern: "kb.search:read", Tier: domain.TierAllow})
	if rec := serve(h, "GET", "/api/v1/activity", none, ""); rec.Code != http.StatusForbidden {
		t.Errorf("without admin.activity:read: %d", rec.Code)
	}
	if rec := serve(h, "GET", "/api/v1/activity", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: %d", rec.Code)
	}
	// The call is audited like every other API route.
	rows, _ := e.gw.ListAudit(context.Background(), "", 50)
	found := false
	for _, r := range rows {
		if r.Capability == "admin.activity:read" && r.Decision == "allow" {
			found = true
		}
	}
	if !found {
		t.Errorf("activity call not audited: %+v", rows)
	}
}

func TestActivityEndpointUnavailableWithoutService(t *testing.T) {
	e := newGuardEnv(t)
	tok := e.token(t, "reader", domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	if rec := serve(e.h, "GET", "/api/v1/activity", tok, ""); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d", rec.Code)
	}
}
