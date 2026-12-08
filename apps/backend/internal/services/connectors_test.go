package services

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"maps"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/secretbox"
)

type memConnectors struct {
	mu   sync.Mutex
	rows map[string]*domain.Connector
}

func (m *memConnectors) Get(_ context.Context, k string) (*domain.Connector, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.rows[k]; ok {
		cp := *c
		return &cp, nil
	}
	return nil, nil
}
func (m *memConnectors) List(context.Context) ([]*domain.Connector, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.Connector
	for _, c := range m.rows {
		cp := *c
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out, nil
}
func (m *memConnectors) Save(_ context.Context, c *domain.Connector) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *c
	m.rows[c.Kind] = &cp
	return nil
}
func (m *memConnectors) RecordCheck(_ context.Context, exp *domain.Connector, status, lastError string, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.rows[exp.Kind]
	if !ok || !sameSettings(c, exp) {
		return false, nil
	}
	cp := *c
	cp.Status, cp.LastError, cp.LastCheckedAt = status, lastError, &at
	m.rows[exp.Kind] = &cp
	return true, nil
}
func (m *memConnectors) Delete(_ context.Context, k string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, k)
	return nil
}

// withReadOnlyKind adds a kind that cannot be changed, to test that path now that every real kind is updatable.
func withReadOnlyKind(t *testing.T) {
	t.Helper()
	connectorDefs = append(connectorDefs, connectorDef{kind: "ro", label: "RO"})
	t.Cleanup(func() { connectorDefs = connectorDefs[:len(connectorDefs)-1] })
}

func newConnSvc(t *testing.T, withKey bool) (*ConnectorService, *memConnectors) {
	t.Helper()
	repo := &memConnectors{rows: map[string]*domain.Connector{}}
	var box *secretbox.Box
	if withKey {
		box, _ = secretbox.FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32)))
	}
	s := NewConnectorService(repo, box)
	s.now = func() time.Time { return time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC) }
	return s, repo
}

func view(t *testing.T, s *ConnectorService, kind string) ConnectorView {
	t.Helper()
	list, err := s.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range list {
		if v.Kind == kind {
			return v
		}
	}
	t.Fatalf("kind %s missing in list", kind)
	return ConnectorView{}
}

func TestListCatalogueDefaults(t *testing.T) {
	s, _ := newConnSvc(t, true)
	list, _ := s.List(context.Background())
	var kinds []string
	for _, v := range list {
		kinds = append(kinds, v.Kind)
	}
	if strings.Join(kinds, ",") != "gmail,gcalendar,homeassistant,whatsapp,signal" {
		t.Fatalf("kinds = %v", kinds)
	}
	if v := view(t, s, "gmail"); v.Status != "not_configured" || !v.Updatable || len(v.Fields) != 2 {
		t.Errorf("gmail = %+v", v)
	}
	if v := view(t, s, "signal"); v.Status != "not_configured" || !v.Updatable || len(v.Fields) != 3 {
		t.Errorf("signal = %+v", v)
	}
	if v := view(t, s, "whatsapp"); v.Status != "not_configured" || !v.Updatable || len(v.Fields) != 2 {
		t.Errorf("whatsapp = %+v", v)
	}
}

func TestWhatsAppConnectorFields(t *testing.T) {
	s, repo := newConnSvc(t, true)
	ctx := context.Background()
	for name, vals := range map[string]map[string]string{
		"missing token": {"bridge_url": "http://wa-bridge:8787"},
		"bad scheme":    {"bridge_url": "ftp://wa", "bridge_token": "0123456789abcdef"},
		"no host":       {"bridge_url": "http://", "bridge_token": "0123456789abcdef"},
		"unknown field": {"bridge_url": "http://wa:8787", "bridge_token": "0123456789abcdef", "x": "y"},
	} {
		if _, err := s.Set(ctx, "whatsapp", vals); !errors.Is(err, ErrInvalidConnectorConfig) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	v, err := s.Set(ctx, "whatsapp", map[string]string{"bridge_url": "http://wa-bridge:8787", "bridge_token": "0123456789abcdef"})
	if err != nil || v.Config["bridge_url"] != "http://wa-bridge:8787" || len(v.ConfiguredSecrets) != 1 || v.ConfiguredSecrets[0] != "bridge_token" {
		t.Fatalf("set: %+v %v", v, err)
	}
	if bytes.Contains(repo.rows["whatsapp"].SecretsSealed, []byte("0123456789abcdef")) {
		t.Error("token not sealed")
	}
	cfg, sec, err := s.Credentials(ctx, "whatsapp")
	if err != nil || cfg["bridge_url"] != "http://wa-bridge:8787" || sec["bridge_token"] != "0123456789abcdef" {
		t.Fatalf("credentials: %v %v %v", cfg, sec, err)
	}
}

func TestSetStoresSecretsSealedAndNeverReturnsThem(t *testing.T) {
	s, repo := newConnSvc(t, true)
	ctx := context.Background()
	v, err := s.Set(ctx, "gmail", map[string]string{"user": " me@example.com ", "app_password": "hunter2-hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	if v.Config["user"] != "me@example.com" || v.Status != "configured" || len(v.ConfiguredSecrets) != 1 || v.ConfiguredSecrets[0] != "app_password" {
		t.Fatalf("view = %+v", v)
	}
	if _, leaked := v.Config["app_password"]; leaked {
		t.Error("secret in config")
	}
	row := repo.rows["gmail"]
	if bytes.Contains(row.SecretsSealed, []byte("hunter2")) || len(row.SecretsSealed) == 0 {
		t.Error("secret not sealed")
	}
	cfg, sec, err := s.Credentials(ctx, "gmail")
	if err != nil || cfg["user"] != "me@example.com" || sec["app_password"] != "hunter2-hunter2" {
		t.Fatalf("credentials = %v %v %v", cfg, sec, err)
	}
	// empty secret keeps the stored one
	if _, err := s.Set(ctx, "gmail", map[string]string{"user": "other@example.com", "app_password": ""}); err != nil {
		t.Fatal(err)
	}
	cfg, sec, _ = s.Credentials(ctx, "gmail")
	if cfg["user"] != "other@example.com" || sec["app_password"] != "hunter2-hunter2" {
		t.Fatalf("after keep = %v %v", cfg, sec)
	}
}

func TestSetValidation(t *testing.T) {
	withReadOnlyKind(t)
	s, _ := newConnSvc(t, true)
	ctx := context.Background()
	if _, err := s.Set(ctx, "nope", nil); !errors.Is(err, ErrUnknownConnector) {
		t.Errorf("unknown kind: %v", err)
	}
	if _, err := s.Set(ctx, "ro", map[string]string{"x": "y"}); !errors.Is(err, ErrConnectorReadOnly) {
		t.Errorf("read-only: %v", err)
	}
	if _, err := s.Set(ctx, "gmail", map[string]string{"user": "a@b.nl"}); !errors.Is(err, ErrInvalidConnectorConfig) {
		t.Errorf("missing required secret: %v", err)
	}
	if _, err := s.Set(ctx, "gmail", map[string]string{"user": "a@b.nl", "app_password": "p", "bogus": "x"}); !errors.Is(err, ErrInvalidConnectorConfig) {
		t.Errorf("unknown field: %v", err)
	}
	if _, err := s.Set(ctx, "homeassistant", map[string]string{"url": "ftp://x", "token": "t"}); !errors.Is(err, ErrInvalidConnectorConfig) {
		t.Errorf("bad url: %v", err)
	}
	if _, err := s.Set(ctx, "gcalendar", map[string]string{"calendar_id": "me@x.nl", "service_account_json": "not json"}); !errors.Is(err, ErrInvalidConnectorConfig) {
		t.Errorf("bad service account json: %v", err)
	}
	noKey, _ := newConnSvc(t, false)
	if _, err := noKey.Set(ctx, "gmail", map[string]string{"user": "a@b.nl", "app_password": "p"}); !errors.Is(err, ErrSecretKeyMissing) {
		t.Errorf("no key: %v", err)
	}
}

func TestDelete(t *testing.T) {
	withReadOnlyKind(t)
	s, _ := newConnSvc(t, true)
	ctx := context.Background()
	s.Set(ctx, "gmail", map[string]string{"user": "a@b.nl", "app_password": "p"})
	if err := s.Delete(ctx, "gmail"); err != nil {
		t.Fatal(err)
	}
	if v := view(t, s, "gmail"); v.Status != "not_configured" {
		t.Errorf("after delete = %+v", v)
	}
	if err := s.Delete(ctx, "nope"); !errors.Is(err, ErrUnknownConnector) {
		t.Errorf("unknown: %v", err)
	}
	if err := s.Delete(ctx, "ro"); !errors.Is(err, ErrConnectorReadOnly) {
		t.Errorf("read-only: %v", err)
	}
}

func TestTestRecordsStatusAndScrubsSecrets(t *testing.T) {
	withReadOnlyKind(t)
	s, _ := newConnSvc(t, true)
	ctx := context.Background()
	s.Set(ctx, "gmail", map[string]string{"user": "a@b.nl", "app_password": "sekret-value"})
	var got map[string]string
	s.SetTester("gmail", func(_ context.Context, cfg, sec map[string]string) error {
		got = sec
		return nil
	})
	ok, msg, err := s.Test(ctx, "gmail")
	if err != nil || !ok || got["app_password"] != "sekret-value" {
		t.Fatalf("ok=%v msg=%q err=%v", ok, msg, err)
	}
	v := view(t, s, "gmail")
	if v.Status != "ok" || v.LastCheckedAt == nil || v.LastError != "" {
		t.Fatalf("view = %+v", v)
	}
	s.SetTester("gmail", func(context.Context, map[string]string, map[string]string) error {
		return errors.New("login failed for sekret-value")
	})
	ok, msg, err = s.Test(ctx, "gmail")
	if err != nil || ok || strings.Contains(msg, "sekret-value") || !strings.Contains(msg, "login failed") {
		t.Fatalf("ok=%v msg=%q err=%v", ok, msg, err)
	}
	if v := view(t, s, "gmail"); v.Status != "error" || strings.Contains(v.LastError, "sekret-value") {
		t.Fatalf("view = %+v", v)
	}
	// not configured and no tester
	if _, _, err := s.Test(ctx, "gcalendar"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("not configured: %v", err)
	}
	if _, _, err := s.Test(ctx, "ro"); !errors.Is(err, ErrConnectorReadOnly) {
		t.Errorf("read-only: %v", err)
	}
	if _, _, err := s.Test(ctx, "nope"); !errors.Is(err, ErrUnknownConnector) {
		t.Errorf("unknown: %v", err)
	}
}

func TestHomeAssistantFallsBackToEnvUntilOverridden(t *testing.T) {
	s, _ := newConnSvc(t, true)
	s.WithEnvHomeAssistant("http://192.168.178.221:8123", "env-token")
	ctx := context.Background()
	v := view(t, s, "homeassistant")
	if v.Status != "configured" || v.Config["url"] != "http://192.168.178.221:8123" || len(v.ConfiguredSecrets) != 1 {
		t.Fatalf("env view = %+v", v)
	}
	cfg, sec, err := s.Credentials(ctx, "homeassistant")
	if err != nil || cfg["url"] == "" || sec["token"] != "env-token" {
		t.Fatalf("credentials = %v %v %v", cfg, sec, err)
	}
	s.Set(ctx, "homeassistant", map[string]string{"url": "http://ha.local:8123", "token": "db-token"})
	_, sec, _ = s.Credentials(ctx, "homeassistant")
	if sec["token"] != "db-token" {
		t.Errorf("db must override env, got %v", sec)
	}
	if _, _, err := s.Credentials(ctx, "gmail"); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("gmail credentials: %v", err)
	}
}

func TestCredentialsFailOnWrongKey(t *testing.T) {
	s, repo := newConnSvc(t, true)
	ctx := context.Background()
	s.Set(ctx, "gmail", map[string]string{"user": "a@b.nl", "app_password": "p"})
	other, _ := secretbox.FromBase64(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{4}, 32)))
	s2 := NewConnectorService(repo, other)
	if _, _, err := s2.Credentials(ctx, "gmail"); !errors.Is(err, ErrSecretsUnreadable) {
		t.Errorf("wrong key: %v", err)
	}
	// Saving with a rotated key cannot merge the old secrets: a typed error, not a bare failure.
	if _, err := s2.Set(ctx, "gmail", map[string]string{"user": "a@b.nl", "app_password": "q"}); !errors.Is(err, ErrSecretsUnreadable) {
		t.Errorf("set with wrong key: %v", err)
	}
	if v := view(t, s2, "gmail"); v.Status != "configured" {
		t.Errorf("list must not need the key: %+v", v)
	}
}

// A stored secret is never carried over to a new endpoint: changing the URL without re-entering
// the token would send the old token to the new host.
func TestSetRequiresSecretAgainWhenURLChanges(t *testing.T) {
	s, _ := newConnSvc(t, true)
	ctx := context.Background()
	if _, err := s.Set(ctx, "whatsapp", map[string]string{"bridge_url": "http://wa-bridge:8787", "bridge_token": "T-0123456789abcdefghijkl"}); err != nil {
		t.Fatal(err)
	}
	_, err := s.Set(ctx, "whatsapp", map[string]string{"bridge_url": "http://127.0.0.1:9999"})
	if !errors.Is(err, ErrInvalidConnectorConfig) || !strings.Contains(err.Error(), "re-enter bridge_token") {
		t.Fatalf("want re-enter error, got %v", err)
	}
	if cfg, sec, _ := s.Credentials(ctx, "whatsapp"); cfg["bridge_url"] != "http://wa-bridge:8787" || sec["bridge_token"] != "T-0123456789abcdefghijkl" {
		t.Fatalf("refused change must not be stored: %v", cfg)
	}
	// Same URL: the stored token is kept. New URL with a new token: fine.
	if _, err := s.Set(ctx, "whatsapp", map[string]string{"bridge_url": "http://wa-bridge:8787"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ctx, "whatsapp", map[string]string{"bridge_url": "http://wa2:8787", "bridge_token": "U-0123456789abcdefghijkl"}); err != nil {
		t.Fatal(err)
	}
	// An optional secret (Signal api_token) is dropped, never sent to the new URL.
	if _, err := s.Set(ctx, "signal", map[string]string{"api_url": "http://signal:8080", "number": "+31612345678", "api_token": "sig-token-123456"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Set(ctx, "signal", map[string]string{"api_url": "http://other:8080"}); err != nil {
		t.Fatal(err)
	}
	if _, sec, _ := s.Credentials(ctx, "signal"); sec["api_token"] != "" {
		t.Fatalf("optional token carried to the new URL")
	}
}

// A check records its result only against the settings it checked: settings saved while it ran
// stay "configured".
func TestTestDoesNotMarkSettingsSavedDuringTheCheck(t *testing.T) {
	s, _ := newConnSvc(t, true)
	ctx := context.Background()
	if _, err := s.Set(ctx, "signal", map[string]string{"api_url": "http://signal:8080", "number": "+31612345678"}); err != nil {
		t.Fatal(err)
	}
	s.SetTester("signal", func(ctx context.Context, cfg, _ map[string]string) error {
		if cfg["api_url"] != "http://signal:8080" {
			t.Errorf("checked %v", cfg)
		}
		_, err := s.Set(ctx, "signal", map[string]string{"api_url": "http://other:8080"})
		return err
	})
	ok, _, err := s.Test(ctx, "signal")
	if err != nil || !ok {
		t.Fatalf("test: %v %v", ok, err)
	}
	v := view(t, s, "signal")
	if v.Config["api_url"] != "http://other:8080" || v.Status != "configured" {
		t.Fatalf("untested settings marked: %+v", v)
	}
}

// saveDuringReread runs a PUT the moment Test re-reads the row and hands Test the stale copy: the
// window between that read and a full-row save.
type saveDuringReread struct {
	*memConnectors
	gets  int
	atGet int
	put   func()
	ran   bool
}

func (r *saveDuringReread) Get(ctx context.Context, k string) (*domain.Connector, error) {
	r.gets++
	row, err := r.memConnectors.Get(ctx, k)
	if r.gets == r.atGet && r.put != nil {
		r.put()
		r.ran = true
	}
	return row, err
}

// Test records only the check result, as one compare-and-set: a PUT that lands between any read in
// Test and the write is never reverted.
func TestTestNeverRevertsASaveThatLandsBeforeTheWrite(t *testing.T) {
	for at := 1; at <= 4; at++ {
		s, mem := newConnSvc(t, true)
		ctx := context.Background()
		if _, err := s.Set(ctx, "signal", map[string]string{"api_url": "http://signal:8080", "number": "+31612345678"}); err != nil {
			t.Fatal(err)
		}
		wrap := &saveDuringReread{memConnectors: mem, atGet: at}
		s.repo = wrap
		wrap.put = func() {
			if _, err := s.Set(ctx, "signal", map[string]string{"api_url": "http://other:8080"}); err != nil {
				t.Error(err)
			}
		}
		s.SetTester("signal", func(context.Context, map[string]string, map[string]string) error { return nil })
		if _, _, err := s.Test(ctx, "signal"); err != nil {
			t.Fatal(err)
		}
		wrap.put = nil
		if !wrap.ran {
			continue // Test read the row fewer times
		}
		if v := view(t, s, "signal"); v.Config["api_url"] != "http://other:8080" {
			t.Fatalf("get %d: a PUT that succeeded was reverted by Test: %v", at, v.Config)
		}
	}
}

// sameSettings reports whether two stored rows hold the same settings (config and sealed secrets).
func sameSettings(a, b *domain.Connector) bool {
	return a != nil && b != nil && a.UpdatedAt.Equal(b.UpdatedAt) && maps.Equal(a.Config, b.Config) && bytes.Equal(a.SecretsSealed, b.SecretsSealed)
}
