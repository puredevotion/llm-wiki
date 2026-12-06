package graph

import (
	"context"
	"path/filepath"
	"sort"
	"testing"

	lb "github.com/LadybugDB/go-ladybug"
)

func seedActivity(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	g := s.Graph()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(g.UpsertNode(ctx, "admin", "Actor", map[string]any{"name": "admin", "kind": "agent"}))
	must(g.UpsertNode(ctx, "act_r1", "Action", map[string]any{"title": "ingest", "type": "knowledge.ingested"}))
	must(g.UpsertNode(ctx, "act_r2", "Action", map[string]any{"title": "search"}))
	must(g.UpsertNode(ctx, "z1", "Zettel", map[string]any{"title": "Summary: Alpha", "lifecycle": "project"}))
	must(g.UpsertNode(ctx, "s1", "Source", map[string]any{"title": "Src", "kind": "conversation"}))
	must(g.UpsertNode(ctx, "t1", "Topic", map[string]any{"name": "Go"}))
	must(g.UpsertNode(ctx, "p1", "Project", map[string]any{"name": "Alpha"}))
	must(g.CreateRelationship(ctx, "admin", "Actor", "act_r1", "Action", "PERFORMED"))
	must(g.CreateRelationship(ctx, "act_r1", "Action", "z1", "Zettel", "ON"))
	must(g.CreateRelationship(ctx, "act_r1", "Action", "s1", "Source", "ON"))
	must(g.CreateRelationship(ctx, "act_r1", "Action", "p1", "Project", "ON"))
	must(g.CreateRelationship(ctx, "z1", "Zettel", "t1", "Topic", "RELATED_TO"))
	must(g.CreateRelationship(ctx, "admin", "Actor", "act_r2", "Action", "PERFORMED"))
}

func TestActivityGraphActionKeys(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	seedActivity(t, store)
	ag := store.Activity()
	ctx := context.Background()

	if keys, err := ag.ActionKeys(ctx, "z1", 10); err != nil || len(keys) != 1 || keys[0] != "r1" {
		t.Fatalf("direct: %v %v", keys, err)
	}
	// Connected through one hop: the action is on the zettel, the zettel is
	// related to the topic.
	if keys, err := ag.ActionKeys(ctx, "t1", 10); err != nil || len(keys) != 1 || keys[0] != "r1" {
		t.Fatalf("one hop: %v %v", keys, err)
	}
	if keys, err := ag.ActionKeys(ctx, "nobody", 10); err != nil || len(keys) != 0 {
		t.Fatalf("unknown entity: %v %v", keys, err)
	}
	if keys, _ := ag.ActionKeys(ctx, "z1", 0); len(keys) != 1 {
		t.Fatalf("default limit: %v", keys)
	}
}

func TestActivityGraphKeysAreDeduplicatedAndLimited(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	seedActivity(t, store)
	ctx := context.Background()
	g := store.Graph()
	if err := g.UpsertNode(ctx, "act_r3", "Action", map[string]any{"title": "again"}); err != nil {
		t.Fatal(err)
	}
	if err := g.CreateRelationship(ctx, "act_r3", "Action", "z1", "Zettel", "ON"); err != nil {
		t.Fatal(err)
	}
	// r3 acts on z1 directly; r1 acts on z1 and on the source (one hop from
	// z1 through DERIVED_FROM is not in the seed, but r1 is reachable twice).
	keys, err := store.Activity().ActionKeys(ctx, "z1", 10)
	if err != nil || len(keys) != 2 {
		t.Fatalf("both actions, once each: %v %v", keys, err)
	}
	if keys, _ := store.Activity().ActionKeys(ctx, "z1", 1); len(keys) != 1 {
		t.Fatalf("limit: %v", keys)
	}
	if err := store.Migrate(ctx); err != nil {
		t.Fatalf("migrate twice: %v", err)
	}
}

func TestActivityGraphReportsQueryErrors(t *testing.T) {
	// A store whose schema was never created cannot answer.
	store, err := NewStore(filepath.Join(t.TempDir(), "unmigrated"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()
	if _, err := store.Activity().ActionKeys(ctx, "z1", 10); err == nil {
		t.Error("ActionKeys on a missing schema must fail")
	}
	if _, err := store.Activity().Related(ctx, []string{"r1"}); err == nil {
		t.Error("Related on a missing schema must fail")
	}
}

func TestActivityGraphRelated(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	seedActivity(t, store)
	ctx := context.Background()
	rel, err := store.Activity().Related(ctx, []string{"r1", "r2"})
	if err != nil {
		t.Fatal(err)
	}
	got := rel["r1"]
	sort.Slice(got, func(i, j int) bool { return got[i].Kind < got[j].Kind })
	if len(got) != 3 || got[0].Kind != "project" || got[0].Name != "Alpha" || got[1].Kind != "source" || got[2].Kind != "zettel" || got[2].ID != "z1" || got[2].Name != "Summary: Alpha" {
		t.Fatalf("related: %+v", got)
	}
	if len(rel["r2"]) != 0 {
		t.Fatalf("r2 acts on nothing: %+v", rel["r2"])
	}
	if rel, err := store.Activity().Related(ctx, nil); err != nil || len(rel) != 0 {
		t.Fatalf("no keys: %v %v", rel, err)
	}
}

func TestCreateRelationshipIsIdempotent(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	seedActivity(t, store)
	ctx := context.Background()
	g := store.Graph()
	for i := 0; i < 3; i++ {
		if err := g.CreateRelationship(ctx, "act_r1", "Action", "z1", "Zettel", "ON"); err != nil {
			t.Fatal(err)
		}
	}
	conn, err := lb.OpenConnection(store.db)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	res, err := conn.Query("MATCH (a:Action {id: 'act_r1'})-[r:`ON`]->(b:Zettel {id: 'z1'}) RETURN count(r)")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Close()
	tuple, _ := res.Next()
	v, _ := tuple.GetValue(0)
	n := v.(int64)
	if n != 1 {
		t.Fatalf("re-running an edge must not duplicate it: %d", n)
	}
}

func TestUpsertEscapesQuotes(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	ctx := context.Background()
	g := store.Graph()
	if err := g.UpsertNode(ctx, "q'1", "Person", map[string]any{"name": `O'Brien \ "x"`}); err != nil {
		t.Fatalf("quotes must be escaped: %v", err)
	}
	if err := g.UpsertNode(ctx, "q'1", "Person", map[string]any{"name": "O'Brien 2"}); err != nil {
		t.Fatalf("update with quotes: %v", err)
	}
	data, _ := g.FetchGraph(ctx)
	found := false
	for _, n := range data.Nodes {
		if n.ID == "q'1" && n.Name == "O'Brien 2" {
			found = true
		}
	}
	if !found {
		t.Fatalf("node missing: %+v", data.Nodes)
	}
}

func TestFetchGraphOmitsLinksToUnlistedNodes(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	seedActivity(t, store)
	data, err := store.Graph().FetchGraph(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]bool{}
	for _, n := range data.Nodes {
		ids[n.ID] = true
	}
	for _, l := range data.Links {
		if !ids[l.Source] || !ids[l.Target] {
			t.Fatalf("dangling link %+v", l)
		}
	}
}
