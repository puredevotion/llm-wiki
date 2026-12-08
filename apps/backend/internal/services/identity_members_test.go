package services

import (
	"context"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

type memberIdentityRepo struct {
	*mockIdentityRepo
	members []*domain.TeamMember
}

func (m *memberIdentityRepo) ListTeamMembers(_ context.Context, limit int) ([]*domain.TeamMember, error) {
	if limit < len(m.members) {
		return m.members[:limit], nil
	}
	return m.members, nil
}

func TestListTeamsWithMembers(t *testing.T) {
	base := &mockIdentityRepo{teams: map[string]*domain.Team{
		"team_werk":     {ID: "team_werk", Name: "Werk"},
		"team_vrienden": {ID: "team_vrienden", Name: "Vrienden"},
	}}
	repo := &memberIdentityRepo{mockIdentityRepo: base, members: []*domain.TeamMember{
		{TeamID: "team_werk", ActorID: "a1"}, {TeamID: "team_werk", ActorID: "a2"},
	}}
	svc := NewIdentityService(nil, repo, nil, nil)
	got, err := svc.ListTeamsWithMembers(context.Background(), 100)
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v %v", got, err)
	}
	by := map[string][]string{}
	for _, tv := range got {
		by[tv.ID] = tv.Members
	}
	if len(by["team_werk"]) != 2 || by["team_werk"][0] != "a1" {
		t.Fatalf("werk: %v", by)
	}
	if by["team_vrienden"] == nil || len(by["team_vrienden"]) != 0 {
		t.Fatalf("a team without members has an empty list, not null: %#v", by["team_vrienden"])
	}
}

func TestListTeamsWithMembersWithoutLister(t *testing.T) {
	base := &mockIdentityRepo{teams: map[string]*domain.Team{"t": {ID: "t", Name: "T"}}}
	svc := NewIdentityService(nil, base, nil, nil)
	got, err := svc.ListTeamsWithMembers(context.Background(), 100)
	if err != nil || len(got) != 1 || got[0].Members == nil || len(got[0].Members) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}
