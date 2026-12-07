package services

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

// An approved call the executor reports as rate limited never ran: it goes back
// to pending, the decision says so, and approving it again later runs it.
func TestDecideRateLimitedGoesBackToPending(t *testing.T) {
	g, _, _ := newGateway(t)
	ctx := context.Background()
	result := ResultRateLimited
	runs := 0
	g.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return result })
	a, err := g.Park(ctx, requester, "kb.whatsapp", "whatsapp.send", json.RawMessage(`{"action":"send"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Decide(ctx, admin, a.ID, true); !errors.Is(err, ErrRetryLater) {
		t.Fatalf("want ErrRetryLater, got %v", err)
	}
	got, _ := g.approvals.FindByID(ctx, a.ID)
	if got.Status != domain.ApprovalPending || got.DecidedBy != "" || got.DecidedAt != nil || got.ResultStatus != "" {
		t.Fatalf("must be pending again: %+v", got)
	}
	logs, _ := g.ListAudit(ctx, "req", 10)
	if len(logs) == 0 || logs[0].ResultStatus != ResultRateLimited {
		t.Fatalf("rate limit must be on record: %+v", logs)
	}
	result = "ok"
	if got, err := g.Decide(ctx, admin, a.ID, true); err != nil || got.Status != domain.ApprovalApproved || got.ResultStatus != "ok" {
		t.Fatalf("second approve: %+v %v", got, err)
	}
	if runs != 2 {
		t.Fatalf("runs = %d", runs)
	}
}
