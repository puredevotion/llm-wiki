// Package e2e holds in-process end-to-end tests that wire the real stores
// (SQLite and LadybugDB), services, REST and MCP controllers together.
package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/controllers/rest"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/activity"
	"llm-wiki/apps/backend/internal/storage/graph"
	"llm-wiki/apps/backend/internal/storage/turso"
)

type fakeEmbeddings struct{}

func (fakeEmbeddings) Generate(context.Context, string) (domain.Vector, error) {
	return domain.Vector{0.1, 0.2}, nil
}
func (fakeEmbeddings) BatchGenerate(context.Context, []string) ([]domain.Vector, error) {
	return nil, nil
}

type bearerRT struct{ token string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.token)
	return http.DefaultTransport.RoundTrip(r)
}

type stack struct {
	srv       *httptest.Server
	agents    *services.AgentService
	projector *services.Projector
	timeline  *services.TimelineService
	sql       *turso.Store
	owner     *domain.Agent
}

func newStack(t *testing.T) *stack {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	sqlStore, err := turso.NewStore("file:" + filepath.Join(dir, "kb.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sqlStore.Close() })
	if err := sqlStore.MigrateDir(ctx, "../../migrations"); err != nil {
		t.Fatal(err)
	}
	graphStore, err := graph.NewStore(filepath.Join(dir, "graph"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { graphStore.Close() })
	if err := graphStore.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	outbox := sqlStore.Events()

	ingestion := services.NewIngestionService(sqlStore.Actors(), sqlStore.Sources(), sqlStore.Zettels(), sqlStore.Topics(),
		graphStore.Graph(), sqlStore.Operations(), sqlStore.Vectors(), fakeEmbeddings{}).WithEvents(outbox)
	timeSvc := services.NewTimelineService(sqlStore.Timeline(), graphStore.Graph(), sqlStore.Operations())
	idSvc := services.NewIdentityService(sqlStore.Actors(), sqlStore.Identity(), graphStore.Graph(), sqlStore.Operations())
	agents := services.NewAgentService(sqlStore.Agents(), "boot-token", services.WithHumanToken("owner-token"),
		services.WithActors(sqlStore.Actors()), services.WithAgentEvents(sqlStore, outbox))
	if err := agents.SyncBootstrapActors(ctx); err != nil {
		t.Fatal(err)
	}
	gateway := services.NewGatewayService(sqlStore.Approvals(), sqlStore.Audit()).WithEvents(sqlStore, outbox)
	activitySvc := services.NewActivityService(activity.New(outbox, graphStore.Activity()))
	taskEvents := services.WithDomainEvents(sqlStore, outbox)
	projectSvc := services.NewProjectService(sqlStore.Projects(), graphStore.Graph(), taskEvents)
	taskSvc := services.NewTaskService(sqlStore.Tasks(), graphStore.Graph(), taskEvents)
	overviewSvc := services.NewOverviewService(sqlStore.Tasks(), sqlStore.Projects(), sqlStore.Actors(), gateway.CountPending)
	searchSvc := services.NewSearchService(sqlStore.Zettels(), sqlStore.Vectors(), nil).WithIndex(sqlStore.SearchIndex())
	companySvc := services.NewCompanyService(sqlStore.Companies(), sqlStore.EventLinks(), sqlStore.Timeline(), graphStore.Graph(), taskEvents)
	feedSvc := services.NewFeedImportService(companySvc, projectSvc, sqlStore.Timeline(), sqlStore.EventLinks(), sqlStore.Operations(), graphStore.Graph(), taskEvents)
	server := rest.NewServer(config.Config{AgentToken: "boot-token"}, logger, ingestion, searchSvc, nil, idSvc, timeSvc, services.NewGraphService(graphStore.Graph())).
		WithAgents(agents, gateway).WithActivity(activitySvc).WithTasks(projectSvc, taskSvc, overviewSvc).WithFeeds(companySvc, feedSvc)
	srv := httptest.NewServer(server.Handler())
	t.Cleanup(srv.Close)
	owner, err := agents.Authenticate(ctx, "owner-token")
	if err != nil || owner == nil {
		t.Fatalf("owner: %v %v", owner, err)
	}
	projector := services.NewProjector(outbox, timeSvc, graphStore.Graph(), agents.Lookup, logger).WithActors(sqlStore.Actors())
	return &stack{srv: srv, agents: agents, projector: projector, timeline: timeSvc, sql: sqlStore, owner: owner}
}

func (s *stack) newAgent(t *testing.T, name string, grants ...domain.Grant) (*domain.Agent, string) {
	t.Helper()
	a, tok, err := s.agents.Create(context.Background(), s.owner, services.NewAgent{Name: name, Grants: grants})
	if err != nil {
		t.Fatal(err)
	}
	return a, tok
}

func (s *stack) mcp(t *testing.T, token string) *mcpsdk.ClientSession {
	t.Helper()
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "e2e", Version: "1"}, nil).Connect(context.Background(),
		&mcpsdk.StreamableClientTransport{Endpoint: s.srv.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{token}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func (s *stack) rest(t *testing.T, method, path, token, body string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, s.srv.URL+path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// drain runs the projector until the outbox is empty and fails on errors.
func (s *stack) drain(t *testing.T) {
	t.Helper()
	for i := 0; i < 20; i++ {
		n, failed := s.projector.RunOnce(context.Background())
		if failed != 0 {
			t.Fatalf("projector failures: %d", failed)
		}
		if n == 0 {
			return
		}
	}
	t.Fatal("projector did not drain")
}

type activityRow struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	ActorID     string `json:"actor_id"`
	ActorName   string `json:"actor_name"`
	SubjectKind string `json:"subject_kind"`
	SubjectID   string `json:"subject_id"`
	OccurredAt  string `json:"occurred_at"`
	RequestID   string `json:"request_id"`
	Summary     string `json:"summary"`
	Related     []struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"related"`
}

func (s *stack) activity(t *testing.T, token, query string) []activityRow {
	t.Helper()
	code, body := s.rest(t, "GET", "/api/v1/activity"+query, token, "")
	if code != http.StatusOK {
		t.Fatalf("activity %s: %d %s", query, code, body)
	}
	var rows []activityRow
	if err := json.Unmarshal(body, &rows); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return rows
}

func (r activityRow) relates(kind, id string) bool {
	for _, x := range r.Related {
		if x.Kind == kind && x.ID == id {
			return true
		}
	}
	return false
}

var ingestArgs = map[string]any{
	"project": "Alpha", "participants": []string{"Alice"}, "topics": []string{"Go"},
	"timestamp": "2026-12-06T10:00:00Z", "summary": "We chose Go for the backend.", "conclusions": []string{"Use Go"},
}

func callTool(t *testing.T, cs *mcpsdk.ClientSession, tool string, args map[string]any) *mcpsdk.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{Name: tool, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return res
}

// An agent ingests a note, the projector runs, and the activity query answers
// who did what, when, connected to the zettel (and to its project and topic).
func TestAgentIngestsNoteThenActivityAnswersWhoWhatWhen(t *testing.T) {
	s := newStack(t)
	agent, token := s.newAgent(t, "claude",
		domain.Grant{Pattern: "kb.ingest:write", Tier: domain.TierAllow},
		domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow},
		domain.Grant{Pattern: "kb.timeline:read", Tier: domain.TierAllow})

	before := time.Now().UTC().Add(-time.Second)
	res := callTool(t, s.mcp(t, token), "kb.ingest_summary", ingestArgs)
	if res.IsError {
		t.Fatalf("ingest: %v", res.Content)
	}
	var out struct {
		ZettelID string `json:"zettel_id"`
		SourceID string `json:"source_id"`
	}
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	if out.ZettelID == "" {
		t.Fatalf("no zettel id: %s", b)
	}
	s.drain(t)

	rows := s.activity(t, token, "?entity="+out.ZettelID)
	var ingested *activityRow
	for i := range rows {
		if rows[i].Type == domain.EventKnowledgeIngested {
			ingested = &rows[i]
		}
	}
	if ingested == nil {
		t.Fatalf("no ingestion activity for the zettel: %+v", rows)
	}
	if ingested.ActorID != agent.ID || ingested.ActorName != "claude" || ingested.SubjectID != out.ZettelID || ingested.SubjectKind != "zettel" {
		t.Fatalf("who/what: %+v", ingested)
	}
	at, err := time.Parse(time.RFC3339, ingested.OccurredAt)
	if err != nil || at.Before(before) || at.After(time.Now().Add(time.Second)) {
		t.Fatalf("when: %q %v", ingested.OccurredAt, err)
	}
	if !ingested.relates("zettel", out.ZettelID) || !ingested.relates("source", out.SourceID) || !ingested.relates("project", "prj_Alpha") {
		t.Fatalf("connected to whom: %+v", ingested.Related)
	}
	for _, r := range ingested.Related {
		if r.ID == out.ZettelID && !strings.HasPrefix(r.Name, "Summary: Alpha") {
			t.Errorf("related zettel carries its title: %+v", r)
		}
	}
	if ingested.RequestID == "" || !strings.Contains(ingested.Summary, "claude") {
		t.Fatalf("request id / summary: %+v", ingested)
	}

	// The tool call itself is in the activity of the same request, linked to
	// the same action node.
	byRequest := 0
	for _, r := range s.activity(t, token, "?actor="+agent.ID) {
		if r.RequestID == ingested.RequestID {
			byRequest++
		}
	}
	if byRequest < 2 {
		t.Fatalf("the tool call and the ingestion share a request id: %d", byRequest)
	}

	// "Connected to" follows the graph: the project and the topic reach the
	// ingestion through the zettel and its source.
	if rows := s.activity(t, token, "?entity=prj_Alpha"); len(rows) == 0 || !anyType(rows, domain.EventKnowledgeIngested) {
		t.Fatalf("project: %+v", rows)
	}

	// Time range and actor filters.
	from := before.Format(time.RFC3339)
	to := time.Now().UTC().Add(time.Minute).Format(time.RFC3339)
	if rows := s.activity(t, token, "?actor="+agent.ID+"&from="+from+"&to="+to); !anyType(rows, domain.EventKnowledgeIngested) {
		t.Fatalf("range: %+v", rows)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	if rows := s.activity(t, token, "?from="+old+"&to="+old); len(rows) != 0 {
		t.Fatalf("empty range: %+v", rows)
	}

	// The timeline got log entries created by the agent.
	events, err := s.timeline.FetchTimeline(context.Background(), nil, nil, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range events {
		if e.CreatedBy == agent.ID && e.Kind == domain.EventLog && e.Metadata["request_id"] == ingested.RequestID {
			found = true
		}
	}
	if !found {
		t.Fatalf("timeline entries: %+v", events)
	}

	// Re-projecting an already projected event changes nothing (idempotent).
	pending, _ := s.sql.Events().Query(context.Background(), domain.EventFilter{Entity: out.ZettelID})
	if len(pending) == 0 {
		t.Fatal("no events to re-project")
	}
	nodesBefore := len(s.activity(t, token, "?limit=500"))
	if err := s.reproject(ingested.ID); err != nil {
		t.Fatal(err)
	}
	s.drain(t)
	if after := len(s.activity(t, token, "?limit=500")); after != nodesBefore {
		t.Fatalf("activity grew on re-run: %d -> %d", nodesBefore, after)
	}
	events2, _ := s.timeline.FetchTimeline(context.Background(), nil, nil, 500)
	if len(events2) != len(events) {
		t.Fatalf("timeline grew on re-run: %d -> %d", len(events), len(events2))
	}
}

func (s *stack) reproject(eventID string) error {
	row, err := s.sql.Events().Get(context.Background(), eventID)
	if err != nil || row == nil {
		return fmt.Errorf("event %s: %v", eventID, err)
	}
	return s.projector.Project(context.Background(), row.Event)
}

func anyType(rows []activityRow, typ string) bool {
	for _, r := range rows {
		if r.Type == typ {
			return true
		}
	}
	return false
}

// A parked call, its human decision and its execution are all attributed:
// the requester performed it, the human decided it, and what it ingested is
// connected to the same action.
func TestApprovalFlowIsAttributedAcrossGraphAndTimeline(t *testing.T) {
	s := newStack(t)
	agent, token := s.newAgent(t, "claude",
		domain.Grant{Pattern: "kb.ingest:write", Tier: domain.TierApprove},
		domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	res := callTool(t, s.mcp(t, token), "kb.ingest_summary", ingestArgs)
	if res.IsError || !strings.Contains(fmt.Sprint(res.StructuredContent), "pending_approval") {
		t.Fatalf("expected a parked call: %v %v", res.Content, res.StructuredContent)
	}
	code, body := s.rest(t, "GET", "/api/v1/approvals?status=pending", "owner-token", "")
	var pending []domain.Approval
	_ = json.Unmarshal(body, &pending)
	if code != 200 || len(pending) != 1 {
		t.Fatalf("pending approvals: %d %s", code, body)
	}
	if code, body := s.rest(t, "POST", "/api/v1/approvals/"+pending[0].ID+"/decision", "owner-token", `{"decision":"approve"}`); code != 200 {
		t.Fatalf("decide: %d %s", code, body)
	}
	s.drain(t)

	rows := s.activity(t, token, "?entity="+pending[0].ID)
	types := map[string]activityRow{}
	for _, r := range rows {
		types[r.Type] = r
	}
	for _, typ := range []string{domain.EventApprovalRequested, domain.EventApprovalDecided, domain.EventApprovalExecuted} {
		if _, ok := types[typ]; !ok {
			t.Fatalf("missing %s in %+v", typ, rows)
		}
	}
	if types[domain.EventApprovalRequested].ActorID != agent.ID || types[domain.EventApprovalDecided].ActorID != "owner" || types[domain.EventApprovalDecided].ActorName != "owner" {
		t.Fatalf("who: %+v", types)
	}
	// What the approved call ingested is attributed to the requester and
	// connected to the approval's execution.
	all := s.activity(t, token, "?actor="+agent.ID)
	ing := activityRow{}
	for _, r := range all {
		if r.Type == domain.EventKnowledgeIngested {
			ing = r
		}
	}
	if ing.ID == "" || ing.RequestID != "exec_"+pending[0].ID || ing.ActorID != agent.ID {
		t.Fatalf("approved ingestion must be attributed to the requester: %+v", all)
	}
	if rows := s.activity(t, token, "?entity="+ing.SubjectID); !anyType(rows, domain.EventKnowledgeIngested) {
		t.Fatalf("zettel activity: %+v", rows)
	}
}

// Creating and revoking an agent leaves actors and events behind.
func TestAgentLifecycleIsLinkedToActors(t *testing.T) {
	s := newStack(t)
	agent, token := s.newAgent(t, "worker", domain.Grant{Pattern: "admin.activity:read", Tier: domain.TierAllow})
	if err := s.agents.Revoke(context.Background(), s.owner, agent.ID); err != nil {
		t.Fatal(err)
	}
	s.drain(t)
	actors, _ := s.sql.Actors().List(context.Background(), 100)
	names := map[string]string{}
	for _, a := range actors {
		names[a.ID] = a.Kind
	}
	if names[agent.ID] != "agent" || names["admin"] != "agent" || names["owner"] != "person" {
		t.Fatalf("actor links: %+v", names)
	}
	// The revoked token no longer works, so read activity as the owner.
	_ = token
	rows := s.activity(t, "owner-token", "?entity="+agent.ID)
	if !anyType(rows, domain.EventAgentCreated) || !anyType(rows, domain.EventAgentRevoked) {
		t.Fatalf("lifecycle activity: %+v", rows)
	}
}
