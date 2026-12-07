package rest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/secretbox"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

func connectorEnv(t *testing.T) (*agentEnv, *services.ConnectorService) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	box, _ := secretbox.FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32)))
	svc := services.NewConnectorService(st.Connectors(), box)
	s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).WithAgents(agents, gw).WithConnectors(svc)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	_, tok, err := agents.Create(context.Background(), owner, services.NewAgent{Name: "machine"})
	if err != nil {
		t.Fatal(err)
	}
	return &agentEnv{h: s.Handler(), agents: agents, gateway: gw, limited: tok}, svc
}

func TestConnectorsAreHumanOnly(t *testing.T) {
	e, _ := connectorEnv(t)
	for _, c := range []struct{ method, path, body string }{
		{"GET", "/api/v1/connectors", ""},
		{"PUT", "/api/v1/connectors/gmail", `{"config":{}}`},
		{"DELETE", "/api/v1/connectors/gmail", ""},
		{"POST", "/api/v1/connectors/gmail/test", ""},
	} {
		if r := e.do(c.method, c.path, "", c.body); r.Code != http.StatusUnauthorized {
			t.Errorf("%s %s no token: %d", c.method, c.path, r.Code)
		}
		for _, tok := range []string{"boot", e.limited} {
			if r := e.do(c.method, c.path, tok, c.body); r.Code != http.StatusForbidden {
				t.Errorf("%s %s machine: %d", c.method, c.path, r.Code)
			}
		}
	}
}

func TestConnectorsLifecycle(t *testing.T) {
	e, svc := connectorEnv(t)
	r := e.do("GET", "/api/v1/connectors", "owner", "")
	var list []services.ConnectorView
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &list) != nil || len(list) != 5 || list[0].Kind != "gmail" {
		t.Fatalf("list: %d %s", r.Code, r.Body)
	}

	r = e.do("PUT", "/api/v1/connectors/gmail", "owner", `{"config":{"user":"me@example.com","app_password":"topsecret-pass"}}`)
	var v services.ConnectorView
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &v) != nil || v.Status != "configured" || v.Config["user"] != "me@example.com" {
		t.Fatalf("put: %d %s", r.Code, r.Body)
	}
	if strings.Contains(r.Body.String(), "topsecret-pass") {
		t.Error("PUT response leaks the secret")
	}
	if r = e.do("GET", "/api/v1/connectors", "owner", ""); strings.Contains(r.Body.String(), "topsecret-pass") {
		t.Error("list leaks the secret")
	}

	svc.SetTester("gmail", func(context.Context, map[string]string, map[string]string) error { return nil })
	r = e.do("POST", "/api/v1/connectors/gmail/test", "owner", "")
	var res struct {
		OK      bool   `json:"ok"`
		Message string `json:"message"`
	}
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &res) != nil || !res.OK {
		t.Fatalf("test: %d %s", r.Code, r.Body)
	}

	if r = e.do("DELETE", "/api/v1/connectors/gmail", "owner", ""); r.Code != http.StatusNoContent {
		t.Fatalf("delete: %d", r.Code)
	}
}

func TestConnectorsErrors(t *testing.T) {
	e, _ := connectorEnv(t)
	for name, c := range map[string]struct {
		method, path, body string
		want               int
	}{
		"unknown kind put":    {"PUT", "/api/v1/connectors/nope", `{"config":{}}`, http.StatusNotFound},
		"unknown kind delete": {"DELETE", "/api/v1/connectors/nope", "", http.StatusNotFound},
		"unknown kind test":   {"POST", "/api/v1/connectors/nope/test", "", http.StatusNotFound},
		"invalid config":      {"PUT", "/api/v1/connectors/gmail", `{"config":{"user":"a@b.nl"}}`, http.StatusBadRequest},
		"bad json":            {"PUT", "/api/v1/connectors/gmail", `{`, http.StatusBadRequest},
		"not configured test": {"POST", "/api/v1/connectors/gcalendar/test", "", http.StatusConflict},
	} {
		if r := e.do(c.method, c.path, "owner", c.body); r.Code != c.want {
			t.Errorf("%s: got %d (%s), want %d", name, r.Code, strings.TrimSpace(r.Body.String()), c.want)
		}
	}
}

func TestConnectorsMissingSecretKey(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	svc := services.NewConnectorService(st.Connectors(), nil)
	s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).WithAgents(agents, gw).WithConnectors(svc)
	e := &agentEnv{h: s.Handler()}
	r := e.do("PUT", "/api/v1/connectors/gmail", "owner", `{"config":{"user":"a@b.nl","app_password":"x"}}`)
	if r.Code != http.StatusServiceUnavailable || !strings.Contains(r.Body.String(), "KBASE_SECRET_KEY") {
		t.Fatalf("got %d %s", r.Code, r.Body)
	}
}

func TestConnectorsUnreadableSecretsAre409(t *testing.T) {
	s := NewServer(config.Config{AgentToken: "boot"}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil, nil, nil, nil, nil)
	r := httptest.NewRecorder()
	s.connectorError(r, fmt.Errorf("wrapped: %w", services.ErrSecretsUnreadable))
	if r.Code != http.StatusConflict || !strings.Contains(r.Body.String(), "remove") {
		t.Fatalf("got %d %s", r.Code, r.Body)
	}
}
