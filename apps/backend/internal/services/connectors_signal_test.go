package services

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestSignalConnectorConfig(t *testing.T) {
	ctx := context.Background()
	s, _ := newConnSvc(t, true)
	if v := view(t, s, "signal"); !v.Updatable || v.Status != "not_configured" {
		t.Fatalf("%+v", v)
	}
	for _, bad := range []map[string]string{
		{"api_url": "ftp://x", "number": "+31612345678"},
		{"api_url": "http://signal:8080", "number": "0612345678"},
		{"api_url": "http://signal:8080"},
		{"number": "+31612345678"},
	} {
		if _, err := s.Set(ctx, "signal", bad); !errors.Is(err, ErrInvalidConnectorConfig) {
			t.Errorf("%v: %v", bad, err)
		}
	}
	v, err := s.Set(ctx, "signal", map[string]string{"api_url": "http://signal:8080", "number": "+31612345678"})
	if err != nil || len(v.ConfiguredSecrets) != 0 {
		t.Fatalf("%+v %v", v, err)
	}
	if _, err := s.Set(ctx, "signal", map[string]string{"api_token": "tok-abcdef"}); err != nil {
		t.Fatal(err)
	}
	cfg, sec, err := s.Credentials(ctx, "signal")
	if err != nil || cfg["number"] != "+31612345678" || sec["api_token"] != "tok-abcdef" {
		t.Fatalf("%v %v %v", cfg, sec, err)
	}
	b, _ := json.Marshal(view(t, s, "signal"))
	if strings.Contains(string(b), "tok-abcdef") {
		t.Fatal("secret leaked")
	}
}
