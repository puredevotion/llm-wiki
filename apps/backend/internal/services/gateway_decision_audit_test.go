package services

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

func auditFor(t *testing.T, g *GatewayService, approvalID string) []*domain.AuditEntry {
	t.Helper()
	all, err := g.ListAudit(context.Background(), "", 500)
	if err != nil {
		t.Fatal(err)
	}
	var out []*domain.AuditEntry
	for _, e := range all {
		if e.ApprovalID == approvalID {
			out = append(out, e)
		}
	}
	return out
}

func TestDecisionsAreAudited(t *testing.T) {
	g, _, clock := newGateway(t)
	ctx := context.Background()
	g.SetExecutor(func(context.Context, *domain.Approval) string { return "ok" })

	denied, _ := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, denied.ID, false); err != nil {
		t.Fatal(err)
	}
	rows := auditFor(t, g, denied.ID)
	if len(rows) != 1 || rows[0].Decision != "denied" || rows[0].DecidedBy != admin.ID || rows[0].ResultStatus != "denied" || rows[0].AgentID != requester.ID {
		t.Fatalf("deny audit: %+v", rows)
	}

	approved, _ := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, approved.ID, true); err != nil {
		t.Fatal(err)
	}
	rows = auditFor(t, g, approved.ID)
	var decided, executed bool
	for _, r := range rows {
		if r.DecidedBy != admin.ID || r.Decision != "approved" {
			t.Errorf("approve row: %+v", r)
		}
		decided = decided || r.ResultStatus == "approved"
		executed = executed || r.ResultStatus == "ok"
	}
	if !decided || !executed {
		t.Fatalf("approve must write a decision row before and a result row after execution: %+v", rows)
	}

	expiring, _ := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	*clock = clock.Add(DefaultApprovalTTL + time.Second)
	if _, err := g.ListApprovals(ctx, "", 0); err != nil {
		t.Fatal(err)
	}
	rows = auditFor(t, g, expiring.ID)
	if len(rows) != 1 || rows[0].Decision != "expired" || rows[0].ResultStatus != "expired" || rows[0].DecidedBy != SystemDecider {
		t.Fatalf("expire audit: %+v", rows)
	}
	// Expiry is audited once, not on every listing.
	_, _ = g.ListApprovals(ctx, "", 0)
	if rows := auditFor(t, g, expiring.ID); len(rows) != 1 {
		t.Fatalf("expiry audited twice: %+v", rows)
	}
}
