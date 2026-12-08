package rest

import (
	"bytes"
	"context"
	"encoding/json"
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

func messageEnv(t *testing.T) (*agentEnv, *services.MessageService) {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	ms := services.NewMessageService(st.Messages(), 100, "+31638325884")
	s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).WithAgents(agents, gw).WithMessages(ms)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	_, tok, err := agents.Create(context.Background(), owner, services.NewAgent{Name: "machine"})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if _, err := ms.Ingest(context.Background(), []*domain.Message{
		{Channel: "whatsapp", ExternalID: "1", ChatID: "chatA", Sender: "31611111111@s.whatsapp.net", SenderActorID: "actor_tel_31611111111", Direction: "in", SentAt: at, ReceivedAt: at, Text: "Pizza tonight"},
		{Channel: "signal", ExternalID: "2", ChatID: "+31622222222", Sender: "+31622222222", SenderActorID: "actor_tel_31622222222", Direction: "in", SentAt: at.Add(time.Hour), ReceivedAt: at.Add(time.Hour), Text: "factuur"},
	}); err != nil {
		t.Fatal(err)
	}
	return &agentEnv{h: s.Handler(), agents: agents, gateway: gw, limited: tok}, ms
}

func TestMessagesAreHumanOnly(t *testing.T) {
	e, _ := messageEnv(t)
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/messages"},
		{"DELETE", "/api/v1/messages?chat=chatA"},
	} {
		if r := e.do(c.method, c.path, "", ""); r.Code != http.StatusUnauthorized {
			t.Errorf("%s no token: %d", c.method, r.Code)
		}
		for _, tok := range []string{"boot", e.limited} {
			if r := e.do(c.method, c.path, tok, ""); r.Code != http.StatusForbidden {
				t.Errorf("%s machine: %d", c.method, r.Code)
			}
		}
	}
}

func TestMessagesQuery(t *testing.T) {
	e, _ := messageEnv(t)
	get := func(q string) []map[string]any {
		t.Helper()
		r := e.do("GET", "/api/v1/messages"+q, "owner", "")
		if r.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", q, r.Code, r.Body.String())
		}
		var out struct {
			Untrusted bool             `json:"untrusted"`
			Messages  []map[string]any `json:"messages"`
		}
		if err := json.Unmarshal(r.Body.Bytes(), &out); err != nil || !out.Untrusted {
			t.Fatalf("%v untrusted=%v", err, out.Untrusted)
		}
		return out.Messages
	}
	if m := get(""); len(m) != 2 || m[0]["channel"] != "signal" {
		t.Fatalf("newest first: %v", m)
	}
	if m := get("?channel=whatsapp"); len(m) != 1 || m[0]["text"] != "Pizza tonight" || m[0]["sender_person"] != "actor_tel_31611111111" {
		t.Fatalf("%v", m)
	}
	if m := get("?q=pizza"); len(m) != 1 {
		t.Fatalf("q: %v", m)
	}
	if m := get("?sender=actor_tel_31622222222"); len(m) != 1 {
		t.Fatalf("sender: %v", m)
	}
	if m := get("?chat=chatA&from=2026-12-08T09:00:00Z&to=2026-12-08T11:00:00Z&limit=1"); len(m) != 1 {
		t.Fatalf("range: %v", m)
	}
	for _, bad := range []string{"?from=yesterday", "?to=x", "?limit=-1", "?limit=abc", "?channel=sms"} {
		if r := e.do("GET", "/api/v1/messages"+bad, "owner", ""); r.Code != http.StatusBadRequest {
			t.Errorf("%s: %d", bad, r.Code)
		}
	}
}

func TestMessagesDeletePurgesAPersonOrChat(t *testing.T) {
	e, ms := messageEnv(t)
	if r := e.do("DELETE", "/api/v1/messages", "owner", ""); r.Code != http.StatusBadRequest {
		t.Fatalf("nothing named must not delete everything: %d", r.Code)
	}
	if r := e.do("DELETE", "/api/v1/messages?q=pizza", "owner", ""); r.Code != http.StatusBadRequest {
		t.Fatalf("q alone is not a scope: %d", r.Code)
	}
	r := e.do("DELETE", "/api/v1/messages?sender=actor_tel_31622222222", "owner", "")
	if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"deleted":1`) {
		t.Fatalf("%d %s", r.Code, r.Body.String())
	}
	if n, _ := ms.Count(context.Background()); n != 1 {
		t.Fatalf("count %d", n)
	}
	if r = e.do("DELETE", "/api/v1/messages?chat=chatA", "owner", ""); !strings.Contains(r.Body.String(), `"deleted":1`) {
		t.Fatalf("%s", r.Body.String())
	}
	_ = bytes.NewBuffer
}
