// Package repotest holds behaviour contracts shared by every implementation
// of the agent-safety repositories (turso and in-memory).
package repotest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
)

var base = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

func AgentContract(t *testing.T, repo repositories.AgentRepository) {
	ctx := context.Background()
	if a, err := repo.FindByID(ctx, "missing"); err != nil || a != nil {
		t.Fatalf("missing agent: %v %v", a, err)
	}
	a := &domain.Agent{ID: "a1", Name: "alpha", TokenHash: "h1", Status: domain.AgentActive, CreatedAt: base,
		Grants: []domain.Grant{{Pattern: "kb.*", Tier: domain.TierAllow}, {Pattern: "gmail.send", Tier: domain.TierApprove}}}
	if err := repo.Save(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindByID(ctx, "a1")
	if err != nil || got == nil {
		t.Fatalf("find: %v %v", got, err)
	}
	if got.Name != "alpha" || got.TokenHash != "h1" || got.Status != domain.AgentActive || !got.CreatedAt.Equal(base) || len(got.Grants) != 2 {
		t.Fatalf("unexpected agent: %+v", got)
	}
	// Save replaces grants.
	a.Grants = []domain.Grant{{Pattern: "kb.search:read", Tier: domain.TierAllow}}
	if err := repo.Save(ctx, a); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.FindByID(ctx, "a1")
	if len(got.Grants) != 1 || got.Grants[0].Pattern != "kb.search:read" {
		t.Fatalf("grants not replaced: %+v", got.Grants)
	}
	if byHash, err := repo.FindByTokenHash(ctx, "h1"); err != nil || byHash == nil || byHash.ID != "a1" || len(byHash.Grants) != 1 {
		t.Fatalf("find by token hash: %+v %v", byHash, err)
	}
	if none, err := repo.FindByTokenHash(ctx, "nope"); err != nil || none != nil {
		t.Fatalf("unknown token hash: %+v %v", none, err)
	}
	b := &domain.Agent{ID: "a2", Name: "beta", TokenHash: "h2", Status: domain.AgentActive, CreatedAt: base.Add(time.Minute)}
	if err := repo.Save(ctx, b); err != nil {
		t.Fatal(err)
	}
	list, err := repo.List(ctx)
	if err != nil || len(list) != 2 || list[0].ID != "a1" || list[1].ID != "a2" {
		t.Fatalf("list: %+v %v", list, err)
	}
	if ok, err := repo.SetStatus(ctx, "a2", domain.AgentRevoked); err != nil || !ok {
		t.Fatalf("set status: %v %v", ok, err)
	}
	got, _ = repo.FindByID(ctx, "a2")
	if got.Status != domain.AgentRevoked {
		t.Fatalf("status not updated: %s", got.Status)
	}
	if ok, err := repo.SetStatus(ctx, "nope", domain.AgentRevoked); err != nil || ok {
		t.Fatalf("set status on missing: %v %v", ok, err)
	}
	// Kind defaults to machine; kind and created_by round-trip.
	if got, _ := repo.FindByID(ctx, "a1"); got.Kind != domain.AgentMachine || got.CreatedBy != "" {
		t.Fatalf("default kind/created_by: %+v", got)
	}
	h := &domain.Agent{ID: "h1", Name: "human", TokenHash: "h3", Status: domain.AgentActive, Kind: domain.AgentHuman, CreatedBy: "a1", CreatedAt: base.Add(2 * time.Minute)}
	if err := repo.Save(ctx, h); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.FindByID(ctx, "h1"); got.Kind != domain.AgentHuman || got.CreatedBy != "a1" {
		t.Fatalf("kind/created_by roundtrip: %+v", got)
	}
}

func ApprovalContract(t *testing.T, repo repositories.ApprovalRepository) {
	ctx := context.Background()
	mk := func(id string, created time.Time, ttl time.Duration) *domain.Approval {
		return &domain.Approval{ID: id, AgentID: "a1", Tool: "kb.manage_identity", Capability: "kb.identity:write",
			Args: json.RawMessage(`{"action":"create_actor"}`), ArgsHash: "hash-" + id, Status: domain.ApprovalPending, CreatedAt: created, ExpiresAt: created.Add(ttl)}
	}
	if err := repo.Create(ctx, mk("p1", base, time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, mk("p2", base.Add(time.Second), time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, mk("p3", base.Add(2*time.Second), time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := repo.FindByID(ctx, "p1")
	if err != nil || got == nil || got.Status != domain.ApprovalPending || string(got.Args) != `{"action":"create_actor"}` || got.ArgsHash != "hash-p1" || got.Capability != "kb.identity:write" {
		t.Fatalf("find: %+v %v", got, err)
	}
	if got, err := repo.FindByID(ctx, "zzz"); err != nil || got != nil {
		t.Fatalf("missing: %v %v", got, err)
	}
	list, _ := repo.List(ctx, "", 10)
	if len(list) != 3 || list[0].ID != "p3" {
		t.Fatalf("list should be newest first: %+v", list)
	}
	if list, _ := repo.List(ctx, "", 2); len(list) != 2 {
		t.Fatalf("limit not applied")
	}

	at := base.Add(5 * time.Minute)
	won, err := repo.Decide(ctx, "p1", domain.ApprovalApproved, "admin", at)
	if err != nil || !won {
		t.Fatalf("first decide: %v %v", won, err)
	}
	if won, _ := repo.Decide(ctx, "p1", domain.ApprovalDenied, "other", at); won {
		t.Fatal("second decide must lose")
	}
	got, _ = repo.FindByID(ctx, "p1")
	if got.Status != domain.ApprovalApproved || got.DecidedBy != "admin" || got.DecidedAt == nil || !got.DecidedAt.Equal(at) {
		t.Fatalf("decision not recorded: %+v", got)
	}
	if err := repo.SetResult(ctx, "p1", "ok"); err != nil {
		t.Fatal(err)
	}
	got, _ = repo.FindByID(ctx, "p1")
	if got.ResultStatus != "ok" {
		t.Fatalf("result not set: %+v", got)
	}

	expired, err := repo.ExpirePending(ctx, base.Add(10*time.Second))
	if err != nil || len(expired) != 1 || expired[0].ID != "p3" || expired[0].Status != domain.ApprovalExpired || expired[0].AgentID != "a1" || expired[0].Capability != "kb.identity:write" {
		t.Fatalf("expire must return the expired approvals: %+v %v", expired, err)
	}
	if again, _ := repo.ExpirePending(ctx, base.Add(10*time.Second)); len(again) != 0 {
		t.Fatalf("already expired approvals are not returned again: %+v", again)
	}
	got, _ = repo.FindByID(ctx, "p3")
	if got.Status != domain.ApprovalExpired {
		t.Fatalf("p3 should be expired: %s", got.Status)
	}
	if won, _ := repo.Decide(ctx, "p3", domain.ApprovalApproved, "admin", at); won {
		t.Fatal("expired approval must not be decidable")
	}
	pending, _ := repo.List(ctx, domain.ApprovalPending, 10)
	if len(pending) != 1 || pending[0].ID != "p2" {
		t.Fatalf("pending filter: %+v", pending)
	}

	// Reopen: only an approved approval goes back to pending, decision cleared.
	if won, err := repo.Reopen(ctx, "p3"); err != nil || won {
		t.Fatalf("expired approval must not reopen: %v %v", won, err)
	}
	if won, err := repo.Reopen(ctx, "p1"); err != nil || !won {
		t.Fatalf("reopen: %v %v", won, err)
	}
	got, _ = repo.FindByID(ctx, "p1")
	if got.Status != domain.ApprovalPending || got.DecidedBy != "" || got.DecidedAt != nil || got.ResultStatus != "" {
		t.Fatalf("reopen must clear the decision: %+v", got)
	}
	if won, _ := repo.Reopen(ctx, "p1"); won {
		t.Fatal("pending approval must not reopen")
	}
}

func AuditContract(t *testing.T, repo repositories.AuditRepository) {
	ctx := context.Background()
	for i, agent := range []string{"a1", "a2", "a1"} {
		e := &domain.AuditEntry{ID: string(rune('x' + i)), AgentID: agent, Tool: "kb.search", Capability: "kb.search:read", Decision: "allow",
			ArgsHash: "h", ArgsSummary: "query=hi", ResultStatus: "ok", RequestID: "r", DecidedBy: "owner", CreatedAt: base.Add(time.Duration(i) * time.Second)}
		if err := repo.Append(ctx, e); err != nil {
			t.Fatal(err)
		}
	}
	all, err := repo.List(ctx, "", 10)
	if err != nil || len(all) != 3 || all[0].ID != "z" {
		t.Fatalf("list newest first: %+v %v", all, err)
	}
	a1, _ := repo.List(ctx, "a1", 10)
	if len(a1) != 2 {
		t.Fatalf("agent filter: %d", len(a1))
	}
	if lim, _ := repo.List(ctx, "", 1); len(lim) != 1 {
		t.Fatal("limit")
	}
	if all[0].ArgsSummary != "query=hi" || all[0].DecidedBy != "owner" || !all[0].CreatedAt.Equal(base.Add(2*time.Second)) {
		t.Fatalf("fields roundtrip: %+v", all[0])
	}
}
