package graph

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	lb "github.com/LadybugDB/go-ladybug"
	"llm-wiki/apps/backend/internal/repositories"
)

func queryStrings(t *testing.T, s *Store, q string) []string {
	t.Helper()
	conn, err := lb.OpenConnection(s.db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	res, err := conn.Query(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer res.Close()
	var out []string
	for res.HasNext() {
		tuple, err := res.Next()
		if err != nil {
			t.Fatal(err)
		}
		v, _ := tuple.GetValue(0)
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

func TestCompanyGraph(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	ctx := context.Background()
	repo := store.Graph()
	props, ok := repo.(repositories.GraphEdgeProps)
	if !ok {
		t.Fatal("graph repo must support edge properties")
	}
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(repo.UpsertNode(ctx, "co_rabo", "Company", map[string]any{"name": "Rabobank", "country": "NL", "sector": "Banking"}))
	must(repo.UpsertNode(ctx, "co_parent", "Company", map[string]any{"name": "Rabo Group"}))
	must(repo.UpsertNode(ctx, "evt_1", "Event", map[string]any{"title": "Rabobank buys", "kind": "news"}))
	must(repo.UpsertNode(ctx, "proj_1", "Project", map[string]any{"name": "CRE Weekly"}))
	must(repo.CreateRelationship(ctx, "co_rabo", "Company", "co_parent", "Company", "SUBSIDIARY_OF"))
	must(repo.CreateRelationship(ctx, "evt_1", "Event", "proj_1", "Project", "HAPPENED_DURING"))
	must(props.CreateRelationshipWithProps(ctx, "evt_1", "Event", "co_rabo", "Company", "INVOLVES", map[string]any{"role": "buyer"}))
	// Idempotent: the same edge again updates the property, no duplicate.
	must(props.CreateRelationshipWithProps(ctx, "evt_1", "Event", "co_rabo", "Company", "INVOLVES", map[string]any{"role": "lender"}))
	roles := queryStrings(t, store, "MATCH (:Event {id: 'evt_1'})-[r:INVOLVES]->(:Company {id: 'co_rabo'}) RETURN r.role")
	if len(roles) != 1 || roles[0] != "lender" {
		t.Fatalf("roles: %v", roles)
	}
	must(repo.UpsertNode(ctx, "act_x", "Action", map[string]any{"title": "x", "type": "company.created", "occurred_at": "now"}))
	must(repo.CreateRelationship(ctx, "act_x", "Action", "co_rabo", "Company", "ON"))

	if err := props.CreateRelationshipWithProps(ctx, "evt_1", "Event", "co_rabo", "Company", "INVOLVES", map[string]any{"bad key": "x"}); err == nil {
		t.Error("invalid property name must be refused")
	}
	if err := props.CreateRelationshipWithProps(ctx, "evt_1", "Event", "co_rabo", "Company", "BAD TYPE", nil); err == nil {
		t.Error("invalid rel type must be refused")
	}
	if err := props.CreateRelationshipWithProps(ctx, "evt_1", "Event", "co_rabo", "Company", "NOPE", nil); err == nil {
		t.Error("unknown rel table must fail")
	}

	data, err := repo.FetchGraph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	labels := map[string]string{}
	for _, n := range data.Nodes {
		labels[n.ID] = n.Label
	}
	if labels["co_rabo"] != "Company" {
		t.Fatalf("company node missing from graph: %+v", data.Nodes)
	}
	links := map[string]bool{}
	for _, l := range data.Links {
		links[l.Source+"-"+l.Type+"-"+l.Target] = true
	}
	for _, want := range []string{"co_rabo-SUBSIDIARY_OF-co_parent", "evt_1-INVOLVES-co_rabo", "evt_1-HAPPENED_DURING-proj_1"} {
		if !links[want] {
			t.Errorf("missing link %s in %v", want, links)
		}
	}

	// The activity graph names companies an action acted on.
	rel, err := store.Activity().Related(ctx, []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rel["x"] {
		if r.Kind == "company" && r.ID == "co_rabo" && r.Name == "Rabobank" {
			found = true
		}
	}
	if !found {
		t.Fatalf("company not related: %+v", rel)
	}
}

// LadybugDB allows one write transaction at a time; the store serialises its
// writes so the projector and services writing concurrently never fail with
// "Cannot start a new write transaction".
func TestConcurrentWritesDoNotConflict(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	ctx := context.Background()
	repo := store.Graph()
	props := repo.(repositories.GraphEdgeProps)
	if err := repo.UpsertNode(ctx, "evt_c", "Event", map[string]any{"title": "t"}); err != nil {
		t.Fatal(err)
	}
	const workers, per = 8, 25
	errs := make(chan error, workers*per*2)
	done := make(chan struct{})
	for w := 0; w < workers; w++ {
		go func(w int) {
			defer func() { done <- struct{}{} }()
			for i := 0; i < per; i++ {
				id := fmt.Sprintf("co_%d_%d", w, i)
				errs <- repo.UpsertNode(ctx, id, "Company", map[string]any{"name": id})
				errs <- props.CreateRelationshipWithProps(ctx, "evt_c", "Event", id, "Company", "INVOLVES", map[string]any{"role": "x"})
			}
		}(w)
	}
	for w := 0; w < workers; w++ {
		<-done
	}
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent write failed: %v", err)
		}
	}
}

// A graph created before companies existed (INVOLVES only Event->Person, ON
// without Task or Company) is upgraded in place by Migrate, which stays
// idempotent.
func TestMigrateUpgradesExistingGraph(t *testing.T) {
	path := filepath.Join(t.TempDir(), "g")
	old, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := lb.OpenConnection(old.db)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"CREATE NODE TABLE Person(id STRING, name STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Project(id STRING, name STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Zettel(id STRING, title STRING, lifecycle STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Event(id STRING, title STRING, kind STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Task(id STRING, title STRING, status STRING, PRIMARY KEY (id))",
		"CREATE NODE TABLE Action(id STRING, title STRING, type STRING, occurred_at STRING, PRIMARY KEY (id))",
		"CREATE REL TABLE INVOLVES(FROM Event TO Person)",
		"CREATE REL TABLE `ON`(FROM Action TO Zettel, FROM Action TO Project)",
		"CREATE (:Event {id: 'evt_old', title: 'old', kind: 'meeting'})",
	} {
		if err := run(conn, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	conn.Close()
	old.Close()

	s, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := s.Migrate(ctx); err != nil {
			t.Fatalf("migrate run %d: %v", i+1, err)
		}
	}
	repo := s.Graph()
	if err := repo.UpsertNode(ctx, "co_1", "Company", map[string]any{"name": "Vonovia"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.(repositories.GraphEdgeProps).CreateRelationshipWithProps(ctx, "evt_old", "Event", "co_1", "Company", "INVOLVES", map[string]any{"role": "seller"}); err != nil {
		t.Fatalf("INVOLVES Event->Company on an upgraded graph: %v", err)
	}
	if err := repo.UpsertNode(ctx, "act_1", "Action", map[string]any{"title": "t"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertNode(ctx, "task_1", "Task", map[string]any{"title": "t"}); err != nil {
		t.Fatal(err)
	}
	for _, to := range []struct{ id, label string }{{"co_1", "Company"}, {"task_1", "Task"}} {
		if err := repo.CreateRelationship(ctx, "act_1", "Action", to.id, to.label, "ON"); err != nil {
			t.Fatalf("ON Action->%s on an upgraded graph: %v", to.label, err)
		}
	}
	if got := queryStrings(t, s, "MATCH (e:Event {id: 'evt_old'}) RETURN e.title"); len(got) != 1 || got[0] != "old" {
		t.Fatalf("old data must survive: %v", got)
	}
}
