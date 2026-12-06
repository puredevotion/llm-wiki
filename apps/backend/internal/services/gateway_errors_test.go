package services

import (
	"context"
	"errors"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/storage/memory"
)

var errBoom = errors.New("boom")

type failApprovals struct {
	memory.Approvals
	failCreate, failExpire, failFind, failDecide, failResult bool
}

func (f failApprovals) Create(ctx context.Context, a *domain.Approval) error {
	if f.failCreate {
		return errBoom
	}
	return f.Approvals.Create(ctx, a)
}
func (f failApprovals) ExpirePending(ctx context.Context, t time.Time) ([]*domain.Approval, error) {
	if f.failExpire {
		return nil, errBoom
	}
	return f.Approvals.ExpirePending(ctx, t)
}
func (f failApprovals) FindByID(ctx context.Context, id string) (*domain.Approval, error) {
	if f.failFind {
		return nil, errBoom
	}
	return f.Approvals.FindByID(ctx, id)
}
func (f failApprovals) Decide(ctx context.Context, id string, s domain.ApprovalStatus, by string, at time.Time) (bool, error) {
	if f.failDecide {
		return false, errBoom
	}
	return f.Approvals.Decide(ctx, id, s, by, at)
}
func (f failApprovals) SetResult(ctx context.Context, id, r string) error {
	if f.failResult {
		return errBoom
	}
	return f.Approvals.SetResult(ctx, id, r)
}

type failAgents struct{ memory.Agents }

func (failAgents) List(context.Context) ([]*domain.Agent, error) { return nil, errBoom }
func (failAgents) FindByTokenHash(context.Context, string) (*domain.Agent, error) {
	return nil, errBoom
}
func (failAgents) Save(context.Context, *domain.Agent) error     { return errBoom }
func (failAgents) SetStatus(context.Context, string, domain.AgentStatus) (bool, error) {
	return false, errBoom
}

func TestGatewayRepositoryErrors(t *testing.T) {
	ctx := context.Background()
	mk := func(f failApprovals) *GatewayService {
		st := memory.NewStore()
		f.Approvals = st.Approvals()
		g := NewGatewayService(f, st.Audit())
		g.SetAgentLookup(func(context.Context, string) (*domain.Agent, error) { return requester, nil })
		return g
	}
	if _, err := mk(failApprovals{failCreate: true}).Park(ctx, requester, "t", "c", nil); err == nil {
		t.Error("park create error")
	}
	if _, err := mk(failApprovals{failExpire: true}).ListApprovals(ctx, "", 0); err == nil {
		t.Error("list expire error")
	}
	if _, err := mk(failApprovals{failExpire: true}).Decide(ctx, admin, "x", true); err == nil {
		t.Error("decide expire error")
	}
	if _, err := mk(failApprovals{failFind: true}).Decide(ctx, admin, "x", true); err == nil {
		t.Error("decide find error")
	}
	lookupFails := mk(failApprovals{})
	lookupFails.SetAgentLookup(func(context.Context, string) (*domain.Agent, error) { return nil, errBoom })
	pa, _ := lookupFails.Park(ctx, requester, "t", "c", nil)
	if _, err := lookupFails.Decide(ctx, admin, pa.ID, true); !errors.Is(err, errBoom) {
		t.Errorf("lookup error must surface: %v", err)
	}
	for _, f := range []failApprovals{{failDecide: true}, {failResult: true}} {
		g := mk(f)
		a, _ := g.Park(ctx, requester, "t", "c", nil)
		if _, err := g.Decide(ctx, admin, a.ID, true); err == nil {
			t.Errorf("expected error for %+v", f)
		}
	}
}

func TestAgentServiceRepositoryErrors(t *testing.T) {
	ctx := context.Background()
	svc := NewAgentService(failAgents{memory.NewStore().Agents()}, "boot")
	if _, err := svc.Authenticate(ctx, "other"); err == nil {
		t.Error("authenticate list error")
	}
	if a, err := svc.Authenticate(ctx, "boot"); err != nil || a == nil {
		t.Error("bootstrap auth must not need the database")
	}
	if _, err := svc.List(ctx); err == nil {
		t.Error("list error")
	}
	if _, _, err := svc.Create(ctx, human(), NewAgent{Name: "n"}); err == nil {
		t.Error("create save error")
	}
	if err := svc.Revoke(ctx, human(), "x"); err == nil {
		t.Error("revoke error")
	}
}

// listFails makes List unusable: authentication must use the indexed
// token-hash lookup, not scan every agent.
type listFails struct{ memory.Agents }

func (listFails) List(context.Context) ([]*domain.Agent, error) { return nil, errBoom }

func TestAuthenticateUsesTokenHashLookup(t *testing.T) {
	ctx := context.Background()
	st := memory.NewStore()
	svc := NewAgentService(listFails{st.Agents()}, "boot")
	a, tok, err := svc.Create(ctx, human(grant("kb.*", domain.TierAllow)), NewAgent{Name: "bot"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := svc.Authenticate(ctx, tok)
	if err != nil || got == nil || got.ID != a.ID {
		t.Fatalf("authenticate: %+v %v", got, err)
	}
}
