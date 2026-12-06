package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func newGateway(t *testing.T) (*GatewayService, *memory.Store, *time.Time) {
	st := memory.NewStore()
	g := NewGatewayService(st.Approvals(), st.Audit())
	clock := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	g.now = func() time.Time { return clock }
	// The requester still holds approve for everything it parks.
	g.SetAgentLookup(func(_ context.Context, id string) (*domain.Agent, error) {
		return &domain.Agent{ID: id, Status: domain.AgentActive, Grants: []domain.Grant{{Pattern: "*", Tier: domain.TierApprove}}}, nil
	})
	return g, st, &clock
}

var (
	requester = &domain.Agent{ID: "req", Name: "req", Status: domain.AgentActive, Grants: []domain.Grant{{Pattern: "*", Tier: domain.TierApprove}}}
	admin     = &domain.Agent{ID: "adm", Name: "adm", Status: domain.AgentActive, Kind: domain.AgentHuman}
)

func TestParkStripsSecretsAndDecideExecutesOnce(t *testing.T) {
	g, _, _ := newGateway(t)
	ctx := context.Background()
	var runs int32
	g.SetExecutor(func(ctx context.Context, a *domain.Approval) string {
		atomic.AddInt32(&runs, 1)
		if strings.Contains(string(a.Args), "hunter2") {
			t.Error("secret reached executor")
		}
		return "ok"
	})
	a, err := g.Park(ctx, requester, "kb.manage_identity", "kb.identity:write", json.RawMessage(`{"action":"x","token":"hunter2"}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(a.Args), "hunter2") || a.Status != domain.ApprovalPending {
		t.Fatalf("bad parked approval: %+v", a)
	}

	// Concurrent approvals: exactly one executes.
	var wg sync.WaitGroup
	var wins int32
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := g.Decide(ctx, admin, a.ID, true); err == nil {
				atomic.AddInt32(&wins, 1)
			} else if !errors.Is(err, ErrNotPending) {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()
	if runs != 1 || wins != 1 {
		t.Fatalf("executed %d times, %d winners; want 1", runs, wins)
	}
	got, _ := g.approvals.FindByID(ctx, a.ID)
	if got.Status != domain.ApprovalApproved || got.DecidedBy != "adm" || got.ResultStatus != "ok" {
		t.Fatalf("unexpected final state: %+v", got)
	}
	logs, _ := g.ListAudit(ctx, "req", 10)
	if len(logs) != 1 || logs[0].Decision != "approved" || logs[0].ApprovalID != a.ID || strings.Contains(logs[0].ArgsSummary, "hunter2") {
		t.Fatalf("execution audit row wrong: %+v", logs)
	}
}

func TestDecideRules(t *testing.T) {
	g, _, clock := newGateway(t)
	ctx := context.Background()
	var runs int
	g.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return "ok" })
	park := func() *domain.Approval {
		a, err := g.Park(ctx, requester, "t", "c:write", json.RawMessage(`{}`))
		if err != nil {
			t.Fatal(err)
		}
		return a
	}

	a := park()
	own, _ := g.Park(ctx, admin, "t", "c:write", json.RawMessage(`{}`))
	if _, err := g.Decide(ctx, admin, own.ID, true); !errors.Is(err, ErrSelfApproval) {
		t.Errorf("self approval must fail, got %v", err)
	}
	if _, err := g.Decide(ctx, admin, "nope", true); !errors.Is(err, ErrApprovalNotFound) {
		t.Errorf("missing: %v", err)
	}
	denied, err := g.Decide(ctx, admin, a.ID, false)
	if err != nil || denied.Status != domain.ApprovalDenied || runs != 0 {
		t.Fatalf("deny: %+v %v runs=%d", denied, err, runs)
	}
	if _, err := g.Decide(ctx, admin, a.ID, true); !errors.Is(err, ErrNotPending) {
		t.Errorf("decided approval must not be re-decidable: %v", err)
	}

	b := park()
	*clock = clock.Add(DefaultApprovalTTL + time.Second)
	if _, err := g.Decide(ctx, admin, b.ID, true); !errors.Is(err, ErrNotPending) {
		t.Errorf("expired approval must not run: %v", err)
	}
	if runs != 0 {
		t.Error("expired approval executed")
	}
	list, _ := g.ListApprovals(ctx, domain.ApprovalExpired, 0)
	var expiredB bool
	for _, x := range list {
		expiredB = expiredB || x.ID == b.ID
	}
	if len(list) != 2 || !expiredB {
		t.Errorf("expired list: %+v", list)
	}
}

func TestDecideWithoutExecutor(t *testing.T) {
	g, _, _ := newGateway(t)
	ctx := context.Background()
	a, _ := g.Park(ctx, requester, "t", "c", nil)
	got, err := g.Decide(ctx, admin, a.ID, true)
	if err != nil || got.ResultStatus != "no_executor" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAuthorizeAndRecord(t *testing.T) {
	g, _, _ := newGateway(t)
	ag := &domain.Agent{ID: "x", Status: domain.AgentActive, Grants: []domain.Grant{{Pattern: "kb.*", Tier: domain.TierApprove}}}
	if d := g.Authorize(ag, "kb.search:read", nil); d.Effect != policy.Approve {
		t.Errorf("got %v", d)
	}
	e := &domain.AuditEntry{AgentID: "x"}
	if err := g.Record(context.Background(), e); err != nil || e.ID == "" || e.CreatedAt.IsZero() {
		t.Errorf("record: %+v %v", e, err)
	}
	if NewRequestID() == NewRequestID() {
		t.Error("request ids must be unique")
	}
}

func TestClampLimit(t *testing.T) {
	if clampLimit(0) != 50 || clampLimit(5) != 5 || clampLimit(9999) != 500 {
		t.Error("clampLimit")
	}
}

func TestSummarizeArgsNeverLeaksContent(t *testing.T) {
	args := json.RawMessage(`{"token":"hunter2","body":"super secret plan","n":3,"ok":true,"items":[1,2],"obj":{"a":1},"none":null,"api_key":"zzz"}`)
	hash, sum := SummarizeArgs(args)
	if len(hash) != 64 {
		t.Errorf("hash: %q", hash)
	}
	for _, leak := range []string{"hunter2", "super secret", "zzz"} {
		if strings.Contains(sum, leak) {
			t.Errorf("summary leaks %q: %s", leak, sum)
		}
	}
	for _, want := range []string{"token=[redacted]", "body=str(17)", "items=list(2)", "obj=obj(1)", "n=num", "ok=true", "none=null"} {
		if !strings.Contains(sum, want) {
			t.Errorf("summary missing %q: %s", want, sum)
		}
	}
	// Canonical: key order does not change the hash.
	h2, _ := SummarizeArgs(json.RawMessage(`{"b":1,"a":2}`))
	h3, _ := SummarizeArgs(json.RawMessage(`{"a":2,"b":1}`))
	if h2 != h3 {
		t.Error("hash must be canonical")
	}
	if _, s := SummarizeArgs(json.RawMessage(`[1]`)); s != "" {
		t.Error("non-object has no summary")
	}
	if h, s := SummarizeArgs(json.RawMessage(`not json`)); len(h) != 64 || s != "" {
		t.Error("invalid json still hashed")
	}
	if h, _ := SummarizeArgs(nil); len(h) != 64 {
		t.Error("nil args hashed")
	}
	long := `{"` + strings.Repeat("k", 400) + `":1}`
	if _, s := SummarizeArgs(json.RawMessage(long)); !strings.HasSuffix(s, "...") {
		t.Error("long summary truncated")
	}
}

func TestStripSecrets(t *testing.T) {
	if got := string(StripSecrets(json.RawMessage(`{"a":1,"Password":"p"}`))); got != `{"a":1}` {
		t.Errorf("got %s", got)
	}
	if got := string(StripSecrets(nil)); got != `{}` {
		t.Errorf("nil: %s", got)
	}
	if got := string(StripSecrets(json.RawMessage(`[1]`))); got != `[1]` {
		t.Errorf("array: %s", got)
	}
}

func TestAgentService(t *testing.T) {
	st := memory.NewStore()
	svc := NewAgentService(st.Agents(), "boot-token")
	ctx := context.Background()

	if a, _ := svc.Authenticate(ctx, ""); a != nil {
		t.Error("empty token")
	}
	if a, _ := svc.Authenticate(ctx, "nope"); a != nil {
		t.Error("unknown token")
	}
	boot, err := svc.Authenticate(ctx, "boot-token")
	if err != nil || boot == nil || boot.ID != BootstrapAgentID {
		t.Fatalf("bootstrap: %+v %v", boot, err)
	}
	if d := policy.Evaluate(boot, "kb.ingest:write", nil); d.Effect != policy.Allow {
		t.Errorf("bootstrap admin must hold kb.* : %v", d)
	}
	for _, c := range policy.AdminCapabilities() {
		if d := policy.Evaluate(boot, c, nil); d.Effect != policy.Deny {
			t.Errorf("bootstrap admin must not hold %s: %v", c, d)
		}
	}
	if d := policy.Evaluate(boot, "gmail.send", nil); d.Effect != policy.Deny {
		t.Errorf("bootstrap admin must not hold connectors by default: %v", d)
	}

	a, token, err := svc.Create(ctx, human(grant("kb.*", domain.TierAllow)), NewAgent{Name: "reader", Grants: []domain.Grant{{Pattern: "kb.search:read", Tier: domain.TierAllow}}})
	if err != nil || !strings.HasPrefix(token, "kb_") {
		t.Fatalf("create: %v", err)
	}
	stored, _ := st.Agents().FindByID(ctx, a.ID)
	if stored.TokenHash != HashToken(token) || strings.Contains(stored.TokenHash, token) {
		t.Error("only the hash may be stored")
	}
	got, _ := svc.Authenticate(ctx, token)
	if got == nil || got.ID != a.ID {
		t.Fatalf("db agent auth: %+v", got)
	}
	list, _ := svc.List(ctx)
	if len(list) != 2 || list[0].ID != BootstrapAgentID {
		t.Errorf("list: %+v", list)
	}
	if err := svc.Revoke(ctx, human(), a.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := svc.Authenticate(ctx, token); got != nil {
		t.Error("revoked agent must not authenticate")
	}
	if err := svc.Revoke(ctx, human(), "missing"); err == nil {
		t.Error("revoke missing")
	}
	if err := svc.Revoke(ctx, human(), BootstrapAgentID); err == nil {
		t.Error("revoke bootstrap")
	}
	for name, grants := range map[string][]domain.Grant{"": nil, "admin": nil, "x": {{Pattern: "BAD", Tier: domain.TierAllow}}} {
		if _, _, err := svc.Create(ctx, human(), NewAgent{Name: name, Grants: grants}); err == nil {
			t.Errorf("create %q should fail", name)
		}
	}

	none := NewAgentService(st.Agents(), "")
	if a, _ := none.Authenticate(ctx, "anything"); a != nil {
		t.Error("no bootstrap token must fail closed")
	}
	if l, _ := none.List(ctx); len(l) != 1 {
		t.Error("no bootstrap in list")
	}
}
