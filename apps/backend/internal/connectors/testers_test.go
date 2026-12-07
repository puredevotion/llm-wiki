package connectors

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHomeAssistantTester(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer good-token" {
			http.Error(w, "no", 401)
			return
		}
		w.Write([]byte(`{"location_name":"Thuis","version":"2026.11.0","state":"RUNNING"}`))
	}))
	defer srv.Close()
	ctx := context.Background()
	if err := HomeAssistant(ctx, map[string]string{"url": srv.URL}, map[string]string{"token": "good-token"}); err != nil {
		t.Fatalf("good token: %v", err)
	}
	err := HomeAssistant(ctx, map[string]string{"url": srv.URL}, map[string]string{"token": "bad-token"})
	if err == nil || strings.Contains(err.Error(), "bad-token") {
		t.Fatalf("bad token: %v", err)
	}
	if err := HomeAssistant(ctx, map[string]string{"url": "nope"}, map[string]string{"token": "t"}); err == nil {
		t.Error("invalid url accepted")
	}
}

func TestCalendarTesterRejectsBadKey(t *testing.T) {
	err := Calendar(context.Background(), map[string]string{"calendar_id": "me@x.nl"}, map[string]string{"service_account_json": `{"type":"service_account"}`})
	if err == nil {
		t.Fatal("incomplete key accepted")
	}
}

func TestGmailTesterRejectsMissingCredentials(t *testing.T) {
	if err := Gmail(context.Background(), map[string]string{"user": ""}, map[string]string{"app_password": ""}); err == nil {
		t.Fatal("missing credentials accepted")
	}
}
