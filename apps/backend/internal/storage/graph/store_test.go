package graph

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

func setupTestGraph(t *testing.T) (*Store, func()) {
	tmpDir, err := os.MkdirTemp("", "graph-test-*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	graphPath := filepath.Join(tmpDir, "test_graph")
	store, err := NewStore(graphPath)
	if err != nil {
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to create store: %v", err)
	}

	if err := store.Migrate(context.Background()); err != nil {
		store.Close()
		os.RemoveAll(tmpDir)
		t.Fatalf("failed to migrate: %v", err)
	}

	return store, func() {
		store.Close()
		os.RemoveAll(tmpDir)
	}
}

func TestGraphRepo(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()

	repo := store.Graph()
	ctx := context.Background()

	t.Run("Upsert and Update Node", func(t *testing.T) {
		id := "p1"
		// Initial Create
		if err := repo.UpsertNode(ctx, id, "Person", map[string]any{"name": "Alice"}); err != nil {
			t.Fatalf("failed to create node: %v", err)
		}

		// Update (triggers SET logic in UpsertNode)
		if err := repo.UpsertNode(ctx, id, "Person", map[string]any{"name": "Alice Updated"}); err != nil {
			t.Fatalf("failed to update node: %v", err)
		}
	})

	t.Run("Create Relationship", func(t *testing.T) {
		// Create nodes first
		repo.UpsertNode(ctx, "s1", "Source", map[string]any{"title": "Src", "kind": "kb"})
		repo.UpsertNode(ctx, "t1", "Topic", map[string]any{"name": "Topic"})

		if err := repo.CreateRelationship(ctx, "s1", "Source", "t1", "Topic", "RELATED_TO"); err != nil {
			t.Fatalf("failed to create relationship: %v", err)
		}
	})

	t.Run("Upsert Invalid Label", func(t *testing.T) {
		if err := repo.UpsertNode(ctx, "bad1", "NonExistentTable", map[string]any{"x": 1}); err == nil {
			t.Errorf("expected error for invalid label, got nil")
		}
	})

	t.Run("Upsert Invalid Property", func(t *testing.T) {
		if err := repo.UpsertNode(ctx, "p2", "Person", map[string]any{"invalid_prop": 1}); err == nil {
			t.Errorf("expected error for invalid property, got nil")
		}
	})

	t.Run("Create Relationship Error", func(t *testing.T) {
		if err := repo.CreateRelationship(ctx, "s1", "Source", "t1", "Topic", "NON_EXISTENT_REL"); err == nil {
			t.Errorf("expected error for invalid rel type, got nil")
		}
	})

	t.Run("Migrate Idempotency", func(t *testing.T) {
		if err := store.Migrate(ctx); err != nil {
			t.Errorf("expected migrate to be idempotent, got %v", err)
		}
	})
}

func TestGraphRejectsUnsafeIdentifiers(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	repo := store.Graph()
	ctx := context.Background()
	if err := repo.UpsertNode(ctx, "x", "Task) DETACH DELETE (n", nil); err == nil {
		t.Error("unsafe label accepted")
	}
	if err := repo.UpsertNode(ctx, "x", "Task", map[string]any{"title}) //": "v"}); err == nil {
		t.Error("unsafe property name accepted")
	}
	if err := repo.CreateRelationship(ctx, "a", "Task", "b", "Project", "IN_PROJECT]->(b) DELETE (a"); err == nil {
		t.Error("unsafe relationship type accepted")
	}
}

func TestTaskNodesAndEdges(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	repo := store.Graph()
	ctx := context.Background()

	// A quote in a title must not break (or inject into) the query.
	title := `Call Bob's team \ re: "plan"' }) DETACH DELETE (n`
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(repo.UpsertNode(ctx, "proj1", "Project", map[string]any{"name": "Launch"}))
	must(repo.UpsertNode(ctx, "alice", "Person", map[string]any{"name": "Alice"}))
	must(repo.UpsertNode(ctx, "task1", "Task", map[string]any{"title": title, "status": "next"}))
	must(repo.UpsertNode(ctx, "task1", "Task", map[string]any{"title": title + "!", "status": "done"}))
	must(repo.CreateRelationship(ctx, "task1", "Task", "proj1", "Project", "IN_PROJECT"))
	must(repo.CreateRelationship(ctx, "task1", "Task", "alice", "Person", "ASSIGNED_TO"))
	must(repo.CreateRelationship(ctx, "task1", "Task", "alice", "Person", "WAITING_ON"))

	data, err := repo.FetchGraph(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, n := range data.Nodes {
		if n.ID == "task1" && n.Label == "Task" && n.Name == title+"!" {
			found = true
		}
	}
	if !found {
		t.Errorf("task node with its title must be fetched: %+v", data.Nodes)
	}
	rels := map[string]bool{}
	for _, l := range data.Links {
		if l.Source == "task1" {
			rels[l.Type+"->"+l.Target] = true
		}
	}
	for _, want := range []string{"IN_PROJECT->proj1", "ASSIGNED_TO->alice", "WAITING_ON->alice"} {
		if !rels[want] {
			t.Errorf("missing edge %s in %v", want, rels)
		}
	}
}

func TestSystemConfigFromOptions(t *testing.T) {
	cfg := systemConfig(Options{BufferPoolBytes: 64 << 20, MaxThreads: 1, MaxDBBytes: 1 << 30})
	if cfg.BufferPoolSize != 64<<20 || cfg.MaxNumThreads != 1 || cfg.MaxDbSize != 1<<30 {
		t.Errorf("options not mapped: %+v", cfg)
	}
	zero := systemConfig(Options{})
	def := systemConfig(DefaultOptions())
	if zero.BufferPoolSize != def.BufferPoolSize || zero.MaxNumThreads != def.MaxNumThreads {
		t.Errorf("zero options must fall back to lean defaults: %+v vs %+v", zero, def)
	}
	if def.BufferPoolSize > 256<<20 {
		t.Errorf("default buffer pool %d too large for a 4GB host", def.BufferPoolSize)
	}
}

func linkTypes(t *testing.T, repo interface {
	FetchGraph(context.Context) (*domain.GraphData, error)
}, from, to string) []string {
	t.Helper()
	data, err := repo.FetchGraph(context.Background())
	if err != nil {
		t.Fatalf("FetchGraph: %v", err)
	}
	var types []string
	for _, l := range data.Links {
		if l.Source == from && l.Target == to {
			types = append(types, l.Type)
		}
	}
	return types
}

func TestEventMentionsProjectAndEdgeDelete(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	repo := store.Graph()
	ctx := context.Background()
	if err := repo.UpsertNode(ctx, "e1", "Event", map[string]any{"title": "Kickoff", "kind": "milestone"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertNode(ctx, "pr1", "Project", map[string]any{"name": "Replatforming"}); err != nil {
		t.Fatal(err)
	}

	// MENTIONED_IN was documented as a valid relation but had no table, so the graph refused it.
	if err := repo.CreateRelationship(ctx, "e1", "Event", "pr1", "Project", "MENTIONED_IN"); err != nil {
		t.Fatalf("MENTIONED_IN Event->Project must be accepted: %v", err)
	}
	if got := linkTypes(t, repo, "e1", "pr1"); len(got) != 1 || got[0] != "MENTIONED_IN" {
		t.Fatalf("links = %v, want [MENTIONED_IN]", got)
	}

	// A wrong HAPPENED_DURING edge next to it must be removable without touching the other one.
	if err := repo.CreateRelationship(ctx, "e1", "Event", "pr1", "Project", "HAPPENED_DURING"); err != nil {
		t.Fatal(err)
	}
	del, ok := repo.(repositories.RelationshipDeleter)
	if !ok {
		t.Fatal("graph repo must implement RelationshipDeleter")
	}
	if err := del.DeleteRelationship(ctx, "e1", "Event", "pr1", "Project", "HAPPENED_DURING"); err != nil {
		t.Fatalf("DeleteRelationship: %v", err)
	}
	if got := linkTypes(t, repo, "e1", "pr1"); len(got) != 1 || got[0] != "MENTIONED_IN" {
		t.Fatalf("after delete links = %v, want only [MENTIONED_IN]", got)
	}
	// Idempotent: deleting an edge that is not there is not an error.
	if err := del.DeleteRelationship(ctx, "e1", "Event", "pr1", "Project", "HAPPENED_DURING"); err != nil {
		t.Fatalf("second delete: %v", err)
	}
	if err := del.DeleteRelationship(ctx, "e1", "Event; DROP", "pr1", "Project", "X"); err == nil {
		t.Fatal("unsafe label must be rejected")
	}
}

func TestPersonWorksAtCompany(t *testing.T) {
	store, cleanup := setupTestGraph(t)
	defer cleanup()
	repo := store.Graph()
	ctx := context.Background()
	if err := repo.UpsertNode(ctx, "a1", "Person", map[string]any{"name": "Folkert"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertNode(ctx, "co1", "Company", map[string]any{"name": "Mogelijk"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateRelationship(ctx, "a1", "Person", "co1", "Company", "WORKS_AT"); err != nil {
		t.Fatalf("WORKS_AT Person->Company must be accepted: %v", err)
	}
	if got := linkTypes(t, repo, "a1", "co1"); len(got) != 1 || got[0] != "WORKS_AT" {
		t.Fatalf("links = %v, want [WORKS_AT]", got)
	}
}
