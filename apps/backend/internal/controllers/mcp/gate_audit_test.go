package mcp

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

// switchableAudit fails Append while fail is set, and also refuses writes on
// a cancelled context (like a real database driver would).
type switchableAudit struct {
	memory.Audit
	fail atomic.Bool
}

func (s *switchableAudit) Append(ctx context.Context, e *domain.AuditEntry) error {
	if s.fail.Load() {
		return errors.New("disk full")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.Audit.Append(ctx, e)
}

// An allowed call writes an "attempt" row before it runs and a result row
// after, linked by request id.
func TestGateWritesAttemptBeforeRunning(t *testing.T) {
	e := newGateEnv(t)
	res := call(t, e.connect(t, "boot-token"), "kb.manage_identity", createActorArgs)
	if res.IsError {
		t.Fatal(text(res))
	}
	entries, _ := e.gate.Gateway.ListAudit(context.Background(), "admin", 10)
	if len(entries) != 2 {
		t.Fatalf("want attempt + result rows, got %+v", entries)
	}
	byStatus := map[string]*domain.AuditEntry{}
	for _, en := range entries {
		byStatus[en.ResultStatus] = en
	}
	att, ok1 := byStatus["attempt"]
	done, ok2 := byStatus["ok"]
	if !ok1 || !ok2 || att.RequestID != done.RequestID || att.ID == done.ID || att.Decision != "allow" {
		t.Fatalf("rows: %+v", entries)
	}
}

func newAuditFailEnv(t *testing.T) (*gateEnv, *switchableAudit) {
	t.Helper()
	e := newGateEnv(t)
	sw := &switchableAudit{Audit: e.store.Audit()}
	e.gate.Gateway = services.NewGatewayService(e.store.Approvals(), sw)
	return e, sw
}

// If the attempt row cannot be written, a non-read call is refused and never
// runs.
func TestGateDeniesWriteWhenAuditUnavailable(t *testing.T) {
	e, sw := newAuditFailEnv(t)
	cs := e.connect(t, "boot-token")
	sw.fail.Store(true)
	res := call(t, cs, "kb.manage_identity", createActorArgs)
	if !res.IsError || !strings.Contains(text(res), "audit") {
		t.Fatalf("write must be refused without audit: %s", text(res))
	}
	if e.actors.saves.Load() != 0 {
		t.Fatal("call ran without an audit record")
	}
}

// Read capabilities still work when the audit log is down.
func TestGateAllowsReadWhenAuditUnavailable(t *testing.T) {
	e, sw := newAuditFailEnv(t)
	cs := e.connect(t, e.operator)
	sw.fail.Store(true)
	if res := call(t, cs, "kb.list_approvals", map[string]any{}); res.IsError {
		t.Fatalf("read must still work: %s", text(res))
	}
}

// Audit rows are written even when the request context is already cancelled
// (client hung up), so a disconnect cannot skip the audit.
func TestGateAuditSurvivesCancelledContext(t *testing.T) {
	st := memory.NewStore()
	sw := &switchableAudit{Audit: st.Audit()}
	g := &Gate{Agents: services.NewAgentService(st.Agents(), "boot"), Gateway: services.NewGatewayService(st.Approvals(), sw)}
	boot, _ := g.Agents.Authenticate(context.Background(), "boot")
	ctx, cancel := context.WithCancel(withAgent(context.Background(), boot))
	ran := false
	next := func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
		ran = true
		cancel() // the client disconnects while the call runs
		return &mcpsdk.CallToolResult{}, nil
	}
	params := &mcpsdk.CallToolParamsRaw{Name: "kb.manage_identity", Arguments: []byte(`{"action":"create_actor"}`)}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := g.gateCall(ctx, logger, next, "tools/call", &mcpsdk.CallToolRequest{Params: params}, params); err != nil {
		t.Fatal(err)
	}
	if !ran {
		t.Fatal("call did not run")
	}
	entries, _ := g.Gateway.ListAudit(context.Background(), "", 10)
	if len(entries) != 2 {
		t.Fatalf("attempt and result rows must both be written, got %+v", entries)
	}
}
