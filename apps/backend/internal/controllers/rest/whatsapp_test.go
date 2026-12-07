package rest

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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

const bridgeToken = "bridge-token-0123456789abcdef"

func whatsappEnv(t *testing.T, state string, qrStatus int) (*agentEnv, *services.ConnectorService) {
	t.Helper()
	bridge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+bridgeToken {
			http.Error(w, "no", 401)
			return
		}
		switch r.URL.Path {
		case "/status":
			w.Write([]byte(`{"state":"` + state + `","number":"31699999999"}`))
		case "/qr":
			if qrStatus != 200 {
				http.Error(w, "gone", qrStatus)
				return
			}
			w.Write([]byte(`{"qr":"2@pairing-code","png":"data:image/png;base64,AAAA"}`))
		}
	}))
	t.Cleanup(bridge.Close)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	box, _ := secretbox.FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32)))
	svc := services.NewConnectorService(st.Connectors(), box)
	if _, err := svc.Set(context.Background(), "whatsapp", map[string]string{"bridge_url": bridge.URL, "bridge_token": bridgeToken}); err != nil {
		t.Fatal(err)
	}
	wa := services.NewWhatsAppService(svc)
	s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).WithAgents(agents, gw).WithConnectors(svc).WithWhatsApp(wa)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	_, tok, err := agents.Create(context.Background(), owner, services.NewAgent{Name: "machine"})
	if err != nil {
		t.Fatal(err)
	}
	return &agentEnv{h: s.Handler(), agents: agents, gateway: gw, limited: tok}, svc
}

func TestWhatsAppQRIsHumanOnly(t *testing.T) {
	e, _ := whatsappEnv(t, "qr", 200)
	if r := e.do("GET", "/api/v1/connectors/whatsapp/qr", "", ""); r.Code != http.StatusUnauthorized {
		t.Errorf("no token: %d", r.Code)
	}
	for _, tok := range []string{"boot", e.limited} {
		r := e.do("GET", "/api/v1/connectors/whatsapp/qr", tok, "")
		if r.Code != http.StatusForbidden || strings.Contains(r.Body.String(), "pairing-code") {
			t.Errorf("machine: %d %s", r.Code, r.Body)
		}
	}
}

func TestWhatsAppQRWhilePairing(t *testing.T) {
	e, _ := whatsappEnv(t, "qr", 200)
	r := e.do("GET", "/api/v1/connectors/whatsapp/qr", "owner", "")
	var got services.WhatsAppPairing
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil || got.State != "qr" || got.QR != "2@pairing-code" || got.PNG == "" {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if cc := r.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	if strings.Contains(r.Body.String(), bridgeToken) {
		t.Error("response leaks the bridge token")
	}
}

func TestWhatsAppQRWhenConnectedOrExpired(t *testing.T) {
	e, _ := whatsappEnv(t, "connected", 200)
	r := e.do("GET", "/api/v1/connectors/whatsapp/qr", "owner", "")
	var got map[string]any
	if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &got) != nil || got["state"] != "connected" || got["number"] != "31699999999" || got["qr"] != nil {
		t.Fatalf("connected: %d %s", r.Code, r.Body)
	}
	e, _ = whatsappEnv(t, "qr", 404)
	r = e.do("GET", "/api/v1/connectors/whatsapp/qr", "owner", "")
	if r.Code != 200 || strings.Contains(r.Body.String(), `"qr":"`) {
		t.Fatalf("expired: %d %s", r.Code, r.Body)
	}
}

func TestWhatsAppQRErrors(t *testing.T) {
	// Not configured.
	e, svc := whatsappEnv(t, "qr", 200)
	if err := svc.Delete(context.Background(), "whatsapp"); err != nil {
		t.Fatal(err)
	}
	if r := e.do("GET", "/api/v1/connectors/whatsapp/qr", "owner", ""); r.Code != http.StatusConflict {
		t.Errorf("not configured: %d", r.Code)
	}
	// Bad token: the bridge rejects it, which must not look like a client error.
	e, svc = whatsappEnv(t, "qr", 200)
	if _, err := svc.Set(context.Background(), "whatsapp", map[string]string{"bridge_token": "another-token-0123456789"}); err != nil {
		t.Fatal(err)
	}
	r := e.do("GET", "/api/v1/connectors/whatsapp/qr", "owner", "")
	if r.Code != http.StatusBadGateway || strings.Contains(r.Body.String(), "another-token") {
		t.Errorf("bad token: %d %s", r.Code, r.Body)
	}
}

// Secrets that cannot be read (rotated or missing KBASE_SECRET_KEY) or invalid stored settings
// say what to do, as on the other connector routes, instead of blaming the bridge.
func TestWhatsAppQRSecretAndConfigErrors(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	boxA, _ := secretbox.FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{5}, 32)))
	boxB, _ := secretbox.FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{6}, 32)))
	if _, err := services.NewConnectorService(st.Connectors(), boxA).Set(context.Background(), "whatsapp", map[string]string{"bridge_url": "http://wa-bridge:8787", "bridge_token": bridgeToken}); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		svc  *services.ConnectorService
		want int
		msg  string
	}{
		"rotated key": {services.NewConnectorService(st.Connectors(), boxB), http.StatusConflict, "remove the account"},
		"missing key": {services.NewConnectorService(st.Connectors(), nil), http.StatusServiceUnavailable, "KBASE_SECRET_KEY"},
	} {
		s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).WithAgents(agents, gw).WithConnectors(tc.svc).WithWhatsApp(services.NewWhatsAppService(tc.svc))
		e := &agentEnv{h: s.Handler(), agents: agents, gateway: gw}
		r := e.do("GET", "/api/v1/connectors/whatsapp/qr", "owner", "")
		if r.Code != tc.want || !strings.Contains(r.Body.String(), tc.msg) || strings.Contains(r.Body.String(), bridgeToken) {
			t.Errorf("%s: %d %s", name, r.Code, r.Body)
		}
	}
}
