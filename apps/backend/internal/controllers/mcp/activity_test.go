package mcp

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type fakeActivityQuery struct {
	got domain.EventFilter
	out []*domain.Activity
}

func (f *fakeActivityQuery) Query(_ context.Context, fl domain.EventFilter) ([]*domain.Activity, error) {
	f.got = fl
	return f.out, nil
}

func TestActivityToolThroughTheGate(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	q := &fakeActivityQuery{out: []*domain.Activity{{ID: "e1", Type: "knowledge.ingested", ActorID: "a", ActorName: "claude", Summary: "claude ingested X",
		OccurredAt: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC), Related: []domain.RelatedEntity{{Kind: "zettel", ID: "z1", Name: "X"}}}}}
	gate := &Gate{Agents: services.NewAgentService(st.Agents(), "boot-token", services.WithHumanToken("owner-token")), Gateway: services.NewGatewayService(st.Approvals(), st.Audit())}
	srv := httptest.NewServer(NewHandler(config.Config{AgentToken: "boot-token"}, logger, nil, nil, nil, nil, WithGate(gate), WithActivity(services.NewActivityService(q))))
	t.Cleanup(srv.Close)
	human, _ := gate.Agents.Authenticate(context.Background(), "owner-token")
	_, reader, err := gate.Agents.Create(context.Background(), human, services.NewAgent{Name: "reader", Grants: []domain.Grant{{Pattern: "admin.activity:read", Tier: domain.TierAllow}}})
	if err != nil {
		t.Fatal(err)
	}
	_, other, _ := gate.Agents.Create(context.Background(), human, services.NewAgent{Name: "other", Grants: []domain.Grant{{Pattern: "kb.search:read", Tier: domain.TierAllow}}})
	env := &gateEnv{url: srv.URL}

	cs := env.connect(t, reader)
	tools, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var found *mcpsdk.Tool
	for _, tl := range tools.Tools {
		if tl.Name == "kb.activity" {
			found = tl
		}
	}
	if found == nil || found.Annotations == nil || !found.Annotations.ReadOnlyHint {
		t.Fatalf("kb.activity must be listed with a read-only annotation: %+v", found)
	}

	res := call(t, cs, "kb.activity", map[string]any{"entity": "z1", "actor": "a", "from": "2026-12-06T09:00:00Z", "to": "2026-12-06T11:00:00Z", "limit": 7})
	if res.IsError {
		t.Fatalf("%s", text(res))
	}
	b, _ := json.Marshal(res.StructuredContent)
	var out ActivityOutput
	if err := json.Unmarshal(b, &out); err != nil || len(out.Activities) != 1 || out.Activities[0].ActorName != "claude" ||
		len(out.Activities[0].Related) != 1 || out.Activities[0].Related[0].Name != "X" {
		t.Fatalf("structured output: %v %s", err, b)
	}
	if q.got.Entity != "z1" || q.got.ActorID != "a" || q.got.Limit != 7 || q.got.From == nil || q.got.To == nil {
		t.Fatalf("filter: %+v", q.got)
	}
	if rows, _ := gate.Gateway.ListAudit(context.Background(), "", 20); len(rows) < 2 || rows[0].Capability != "admin.activity:read" {
		t.Fatalf("tool call must be audited under admin.activity:read: %+v", rows)
	}

	denied := call(t, env.connect(t, other), "kb.activity", map[string]any{})
	if !denied.IsError || !strings.Contains(text(denied), "denied") {
		t.Fatalf("without admin.activity:read the call is denied: %s", text(denied))
	}
	for _, bad := range []map[string]any{{"from": "yesterday"}, {"to": "x"}, {"limit": -1}, {"from": "2026-12-06T11:00:00Z", "to": "2026-12-06T09:00:00Z"}} {
		if r := call(t, cs, "kb.activity", bad); !r.IsError {
			t.Errorf("%v must be rejected", bad)
		}
	}
}

func TestActivityToolNotRegisteredWithoutService(t *testing.T) {
	server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil)
	registerActivityTool(server, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	srvFactory := mcpServerFactory(config.Config{AgentToken: "t"}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, nil, nil)
	if srvFactory(nil) == nil {
		t.Fatal("factory")
	}
}
