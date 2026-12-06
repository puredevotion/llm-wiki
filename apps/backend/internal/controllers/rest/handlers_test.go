package rest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

var errFail = errors.New("fail")

// fakeRepos is one configurable backing store for the read handlers.
type fakeRepos struct {
	fail    bool
	zettels []*domain.Zettel
	events  []*domain.Event
}

func (f *fakeRepos) err() error {
	if f.fail {
		return errFail
	}
	return nil
}

// zettels
func (f *fakeRepos) Save(context.Context, *domain.Zettel) error { return f.err() }
func (f *fakeRepos) FindByID(_ context.Context, id string) (*domain.Zettel, error) {
	for _, z := range f.zettels {
		if z.ID == id {
			return z, nil
		}
	}
	return nil, f.err()
}
func (f *fakeRepos) SearchZettels(context.Context, string, int) ([]*domain.Zettel, error) {
	return f.zettels, f.err()
}

type fakeEvents struct{ *fakeRepos }

func (f fakeEvents) Save(context.Context, *domain.Event) error { return f.err() }
func (f fakeEvents) FindByID(_ context.Context, id string) (*domain.Event, error) {
	for _, e := range f.events {
		if e.ID == id {
			return e, nil
		}
	}
	return nil, f.err()
}
func (f fakeEvents) Fetch(context.Context, *time.Time, *time.Time, int) ([]*domain.Event, error) {
	return f.events, f.err()
}

type fakeGraph struct {
	*mockGraphRepo
	f *fakeRepos
}

func (f fakeGraph) FetchGraph(context.Context) (*domain.GraphData, error) {
	return &domain.GraphData{}, f.f.err()
}

type fakeActors struct {
	*mockActorRepo
	f *fakeRepos
}

func (f fakeActors) List(context.Context, int) ([]*domain.Actor, error) { return nil, f.f.err() }

type fakeIdentity struct {
	*mockIdentityRepo
	f *fakeRepos
}

func (f fakeIdentity) ListTeams(context.Context, int) ([]*domain.Team, error) { return nil, f.f.err() }
func (f fakeIdentity) ListOrganizations(context.Context, int) ([]*domain.Organization, error) {
	return nil, f.f.err()
}

type failingEmbeds struct{}

func (failingEmbeds) Generate(context.Context, string) (domain.Vector, error) { return nil, errFail }
func (failingEmbeds) BatchGenerate(context.Context, []string) ([]domain.Vector, error) {
	return nil, errFail
}

func newHandlersEnv(f *fakeRepos) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	op := &mockOpRepo{ops: map[string]*domain.Operation{}}
	graph := fakeGraph{&mockGraphRepo{}, f}
	syncSvc := services.NewSyncService(op, f, &mockTopicRepo{}, &mockVectorRepo{}, fakeEvents{f}, &mockActorRepo{}, &mockIdentityRepo{}, &mockEmbeddingsClient{})
	idSvc := services.NewIdentityService(fakeActors{&mockActorRepo{}, f}, fakeIdentity{&mockIdentityRepo{}, f}, graph, op)
	searchSvc := services.NewSearchService(f, &mockVectorRepo{}, failingEmbeds{})
	timeSvc := services.NewTimelineService(fakeEvents{f}, graph, op)
	return NewServer(config.Config{AgentToken: testToken}, logger, nil, searchSvc, syncSvc, idSvc, timeSvc, services.NewGraphService(graph)).Handler()
}

func TestReadHandlers(t *testing.T) {
	f := &fakeRepos{
		zettels: []*domain.Zettel{{ID: "z1", Title: "one", Lifecycle: "permanent"}, {ID: "z2", Title: "two", Lifecycle: "fleeting"}},
		events:  []*domain.Event{{ID: "e1", Kind: "meeting"}, {ID: "e2", Kind: "task"}},
	}
	h := newHandlersEnv(f)
	get := func(path string) *testRes {
		r := serve(h, "GET", path, testToken, "")
		return &testRes{code: r.Code, body: r.Body.Bytes()}
	}

	var results []domain.SearchResult
	if r := get("/api/v1/search?q=x&limit=5&lifecycle=fleeting"); r.code != 200 || json.Unmarshal(r.body, &results) != nil || len(results) != 1 || results[0].ID != "z2" {
		t.Errorf("search lifecycle filter: %d %s", r.code, r.body)
	}
	if r := get("/api/v1/search?limit=bad"); r.code != http.StatusBadRequest {
		t.Errorf("search without q: %d", r.code)
	}
	var events []domain.Event
	if r := get("/api/v1/timeline?starts_at=2026-01-01T00:00:00Z&ends_at=2026-12-31T00:00:00Z&limit=3&kind=task"); r.code != 200 || json.Unmarshal(r.body, &events) != nil || len(events) != 1 || events[0].ID != "e2" {
		t.Errorf("timeline kind filter: %d %s", r.code, r.body)
	}
	for path, want := range map[string]int{
		"/api/v1/zettels/z1":            200,
		"/api/v1/zettels/missing":       404,
		"/api/v1/zettels/":              400,
		"/api/v1/events/e1":             200,
		"/api/v1/events/missing":        404,
		"/api/v1/events/":               400,
		"/api/v1/actors?limit=3":        200,
		"/api/v1/teams?limit=3":         200,
		"/api/v1/organizations?limit=3": 200,
		"/api/v1/graph":                 200,
	} {
		if r := get(path); r.code != want {
			t.Errorf("%s: %d want %d", path, r.code, want)
		}
	}
	for _, path := range []string{"/api/v1/search?q=x", "/api/v1/timeline", "/api/v1/actors", "/api/v1/teams", "/api/v1/organizations",
		"/api/v1/zettels/z1", "/api/v1/events/e1", "/api/v1/graph", "/api/v1/sync/changes"} {
		if r := serve(h, "POST", path, testToken, ""); r.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d", path, r.Code)
		}
	}
	if r := serve(h, "GET", "/api/v1/sync/operations", testToken, ""); r.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET sync/operations: %d", r.Code)
	}

	f.fail = true
	f.zettels, f.events = nil, nil
	for _, path := range []string{"/api/v1/search?q=x", "/api/v1/timeline", "/api/v1/actors", "/api/v1/teams", "/api/v1/organizations",
		"/api/v1/zettels/z1", "/api/v1/events/e1", "/api/v1/graph"} {
		if r := get(path); r.code != http.StatusInternalServerError {
			t.Errorf("%s with failing store: %d", path, r.code)
		}
	}
}

type testRes struct {
	code int
	body []byte
}
