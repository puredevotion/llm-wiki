package mcp

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"llm-wiki/apps/backend/internal/services"
)

func TestIdentityToolHandler(t *testing.T) {
	agentToken := "test-token"
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	actors := &mockActorRepo{}
	identity := &mockIdentityRepo{}
	graph := &mockGraphRepo{}
	ops := &mockOpRepo{}

	idSvc := services.NewIdentityService(actors, identity, graph, ops)
	handler := identityToolHandler(logger, idSvc, agentToken)

	t.Run("Create Actor", func(t *testing.T) {
		input := IdentityInput{
			Token:  "test-token",
			Action: ActionCreateActor,
			Actor: &ActorInput{
				DisplayName: "Alice",
				Kind:        "person",
			},
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "actor_created" {
			t.Errorf("expected actor_created, got %s", output.Status)
		}
	})

	t.Run("Create Team", func(t *testing.T) {
		input := IdentityInput{
			Token:  "test-token",
			Action: ActionCreateTeam,
			Team: &TeamInput{
				Name: "Core",
			},
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "team_created" {
			t.Errorf("expected team_created, got %s", output.Status)
		}
	})

	t.Run("Add Member", func(t *testing.T) {
		input := IdentityInput{
			Token:   "test-token",
			Action:  ActionAddMember,
			TeamID:  "t1",
			ActorID: "a1",
			Role:    "lead",
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "member_added" {
			t.Errorf("expected member_added, got %s", output.Status)
		}
	})

	t.Run("Set Employer", func(t *testing.T) {
		input := IdentityInput{Token: "test-token", Action: ActionSetEmployer, ActorID: "a1", TargetID: "co1"}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "employer_set" {
			t.Errorf("expected employer_set, got %s", output.Status)
		}
	})

	t.Run("Create Actor with company", func(t *testing.T) {
		input := IdentityInput{Token: "test-token", Action: ActionCreateActor, Actor: &ActorInput{DisplayName: "Folkert", Kind: "person", CompanyID: "co1"}}
		if _, _, err := handler(context.Background(), nil, input); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})

	t.Run("Set Manager", func(t *testing.T) {
		input := IdentityInput{
			Token:    "test-token",
			Action:   ActionSetManager,
			ActorID:  "a1",
			TargetID: "a2", // Manager
		}
		_, output, err := handler(context.Background(), nil, input)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if output.Status != "manager_set" {
			t.Errorf("expected manager_set, got %s", output.Status)
		}
	})

	t.Run("Unauthorized", func(t *testing.T) {
		input := IdentityInput{Token: "bad"}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected unauthorized error")
		}
	})

	t.Run("Unsupported Action", func(t *testing.T) {
		input := IdentityInput{Token: "test-token", Action: "bad"}
		_, _, err := handler(context.Background(), nil, input)
		if err == nil {
			t.Error("expected unsupported action error")
		}
	})
}

func TestIdentityToolValidation(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	h := identityToolHandler(logger, idSvc, "tok")
	for name, in := range map[string]IdentityInput{
		"bad actor kind":          {Token: "tok", Action: ActionCreateActor, Actor: &ActorInput{Kind: "robot", DisplayName: "x"}},
		"missing actor name":      {Token: "tok", Action: ActionCreateActor, Actor: &ActorInput{Kind: "person"}},
		"missing team name":       {Token: "tok", Action: ActionCreateTeam, Team: &TeamInput{}},
		"add_member no ids":       {Token: "tok", Action: ActionAddMember},
		"set_manager no ids":      {Token: "tok", Action: ActionSetManager, ActorID: "a"},
		"set_employer no company": {Token: "tok", Action: ActionSetEmployer, ActorID: "a"},
	} {
		if _, _, err := h(context.Background(), nil, in); err == nil {
			t.Errorf("%s: expected validation error", name)
		}
	}
}
