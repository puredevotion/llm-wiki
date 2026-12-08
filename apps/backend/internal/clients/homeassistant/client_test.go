package homeassistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const testToken = "super-secret-token"

func newTestClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := New(srv.URL+"/", testToken)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewValidation(t *testing.T) {
	for name, tc := range map[string]struct{ url, token string }{
		"no url":     {"", "t"},
		"no token":   {"http://ha:8123", ""},
		"bad scheme": {"ftp://ha", "t"},
		"no host":    {"http://", "t"},
	} {
		if _, err := New(tc.url, tc.token); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func TestSendsBearerTokenAndDecodes(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("missing bearer token")
		}
		if r.URL.Path != "/api/config" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Write([]byte(`{"location_name":"Thuis","version":"2026.12.0","state":"RUNNING","time_zone":"Europe/Amsterdam"}`))
	})
	cfg, err := c.Config(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LocationName != "Thuis" || cfg.Version != "2026.12.0" || cfg.State != "RUNNING" {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestStatesAndState(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/states":
			w.Write([]byte(`[{"entity_id":"light.kitchen","state":"on","attributes":{"brightness":200},"last_changed":"2026-12-07T10:00:00+00:00"},{"entity_id":"sensor.temp","state":"21.5","attributes":{}}]`))
		case "/api/states/light.kitchen":
			w.Write([]byte(`{"entity_id":"light.kitchen","state":"on","attributes":{"friendly_name":"Keuken"}}`))
		case "/api/states/light.nope":
			http.Error(w, `{"message":"Entity not found."}`, http.StatusNotFound)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	ctx := context.Background()
	all, err := c.States(ctx)
	if err != nil || len(all) != 2 {
		t.Fatalf("States = %v, %v", all, err)
	}
	if all[0].Domain() != "light" || all[1].Domain() != "sensor" {
		t.Errorf("domains = %s %s", all[0].Domain(), all[1].Domain())
	}
	s, err := c.State(ctx, "light.kitchen")
	if err != nil || s.State != "on" || s.Attributes["friendly_name"] != "Keuken" {
		t.Fatalf("State = %+v, %v", s, err)
	}
	if _, err := c.State(ctx, "light.nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("want ErrNotFound, got %v", err)
	}
}

func TestStatesByDomain(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"entity_id":"light.a","state":"on"},{"entity_id":"sensor.b","state":"1"},{"entity_id":"light.c","state":"off"}]`))
	})
	got, err := c.StatesByDomain(context.Background(), "light")
	if err != nil || len(got) != 2 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestRejectsUnsafeIdentifiers(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("request must not be sent for %s", r.URL.Path)
	})
	ctx := context.Background()
	for _, id := range []string{"", "light", "light.", ".kitchen", "light/../config", "Light.Kitchen", "light.kitchen?x=1", "light.kit chen"} {
		if _, err := c.State(ctx, id); err == nil {
			t.Errorf("State(%q): expected error", id)
		}
	}
	if _, err := c.CallService(ctx, "light/../x", "turn_on", nil); err == nil {
		t.Error("unsafe domain accepted")
	}
	if _, err := c.CallService(ctx, "light", "turn on", nil); err == nil {
		t.Error("unsafe service accepted")
	}
}

func TestCallService(t *testing.T) {
	var gotBody map[string]any
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/services/light/turn_on" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &gotBody)
		w.Write([]byte(`[{"entity_id":"light.kitchen","state":"on"}]`))
	})
	changed, err := c.CallService(context.Background(), "light", "turn_on", map[string]any{"entity_id": "light.kitchen", "brightness": 100})
	if err != nil {
		t.Fatal(err)
	}
	if gotBody["entity_id"] != "light.kitchen" {
		t.Errorf("body = %v", gotBody)
	}
	if len(changed) != 1 || changed[0].EntityID != "light.kitchen" {
		t.Errorf("changed = %v", changed)
	}
}

func TestServices(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"domain":"light","services":{"turn_on":{"name":"Turn on","description":"x"},"turn_off":{}}}]`))
	})
	svcs, err := c.Services(context.Background())
	if err != nil || len(svcs) != 1 || svcs[0].Domain != "light" || len(svcs[0].Services) != 2 {
		t.Fatalf("svcs = %+v, %v", svcs, err)
	}
}

func TestErrors(t *testing.T) {
	for status, want := range map[int]error{401: ErrUnauthorized, 403: ErrUnauthorized, 404: ErrNotFound} {
		c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "nope", status) })
		_, err := c.Config(context.Background())
		if !errors.Is(err, want) {
			t.Errorf("status %d: got %v, want %v", status, err, want)
		}
	}
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom "+testToken, http.StatusInternalServerError)
	})
	_, err := c.Config(context.Background())
	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("expected 500 error, got %v", err)
	}
	if strings.Contains(err.Error(), testToken) {
		t.Error("error must never contain the token")
	}
	bad := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("not json")) })
	if _, err := bad.Config(context.Background()); err == nil {
		t.Error("expected decode error")
	}
}

func TestUnreachableErrorHasNoToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	c, _ := New(srv.URL, testToken)
	srv.Close() // nothing listens any more: connection refused
	_, err := c.Config(context.Background())
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("err = %v", err)
	}
}

func TestErrorPropagation(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", http.StatusInternalServerError) })
	ctx := context.Background()
	if _, err := c.States(ctx); err == nil {
		t.Error("States: expected error")
	}
	if _, err := c.StatesByDomain(ctx, "light"); err == nil {
		t.Error("StatesByDomain: expected error")
	}
	if _, err := c.StatesByDomain(ctx, "li/ght"); err == nil {
		t.Error("StatesByDomain: unsafe domain accepted")
	}
	if _, err := c.Services(ctx); err == nil {
		t.Error("Services: expected error")
	}
	if _, err := c.CallService(ctx, "light", "turn_on", nil); err == nil {
		t.Error("CallService: expected error")
	}
	if err := c.Ping(ctx); err == nil {
		t.Error("Ping: expected error")
	}
	if _, err := c.CallService(ctx, "light", "turn_on", map[string]any{"x": make(chan int)}); err == nil {
		t.Error("CallService: unencodable data accepted")
	}
}

func TestCallServiceNilDataSendsEmptyObject(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.TrimSpace(string(b)) != "{}" {
			t.Errorf("body = %q", b)
		}
		w.Write([]byte(`[]`))
	})
	if _, err := c.CallService(context.Background(), "script", "turn_on", nil); err != nil {
		t.Fatal(err)
	}
}

func TestPing(t *testing.T) {
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Write([]byte(`{"message":"API running."}`))
	})
	if err := c.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// A redirect is never followed: the token would be re-sent (in clear on an https to http hop on the
// same host) and a 307/308 would replay a service call.
func TestRefusesRedirects(t *testing.T) {
	var followed bool
	var srvURL string
	c := newTestClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/x" {
			followed = true
			return
		}
		http.Redirect(w, r, srvURL+"/x", http.StatusFound)
	})
	srvURL = c.base
	if _, err := c.States(context.Background()); err == nil {
		t.Fatal("a 302 must be an error")
	}
	if followed {
		t.Fatal("redirect followed with the bearer token")
	}
}
