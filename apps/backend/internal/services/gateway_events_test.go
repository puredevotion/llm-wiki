package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/repositories"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func newEventGateway(t *testing.T) (*GatewayService, *memory.Store, *time.Time) {
	g, st, clock := newGateway(t)
	g.WithEvents(st, st.Events())
	return g, st, clock
}

func eventsOf(t *testing.T, st *memory.Store, typ string) []*domain.DomainEvent {
	t.Helper()
	all, err := st.Events().Pending(context.Background(), 1000, 10)
	if err != nil {
		t.Fatal(err)
	}
	var out []*domain.DomainEvent
	for _, e := range all {
		if typ == "" || e.Type == typ {
			out = append(out, e)
		}
	}
	return out
}

func TestRecordEmitsToolCalledExceptAttemptsAndOkReads(t *testing.T) {
	g, st, _ := newEventGateway(t)
	ctx := context.Background()
	rows := []struct{ capability, result string }{
		{"kb.ingest:write", "attempt"},
		{"kb.ingest:write", "ok"},
		{"kb.search:read", "ok"},
		{"kb.search:read", "denied"},
	}
	for i, r := range rows {
		if err := g.Record(ctx, &domain.AuditEntry{AgentID: "req", Tool: "kb.x", Capability: r.capability, Decision: "allow", ResultStatus: r.result, RequestID: fmt.Sprintf("r%d", i), ArgsHash: "h"}); err != nil {
			t.Fatal(err)
		}
	}
	evs := eventsOf(t, st, domain.EventAgentToolCalled)
	if len(evs) != 2 || evs[0].RequestID != "r1" || evs[1].RequestID != "r3" {
		t.Fatalf("only the write result and the denied read emit: %+v", evs)
	}
	e := evs[0]
	if e.ActorID != "req" || e.PayloadString("tool") != "kb.x" || e.PayloadString("result") != "ok" || e.PayloadString("capability") != "kb.ingest:write" || e.ID == "" || e.OccurredAt.IsZero() {
		t.Fatalf("bad event: %+v", e)
	}
	if all, _ := g.ListAudit(ctx, "", 10); len(all) != 4 {
		t.Fatalf("all audit rows are kept: %d", len(all))
	}
}

func TestRecordWithoutAgentEmitsNothing(t *testing.T) {
	g, st, _ := newEventGateway(t)
	if err := g.Record(context.Background(), &domain.AuditEntry{Tool: "x", ResultStatus: "ok"}); err != nil {
		t.Fatal(err)
	}
	if evs := eventsOf(t, st, ""); len(evs) != 0 {
		t.Fatalf("no actor, no event: %+v", evs)
	}
}

type failingPublisher struct{}

func (failingPublisher) Publish(context.Context, *domain.DomainEvent) error {
	return errors.New("outbox down")
}

func TestRecordIsAtomicWithItsEvent(t *testing.T) {
	g, st, _ := newGateway(t)
	g.WithEvents(st, failingPublisher{})
	err := g.Record(context.Background(), &domain.AuditEntry{AgentID: "req", Tool: "kb.search", ResultStatus: "ok"})
	if err == nil {
		t.Fatal("event failure must fail the record")
	}
	if rows, _ := g.ListAudit(context.Background(), "", 10); len(rows) != 0 {
		t.Fatalf("audit row persisted without its event: %+v", rows)
	}
}

func TestParkEmitsApprovalRequested(t *testing.T) {
	g, st, _ := newEventGateway(t)
	ctx := WithCall(context.Background(), CallInfo{AgentID: "req", RequestID: "req-1"})
	a, err := g.Park(ctx, requester, "kb.manage_identity", "kb.identity:write", json.RawMessage(`{"action":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	evs := eventsOf(t, st, domain.EventApprovalRequested)
	if len(evs) != 1 {
		t.Fatalf("want one approval.requested: %+v", evs)
	}
	e := evs[0]
	if e.ActorID != "req" || e.SubjectID != a.ID || e.SubjectKind != "approval" || e.RequestID != "req-1" || e.PayloadString("tool") != "kb.manage_identity" {
		t.Fatalf("bad event: %+v", e)
	}
}

func TestParkRollsBackWhenEventFails(t *testing.T) {
	g, st, _ := newGateway(t)
	g.WithEvents(st, failingPublisher{})
	if _, err := g.Park(context.Background(), requester, "t", "c", json.RawMessage(`{}`)); err == nil {
		t.Fatal("expected error")
	}
	if l, _ := st.Approvals().List(context.Background(), "", 10); len(l) != 0 {
		t.Fatalf("approval persisted without its event: %+v", l)
	}
}

func TestDecideEmitsDecidedAndExecuted(t *testing.T) {
	g, st, _ := newEventGateway(t)
	ctx := context.Background()
	g.SetExecutor(func(context.Context, *domain.Approval) string { return "ok" })
	a, _ := g.Park(ctx, requester, "kb.ingest_summary", "kb.ingest:write", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, a.ID, true); err != nil {
		t.Fatal(err)
	}
	dec := eventsOf(t, st, domain.EventApprovalDecided)
	exe := eventsOf(t, st, domain.EventApprovalExecuted)
	if len(dec) != 1 || len(exe) != 1 {
		t.Fatalf("decided=%d executed=%d", len(dec), len(exe))
	}
	if dec[0].ActorID != "adm" || dec[0].SubjectID != a.ID || dec[0].PayloadString("decision") != "approved" || dec[0].PayloadString("agent_id") != "req" {
		t.Fatalf("decided: %+v", dec[0])
	}
	if exe[0].SubjectID != a.ID || exe[0].PayloadString("result") != "ok" || exe[0].PayloadString("agent_id") != "req" || exe[0].ActorID != "adm" {
		t.Fatalf("executed: %+v", exe[0])
	}
}

func TestDecideExecutorSeesRequesterCall(t *testing.T) {
	g, _, _ := newEventGateway(t)
	ctx := context.Background()
	var got CallInfo
	g.SetExecutor(func(ctx context.Context, a *domain.Approval) string {
		got, _ = CallFrom(ctx)
		return "ok"
	})
	a, _ := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, a.ID, true); err != nil {
		t.Fatal(err)
	}
	if got.AgentID != "req" || got.RequestID == "" {
		t.Fatalf("executor must run as the requester: %+v", got)
	}
}

func TestDecideDenyAndExpireEmitDecided(t *testing.T) {
	g, st, clock := newEventGateway(t)
	ctx := context.Background()
	d, _ := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, d.ID, false); err != nil {
		t.Fatal(err)
	}
	x, _ := g.Park(ctx, requester, "t2", "c", json.RawMessage(`{}`))
	*clock = clock.Add(48 * time.Hour)
	if _, err := g.ListApprovals(ctx, "", 10); err != nil {
		t.Fatal(err)
	}
	dec := eventsOf(t, st, domain.EventApprovalDecided)
	if len(dec) != 2 {
		t.Fatalf("want deny and expire events: %+v", dec)
	}
	byApproval := map[string]*domain.DomainEvent{}
	for _, e := range dec {
		byApproval[e.SubjectID] = e
	}
	if byApproval[d.ID].PayloadString("decision") != "denied" || byApproval[d.ID].ActorID != "adm" {
		t.Fatalf("deny: %+v", byApproval[d.ID])
	}
	if byApproval[x.ID].PayloadString("decision") != "expired" || byApproval[x.ID].ActorID != SystemDecider {
		t.Fatalf("expire: %+v", byApproval[x.ID])
	}
	if len(eventsOf(t, st, domain.EventApprovalExecuted)) != 0 {
		t.Fatal("denied calls are never executed")
	}
}

func TestDecideRejectedByPolicyEmitsDenied(t *testing.T) {
	g, st, _ := newEventGateway(t)
	ctx := context.Background()
	g.SetAgentLookup(func(context.Context, string) (*domain.Agent, error) { return nil, nil })
	a, _ := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, a.ID, true); !errors.Is(err, ErrRequesterNotAuthorized) {
		t.Fatal(err)
	}
	dec := eventsOf(t, st, domain.EventApprovalDecided)
	if len(dec) != 1 || dec[0].PayloadString("decision") != "denied" || dec[0].PayloadString("result") != "rejected_policy" {
		t.Fatalf("%+v", dec)
	}
}

func TestGatewayWithoutEventsIsUnchanged(t *testing.T) {
	g, st, _ := newGateway(t)
	ctx := context.Background()
	a, err := g.Park(ctx, requester, "t", "c", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Decide(ctx, admin, a.ID, false); err != nil {
		t.Fatal(err)
	}
	if evs := eventsOf(t, st, ""); len(evs) != 0 {
		t.Fatalf("events without a publisher: %+v", evs)
	}
}

var _ repositories.EventPublisher = failingPublisher{}
