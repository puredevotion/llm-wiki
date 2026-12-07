package services

import (
	"context"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

func TestIdentityService(t *testing.T) {
	actors := &mockActorRepo{actors: make(map[string]*domain.Actor)}
	identity := &mockIdentityRepo{teams: make(map[string]*domain.Team)}
	graph := &mockGraphRepo{nodes: make(map[string]string)}
	ops := &mockOpRepo{ops: make(map[string]*domain.Operation)}

	svc := NewIdentityService(actors, identity, graph, ops)
	ctx := context.Background()

	t.Run("Create Actor", func(t *testing.T) {
		a := &domain.Actor{DisplayName: "Alice", Kind: "person"}
		if err := svc.CreateActor(ctx, a); err != nil {
			t.Fatalf("CreateActor failed: %v", err)
		}
		if actors.actors[a.ID] == nil {
			t.Error("actor was not saved to repo")
		}
		if graph.nodes[a.ID] != "Person" {
			t.Error("actor was not saved to graph")
		}
	})

	t.Run("Upsert Team", func(t *testing.T) {
		team := &domain.Team{Name: "Core"}
		if err := svc.UpsertTeam(ctx, team); err != nil {
			t.Fatalf("UpsertTeam failed: %v", err)
		}
		if identity.teams[team.ID] == nil {
			t.Error("team was not saved to repo")
		}
		if graph.nodes[team.ID] != "Team" {
			t.Error("team was not saved to graph")
		}
	})

	t.Run("Add Member", func(t *testing.T) {
		if err := svc.AddTeamMember(ctx, "t1", "a1", "lead"); err != nil {
			t.Fatalf("AddTeamMember failed: %v", err)
		}
	})

	t.Run("Save Organization", func(t *testing.T) {
		o := &domain.Organization{Name: "Acme"}
		if err := identity.SaveOrganization(ctx, o); err != nil {
			t.Error("failed to save org")
		}
	})

	t.Run("Set Manager", func(t *testing.T) {
		if err := svc.SetManager(ctx, "a1", "a2"); err != nil {
			t.Fatalf("SetManager failed: %v", err)
		}
	})

	t.Run("Set Manager Graph Fail", func(t *testing.T) {
		graph.failRel = true
		defer func() { graph.failRel = false }()
		if err := svc.SetManager(ctx, "a1", "a2"); err == nil {
			t.Error("expected error")
		}
	})

	t.Run("Failures", func(t *testing.T) {
		actors.fail = true
		if err := svc.CreateActor(ctx, &domain.Actor{}); err == nil {
			t.Error("expected actor save fail")
		}
		actors.fail = false

		identity.fail = true
		if err := svc.UpsertTeam(ctx, &domain.Team{}); err == nil {
			t.Error("expected team save fail")
		}
		identity.fail = false
	})
}

func TestSetEmployer(t *testing.T) {
	actors := &mockActorRepo{actors: make(map[string]*domain.Actor)}
	identity := &mockIdentityRepo{teams: make(map[string]*domain.Team)}
	graph := &mockGraphRepo{nodes: make(map[string]string)}
	ops := &mockOpRepo{ops: make(map[string]*domain.Operation)}
	svc := NewIdentityService(actors, identity, graph, ops)
	ctx := context.Background()

	if err := svc.SetEmployer(ctx, "a1", "co1"); err != nil {
		t.Fatalf("SetEmployer: %v", err)
	}
	if len(graph.edges) != 1 || graph.edges[0] != "a1:Person:co1:Company:WORKS_AT" {
		t.Fatalf("edges = %v", graph.edges)
	}
	if len(ops.ops) == 0 {
		t.Error("employer link must be recorded in the sync log")
	}

	graph.failRel = true
	if err := svc.SetEmployer(ctx, "a1", "co1"); err == nil {
		t.Error("expected graph failure to surface")
	}
	graph.failRel = false
	if err := svc.SetEmployer(ctx, "", "co1"); err == nil {
		t.Error("empty actor id must be rejected")
	}

	// create_actor with a company links in one step
	a := &domain.Actor{DisplayName: "Folkert", Kind: "person", CompanyID: "co9"}
	if err := svc.CreateActor(ctx, a); err != nil {
		t.Fatal(err)
	}
	want := a.ID + ":Person:co9:Company:WORKS_AT"
	found := false
	for _, e := range graph.edges {
		if e == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("edge %q missing in %v", want, graph.edges)
	}
}
