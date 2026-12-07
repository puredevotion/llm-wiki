package rest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"testing"

	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/memory"
)

type fakeLinker struct {
	png []byte
	err error
	n   int
}

func (f *fakeLinker) LinkQR(context.Context) ([]byte, error) {
	f.n++
	return f.png, f.err
}

func newSignalServerEnv(t *testing.T, l SignalLinker) *agentEnv {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := memory.NewStore()
	agents := services.NewAgentService(st.Agents(), "boot", services.WithHumanToken("owner"))
	gw := services.NewGatewayService(st.Approvals(), st.Audit())
	svc := services.NewConnectorService(st.Connectors(), nil)
	s := NewServer(config.Config{AgentToken: "boot"}, logger, nil, nil, nil, nil, nil, nil).
		WithAgents(agents, gw).WithConnectors(svc).WithSignalLinker(l)
	owner, _ := agents.Authenticate(context.Background(), "owner")
	_, tok, err := agents.Create(context.Background(), owner, services.NewAgent{Name: "machine"})
	if err != nil {
		t.Fatal(err)
	}
	return &agentEnv{h: s.Handler(), agents: agents, gateway: gw, limited: tok}
}

func TestSignalQRHumanOnly(t *testing.T) {
	l := &fakeLinker{png: []byte("png")}
	e := newSignalServerEnv(t, l)
	if r := e.do("GET", "/api/v1/connectors/signal/qr", "", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("anon: %d", r.Code)
	}
	for _, tok := range []string{"boot", e.limited} {
		if r := e.do("GET", "/api/v1/connectors/signal/qr", tok, ""); r.Code != http.StatusForbidden {
			t.Fatalf("machine: %d", r.Code)
		}
	}
	if l.n != 0 {
		t.Fatal("bridge must not be called for non-humans")
	}
}

func TestSignalQRProxiesWithoutCaching(t *testing.T) {
	png := append([]byte("\x89PNG\r\n\x1a\n"), 1, 2, 3)
	l := &fakeLinker{png: png}
	e := newSignalServerEnv(t, l)
	r := e.do("GET", "/api/v1/connectors/signal/qr", "owner", "")
	if r.Code != 200 || !bytes.Equal(r.Body.Bytes(), png) {
		t.Fatalf("%d", r.Code)
	}
	if r.Header().Get("Content-Type") != "image/png" || r.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("headers: %v", r.Header())
	}
}

func TestSignalQRErrors(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want int
	}{
		{services.ErrNotConfigured, http.StatusConflict},
		{fmt.Errorf("wrapped: %w", services.ErrNotConfigured), http.StatusConflict},
		{errors.New("signal: bridge unreachable"), http.StatusBadGateway},
		{fmt.Errorf("%w: signal: api_url must be an http(s) URL", services.ErrInvalidConnectorConfig), http.StatusBadRequest},
		{fmt.Errorf("signal: %w", services.ErrSecretKeyMissing), http.StatusServiceUnavailable},
		{fmt.Errorf("signal: %w", services.ErrSecretsUnreadable), http.StatusConflict},
	} {
		e := newSignalServerEnv(t, &fakeLinker{err: tc.err})
		r := e.do("GET", "/api/v1/connectors/signal/qr", "owner", "")
		if r.Code != tc.want || r.Header().Get("Cache-Control") == "public" {
			t.Errorf("%v: %d", tc.err, r.Code)
		}
		if bytes.Contains(r.Body.Bytes(), []byte("unreachable")) {
			t.Error("internal error text leaked")
		}
	}
}

func TestSignalQRRouteAbsentWithoutLinker(t *testing.T) {
	e, _ := connectorEnv(t)
	if r := e.do("GET", "/api/v1/connectors/signal/qr", "owner", ""); r.Code == 200 {
		t.Fatalf("route should not serve: %d", r.Code)
	}
}
