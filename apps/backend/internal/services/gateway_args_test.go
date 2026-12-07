package services

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"llm-wiki/apps/backend/internal/domain"
)

// Calls carrying credential-looking top-level arguments are refused at park
// time instead of being silently altered and executed.
func TestParkRejectsCredentialArgs(t *testing.T) {
	g, _, _ := newGateway(t)
	ctx := context.Background()
	for _, args := range []string{`{"action":"x","token":"t"}`, `{"Password":"p"}`, `{"api_key":"k"}`, `{"authorization":"Bearer x"}`, `{"client_secret":"s"}`} {
		if _, err := g.Park(ctx, requester, "t", "c", json.RawMessage(args)); !errors.Is(err, ErrCredentialArgs) {
			t.Errorf("%s: want ErrCredentialArgs, got %v", args, err)
		}
	}
	list, _ := g.ListApprovals(ctx, "", 0)
	if len(list) != 0 {
		t.Fatalf("nothing may be stored: %+v", list)
	}
	// Only top-level keys are checked; nested data is content.
	if _, err := g.Park(ctx, requester, "t", "c", json.RawMessage(`{"actor":{"display_name":"tokenizer"}}`)); err != nil {
		t.Errorf("benign args rejected: %v", err)
	}
	if _, err := g.Park(ctx, requester, "t", "c", json.RawMessage(`not json`)); err == nil {
		t.Error("args must be a JSON object")
	}
}

func TestParkStoresArgsHash(t *testing.T) {
	g, _, _ := newGateway(t)
	a, err := g.Park(context.Background(), requester, "t", "c", json.RawMessage(`{"b":1,"a":2}`))
	if err != nil {
		t.Fatal(err)
	}
	want, _ := SummarizeArgs(json.RawMessage(`{"a":2,"b":1}`))
	if a.ArgsHash != want || string(a.Args) != `{"b":1,"a":2}` {
		t.Fatalf("hash %q want %q, args %s", a.ArgsHash, want, a.Args)
	}
	empty, _ := g.Park(context.Background(), requester, "t", "c", nil)
	if string(empty.Args) != `{}` || empty.ArgsHash == "" {
		t.Errorf("nil args: %+v", empty)
	}
}

// tamperingApprovals returns different args from the ones that were parked.
type tamperingApprovals struct{ failApprovals }

func (t tamperingApprovals) FindByID(ctx context.Context, id string) (*domain.Approval, error) {
	a, err := t.failApprovals.FindByID(ctx, id)
	if a != nil {
		a.Args = json.RawMessage(`{"action":"delete_everything"}`)
	}
	return a, err
}

// What runs is exactly what was approved: args are verified against the
// stored hash right before execution.
func TestDecideRefusesTamperedArgs(t *testing.T) {
	g, st, _ := newGateway(t)
	ctx := context.Background()
	runs := 0
	g.approvals = tamperingApprovals{failApprovals{Approvals: st.Approvals()}}
	g.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return "ok" })
	a, err := g.Park(ctx, requester, "t", "c", json.RawMessage(`{"action":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Decide(ctx, admin, a.ID, true); !errors.Is(err, ErrArgsMismatch) {
		t.Fatalf("want ErrArgsMismatch, got %v", err)
	}
	if runs != 0 {
		t.Fatal("tampered call executed")
	}
	got, _ := st.Approvals().FindByID(ctx, a.ID)
	if got.ResultStatus != "rejected_args_mismatch" {
		t.Errorf("result: %+v", got)
	}
}

// relabelledApprovals changes the stored capability (or tool) but leaves args and hash alone.
type relabelledApprovals struct {
	failApprovals
	tool, capability string
}

func (r relabelledApprovals) FindByID(ctx context.Context, id string) (*domain.Approval, error) {
	a, err := r.failApprovals.FindByID(ctx, id)
	if a != nil {
		if r.tool != "" {
			a.Tool = r.tool
		}
		if r.capability != "" {
			a.Capability = r.capability
		}
	}
	return a, err
}

// The capability the approver saw and policy re-checked must be the one the tool call maps to:
// a swapped tool or capability with intact args is refused before anything runs.
func TestDecideRefusesRelabelledToolOrCapability(t *testing.T) {
	capFor := func(tool string, args json.RawMessage) string {
		var m map[string]any
		_ = json.Unmarshal(args, &m)
		if tool == "kb.mail" && m["action"] == "send" {
			return "gmail.send"
		}
		return "unmapped." + tool
	}
	for name, r := range map[string]relabelledApprovals{
		"capability": {capability: "gmail.draft"},
		"tool":       {tool: "kb.other"},
	} {
		g, st, _ := newGateway(t)
		ctx := context.Background()
		runs := 0
		r.failApprovals = failApprovals{Approvals: st.Approvals()}
		g.approvals = r
		g.SetCapabilityCheck(capFor)
		g.SetExecutor(func(context.Context, *domain.Approval) string { runs++; return "ok" })
		a, err := g.Park(ctx, requester, "kb.mail", "gmail.send", json.RawMessage(`{"action":"send"}`))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := g.Decide(ctx, admin, a.ID, true); !errors.Is(err, ErrArgsMismatch) {
			t.Fatalf("%s: want ErrArgsMismatch, got %v", name, err)
		}
		if runs != 0 {
			t.Fatalf("%s: relabelled call executed", name)
		}
	}
	// Untouched: runs.
	g, _, _ := newGateway(t)
	ctx := context.Background()
	g.SetCapabilityCheck(capFor)
	g.SetExecutor(func(context.Context, *domain.Approval) string { return "ok" })
	a, _ := g.Park(ctx, requester, "kb.mail", "gmail.send", json.RawMessage(`{"action":"send"}`))
	if got, err := g.Decide(ctx, admin, a.ID, true); err != nil || got.ResultStatus != "ok" {
		t.Fatalf("intact: %+v %v", got, err)
	}
}
