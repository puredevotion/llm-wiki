package connectors

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWhatsAppTester(t *testing.T) {
	state := "connected"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" || r.Header.Get("Authorization") != "Bearer bridge-token-123" {
			http.Error(w, "no", 401)
			return
		}
		w.Write([]byte(`{"state":"` + state + `","number":"31699999999"}`))
	}))
	defer srv.Close()
	ctx := context.Background()
	cfg := map[string]string{"bridge_url": srv.URL}
	if err := WhatsApp(ctx, cfg, map[string]string{"bridge_token": "bridge-token-123"}); err != nil {
		t.Fatalf("connected: %v", err)
	}
	state = "qr"
	err := WhatsApp(ctx, cfg, map[string]string{"bridge_token": "bridge-token-123"})
	if err == nil || !strings.Contains(err.Error(), "not paired") {
		t.Fatalf("qr state: %v", err)
	}
	err = WhatsApp(ctx, cfg, map[string]string{"bridge_token": "wrong-token-xyz"})
	if err == nil || strings.Contains(err.Error(), "wrong-token-xyz") {
		t.Fatalf("bad token: %v", err)
	}
	if err := WhatsApp(ctx, map[string]string{"bridge_url": "nope"}, map[string]string{"bridge_token": "t"}); err == nil {
		t.Error("invalid url accepted")
	}
}
