package services

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
)

func TestCountPendingIgnoresDecidedAndExpired(t *testing.T) {
	g, _, clock := newGateway(t)
	ctx := context.Background()
	if n, err := g.CountPending(ctx); err != nil || n != 0 {
		t.Fatalf("empty: %d %v", n, err)
	}
	var ids []string
	for i := 0; i < 3; i++ {
		a, err := g.Park(ctx, requester, "kb.manage_identity", "kb.identity:write", json.RawMessage(`{"action":"x"}`))
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, a.ID)
	}
	if n, _ := g.CountPending(ctx); n != 3 {
		t.Fatalf("pending: %d", n)
	}
	g.SetExecutor(func(context.Context, *domain.Approval) string { return "ok" })
	if _, err := g.Decide(ctx, admin, ids[0], false); err != nil {
		t.Fatal(err)
	}
	if n, _ := g.CountPending(ctx); n != 2 {
		t.Fatalf("after decision: %d", n)
	}
	*clock = clock.Add(DefaultApprovalTTL + time.Minute)
	if n, _ := g.CountPending(ctx); n != 0 {
		t.Fatalf("expired approvals are not pending: %d", n)
	}
}
