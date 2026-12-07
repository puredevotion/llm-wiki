package turso

import (
	"context"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

// Every agent-safety repository method surfaces database errors.
func TestAgentReposSurfaceDatabaseErrors(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	s.Close()
	now := time.Now()
	checks := map[string]error{}
	checks["agents.save"] = s.Agents().Save(ctx, &domain.Agent{ID: "x", Name: "x", TokenHash: "h", Status: domain.AgentActive})
	_, checks["agents.find"] = s.Agents().FindByID(ctx, "x")
	_, checks["agents.findhash"] = s.Agents().FindByTokenHash(ctx, "h")
	_, checks["agents.list"] = s.Agents().List(ctx)
	_, checks["agents.status"] = s.Agents().SetStatus(ctx, "x", domain.AgentRevoked)
	checks["approvals.create"] = s.Approvals().Create(ctx, &domain.Approval{ID: "a"})
	_, checks["approvals.list"] = s.Approvals().List(ctx, "", 1)
	_, checks["approvals.decide"] = s.Approvals().Decide(ctx, "a", domain.ApprovalApproved, "h", now)
	checks["approvals.result"] = s.Approvals().SetResult(ctx, "a", "ok")
	_, checks["approvals.reopen"] = s.Approvals().Reopen(ctx, "a")
	_, checks["approvals.expire"] = s.Approvals().ExpirePending(ctx, now)
	checks["audit.append"] = s.Audit().Append(ctx, &domain.AuditEntry{ID: "1"})
	_, checks["audit.list"] = s.Audit().List(ctx, "a", 1)
	_, checks["migrations.applied"] = s.appliedMigrations(ctx)
	checks["migrations.apply"] = s.applyMigration(ctx, "9", "SELECT 1;")
	for name, err := range checks {
		if err == nil {
			t.Errorf("%s: expected an error on a closed database", name)
		}
	}
}

func TestAgentSaveRejectsInvalidRows(t *testing.T) {
	s := setupAgentDB(t)
	ctx := context.Background()
	if err := s.Agents().Save(ctx, &domain.Agent{ID: "x", Name: "x", TokenHash: "h", Status: domain.AgentActive, Kind: "robot"}); err == nil {
		t.Error("unknown kind must violate the CHECK constraint")
	}
	if err := s.Agents().Save(ctx, &domain.Agent{ID: "y", Name: "y", TokenHash: "h2", Status: domain.AgentActive,
		Grants: []domain.Grant{{Pattern: "kb.*", Tier: "maybe"}}}); err == nil {
		t.Error("unknown tier must violate the CHECK constraint")
	}
	if a, _ := s.Agents().FindByID(ctx, "y"); a != nil {
		t.Error("failed save must roll back")
	}
}

func TestMigrateDirDuplicateVersionFails(t *testing.T) {
	s := newEmptyStore(t)
	dir := writeMigrations(t, map[string]string{"000001_a.sql": "CREATE TABLE a (x TEXT);", "000001_b.sql": "CREATE TABLE b (x TEXT);"})
	// Two files sharing a version are a mistake: fail loudly, roll back.
	if err := s.MigrateDir(context.Background(), dir); err == nil {
		t.Fatal("duplicate version must fail")
	}
	if hasTable(t, s, "b") {
		t.Error("the duplicate must be rolled back")
	}
	if err := s.applyMigration(context.Background(), "000001", "CREATE TABLE c (x TEXT);"); err == nil {
		t.Error("recording an existing version must fail and roll back")
	}
	if hasTable(t, s, "c") {
		t.Error("rolled back")
	}
}

func TestListOrganizationsTeamsAndActors(t *testing.T) {
	s, cleanup := setupTestDB(t)
	defer cleanup()
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	if err := s.Identity().SaveOrganization(ctx, &domain.Organization{ID: "o1", Name: "Org", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.Identity().SaveTeam(ctx, &domain.Team{ID: "t1", OrgID: "o1", Name: "Team", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := s.Actors().Save(ctx, &domain.Actor{ID: "a1", Kind: "person", DisplayName: "Ann", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	orgs, err := s.Identity().ListOrganizations(ctx, 10)
	if err != nil || len(orgs) != 1 || orgs[0].Name != "Org" {
		t.Fatalf("orgs: %+v %v", orgs, err)
	}
	teams, err := s.Identity().ListTeams(ctx, 10)
	if err != nil || len(teams) != 1 || teams[0].OrgID != "o1" {
		t.Fatalf("teams: %+v %v", teams, err)
	}
	actors, err := s.Actors().List(ctx, 10)
	if err != nil || len(actors) != 1 || actors[0].DisplayName != "Ann" {
		t.Fatalf("actors: %+v %v", actors, err)
	}
	s.Close()
	if _, err := s.Identity().ListOrganizations(ctx, 1); err == nil {
		t.Error("orgs on closed db")
	}
	if _, err := s.Identity().ListTeams(ctx, 1); err == nil {
		t.Error("teams on closed db")
	}
	if _, err := s.Actors().List(ctx, 1); err == nil {
		t.Error("actors on closed db")
	}
}
