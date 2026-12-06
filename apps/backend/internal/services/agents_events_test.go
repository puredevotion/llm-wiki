package services

import (
	"context"
	"errors"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type memActors struct {
	saved map[string]*domain.Actor
	fail  bool
}

func (m *memActors) FindByName(context.Context, string) (*domain.Actor, error) { return nil, nil }
func (m *memActors) List(context.Context, int) ([]*domain.Actor, error)        { return nil, nil }
func (m *memActors) Save(_ context.Context, a *domain.Actor) error {
	if m.fail {
		return errors.New("actors down")
	}
	if m.saved == nil {
		m.saved = map[string]*domain.Actor{}
	}
	m.saved[a.ID] = a
	return nil
}

func newEventAgents(t *testing.T) (*AgentService, *memory.Store, *memActors) {
	st := memory.NewStore()
	actors := &memActors{}
	svc := NewAgentService(st.Agents(), "boot", WithHumanToken("owner-token"), WithActors(actors), WithAgentEvents(st, st.Events()))
	return svc, st, actors
}

var owner = &domain.Agent{ID: HumanBootstrapID, Name: "owner", Kind: domain.AgentHuman, Status: domain.AgentActive,
	Grants: []domain.Grant{{Pattern: "kb.*", Tier: domain.TierAllow}, {Pattern: "admin.agents:manage", Tier: domain.TierAllow}}}

func TestCreateSavesActorAndEmitsEvent(t *testing.T) {
	svc, st, actors := newEventAgents(t)
	a, _, err := svc.Create(context.Background(), owner, NewAgent{Name: "claude", Grants: []domain.Grant{{Pattern: "kb.search:read", Tier: domain.TierAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	act := actors.saved[a.ID]
	if act == nil || act.Kind != "agent" || act.DisplayName != "claude" {
		t.Fatalf("actor link: %+v", act)
	}
	evs := eventsOf(t, st, domain.EventAgentCreated)
	if len(evs) != 1 || evs[0].ActorID != "owner" || evs[0].SubjectID != a.ID || evs[0].SubjectKind != "agent" || evs[0].PayloadString("name") != "claude" {
		t.Fatalf("event: %+v", evs)
	}
}

func TestCreateHumanKindIsPersonActor(t *testing.T) {
	svc, _, actors := newEventAgents(t)
	a, _, err := svc.Create(context.Background(), owner, NewAgent{Name: "partner", Kind: domain.AgentHuman})
	if err != nil {
		t.Fatal(err)
	}
	if actors.saved[a.ID].Kind != "person" {
		t.Fatalf("human agents are person actors: %+v", actors.saved[a.ID])
	}
}

func TestCreateRollsBackWhenActorSaveFails(t *testing.T) {
	svc, st, actors := newEventAgents(t)
	actors.fail = true
	if _, _, err := svc.Create(context.Background(), owner, NewAgent{Name: "claude"}); err == nil {
		t.Fatal("expected error")
	}
	if l, _ := st.Agents().List(context.Background()); len(l) != 0 {
		t.Fatalf("agent persisted without its actor: %+v", l)
	}
	if len(eventsOf(t, st, "")) != 0 {
		t.Fatal("event persisted for a failed create")
	}
}

func TestRevokeEmitsEvent(t *testing.T) {
	svc, st, _ := newEventAgents(t)
	a, _, _ := svc.Create(context.Background(), owner, NewAgent{Name: "claude"})
	if err := svc.Revoke(context.Background(), owner, a.ID); err != nil {
		t.Fatal(err)
	}
	evs := eventsOf(t, st, domain.EventAgentRevoked)
	if len(evs) != 1 || evs[0].ActorID != "owner" || evs[0].SubjectID != a.ID {
		t.Fatalf("event: %+v", evs)
	}
	if err := svc.Revoke(context.Background(), owner, "missing"); !errors.Is(err, ErrAgentNotFound) {
		t.Fatal(err)
	}
	if len(eventsOf(t, st, domain.EventAgentRevoked)) != 1 {
		t.Fatal("a failed revoke must not emit")
	}
}

func TestSyncBootstrapActors(t *testing.T) {
	svc, _, actors := newEventAgents(t)
	for i := 0; i < 2; i++ { // idempotent
		if err := svc.SyncBootstrapActors(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if actors.saved["admin"] == nil || actors.saved["admin"].Kind != "agent" || actors.saved["owner"] == nil || actors.saved["owner"].Kind != "person" {
		t.Fatalf("bootstrap actors: %+v", actors.saved)
	}
	st := memory.NewStore()
	bare := NewAgentService(st.Agents(), "", WithActors(actors))
	actors.saved = nil
	if err := bare.SyncBootstrapActors(context.Background()); err != nil || len(actors.saved) != 0 {
		t.Fatalf("disabled bootstrap agents get no actor: %v %+v", err, actors.saved)
	}
	actors.fail = true
	if err := svc.SyncBootstrapActors(context.Background()); err == nil {
		t.Fatal("save error must surface")
	}
	if err := NewAgentService(st.Agents(), "boot").SyncBootstrapActors(context.Background()); err != nil {
		t.Fatalf("no actor repo is a no-op: %v", err)
	}
}
