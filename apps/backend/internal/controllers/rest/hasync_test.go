package rest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type fakeHASync struct {
	items    []*domain.HASyncItem
	err      error
	resolved []string
}

func (f *fakeHASync) Marked(context.Context) ([]*domain.HASyncItem, error) { return f.items, f.err }
func (f *fakeHASync) Resolve(_ context.Context, kind, kbID, how string) error {
	if f.err != nil {
		return f.err
	}
	if kbID == "synced" || how == "explode" {
		return fmt.Errorf("%w: not marked", domain.ErrInvalidInput)
	}
	if kbID == "nope" {
		return fmt.Errorf("%w: sync item", domain.ErrNotFound)
	}
	f.resolved = append(f.resolved, kind+"/"+kbID+"/"+how)
	return nil
}

func newHASyncServerEnv(t *testing.T, f HASyncMarks) *agentEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).
		WithAgents(agents, gw).WithHASync(f)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	_, tok, err := agents.Create(context.Background(), owner, services.NewAgent{Name: "machine"})
	if err != nil {
		t.Fatal(err)
	}
	return &agentEnv{h: s.Handler(), agents: agents, gateway: gw, limited: tok}
}

func TestHASyncMarkedIsHumanOnly(t *testing.T) {
	f := &fakeHASync{}
	e := newHASyncServerEnv(t, f)
	for _, path := range []string{"/api/v1/connectors/homeassistant/sync"} {
		if r := e.do("GET", path, "", ""); r.Code != http.StatusUnauthorized {
			t.Fatalf("anon: %d", r.Code)
		}
		for _, tok := range []string{"boot", e.limited} {
			if r := e.do("GET", path, tok, ""); r.Code != http.StatusForbidden {
				t.Fatalf("machine: %d", r.Code)
			}
		}
	}
	if r := e.do("POST", "/api/v1/connectors/homeassistant/sync/resolve", e.limited, `{"kind":"task","kb_id":"t1"}`); r.Code != http.StatusForbidden || len(f.resolved) != 0 {
		t.Fatalf("machine resolve: %d", r.Code)
	}
}

func TestHASyncMarkedListsAndResolves(t *testing.T) {
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	f := &fakeHASync{items: []*domain.HASyncItem{{Kind: domain.HASyncTask, KBID: "t1", HAEntity: "todo.house_tasks", HAUID: "u1",
		State: domain.HASyncHADeleted, Note: "removed in Home Assistant", LastSyncedAt: at, KBHash: "secret-hash", Title: "Milk"}}}
	e := newHASyncServerEnv(t, f)
	r := e.do("GET", "/api/v1/connectors/homeassistant/sync", "owner", "")
	if r.Code != 200 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	var body struct {
		Marked []map[string]any `json:"marked"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &body); err != nil || len(body.Marked) != 1 {
		t.Fatalf("%s %v", r.Body, err)
	}
	m := body.Marked[0]
	if m["kind"] != "task" || m["kb_id"] != "t1" || m["state"] != "ha_deleted" || m["ha_entity"] != "todo.house_tasks" || m["note"] == "" || m["last_synced_at"] == nil || m["title"] != "Milk" {
		t.Errorf("item: %v", m)
	}
	if strings.Contains(r.Body.String(), "secret-hash") {
		t.Error("hashes are internal")
	}
	for body, want := range map[string]int{
		`{"kind":"task","kb_id":"t1"}`:                      http.StatusNoContent,
		`{"kind":"task","kb_id":"t1","resolve":"complete"}`: http.StatusNoContent,
		`{"kind":"task","kb_id":"t1","resolve":"explode"}`:  http.StatusBadRequest,
		`{"kind":"task","kb_id":"synced"}`:                  http.StatusBadRequest,
		`{"kind":"task","kb_id":"nope"}`:                    http.StatusNotFound,
		`{"kind":"bogus","kb_id":"t1"}`:                     http.StatusBadRequest,
		`{"kind":"task"}`:                                   http.StatusBadRequest,
		`{`:                                                 http.StatusBadRequest,
	} {
		if r := e.do("POST", "/api/v1/connectors/homeassistant/sync/resolve", "owner", body); r.Code != want {
			t.Errorf("%s: %d want %d (%s)", body, r.Code, want, r.Body)
		}
	}
	if len(f.resolved) != 2 || f.resolved[0]+f.resolved[1] != "task/t1/task/t1/complete" && f.resolved[1]+f.resolved[0] != "task/t1/task/t1/complete" {
		t.Errorf("resolved: %v", f.resolved)
	}
	// Empty list is [], not null; store errors are 500 without detail.
	f.items = nil
	if r := e.do("GET", "/api/v1/connectors/homeassistant/sync", "owner", ""); !strings.Contains(r.Body.String(), `"marked":[]`) {
		t.Errorf("empty: %s", r.Body)
	}
	// A running sync makes Resolve busy: 409, try again.
	f.err = services.ErrHASyncBusy
	if r := e.do("POST", "/api/v1/connectors/homeassistant/sync/resolve", "owner", `{"kind":"task","kb_id":"t1"}`); r.Code != http.StatusConflict {
		t.Errorf("busy: %d %s", r.Code, r.Body)
	}
	f.err = errors.New("db down at 10.0.0.1")
	for _, c := range []struct{ m, p, b string }{{"GET", "/api/v1/connectors/homeassistant/sync", ""}, {"POST", "/api/v1/connectors/homeassistant/sync/resolve", `{"kind":"task","kb_id":"t1"}`}} {
		if r := e.do(c.m, c.p, "owner", c.b); r.Code != 500 || strings.Contains(r.Body.String(), "10.0.0.1") {
			t.Errorf("%s: %d %s", c.p, r.Code, r.Body)
		}
	}
}
