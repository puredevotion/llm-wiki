package gcalendar

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func testKey(t *testing.T) (*rsa.PrivateKey, string) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	return k, string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

func keyJSON(t *testing.T, pemKey string) []byte {
	b, _ := json.Marshal(map[string]string{"type": "service_account", "client_email": "kbase@proj.iam.gserviceaccount.com", "private_key": pemKey})
	return b
}

func fake(t *testing.T, api http.HandlerFunc) (*Client, *int32) {
	t.Helper()
	priv, pemKey := testKey(t)
	var tokens int32
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			http.Error(w, "bad grant", 400)
			return
		}
		parts := strings.Split(r.Form.Get("assertion"), ".")
		if len(parts) != 3 {
			http.Error(w, "bad jwt", 400)
			return
		}
		var claims map[string]any
		cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
		json.Unmarshal(cb, &claims)
		if claims["iss"] != "kbase@proj.iam.gserviceaccount.com" || claims["scope"] != Scope || claims["aud"] == "" {
			http.Error(w, "bad claims", 400)
			return
		}
		sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
		if err := verify(&priv.PublicKey, parts[0]+"."+parts[1], sig); err != nil {
			http.Error(w, "bad signature", 400)
			return
		}
		atomic.AddInt32(&tokens, 1)
		w.Write([]byte(`{"access_token":"at-1","expires_in":3600}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-1" {
			t.Errorf("auth = %q", r.Header.Get("Authorization"))
		}
		api(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(keyJSON(t, pemKey))
	if err != nil {
		t.Fatal(err)
	}
	c.tokenURL = srv.URL + "/token"
	c.base = srv.URL + "/calendar/v3"
	return c, &tokens
}

func TestNewValidation(t *testing.T) {
	_, pemKey := testKey(t)
	for name, in := range map[string][]byte{
		"not json":  []byte("x"),
		"no email":  []byte(`{"private_key":"x"}`),
		"no key":    []byte(`{"client_email":"a@b"}`),
		"bad pem":   []byte(`{"client_email":"a@b","private_key":"nope"}`),
		"wrong typ": []byte(`{"type":"authorized_user","client_email":"a@b","private_key":` + string(mustJSON(pemKey)) + `}`),
	} {
		if _, err := New(in); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
}

func mustJSON(v any) []byte { b, _ := json.Marshal(v); return b }

func TestTokenCachedAndRefreshed(t *testing.T) {
	c, n := fake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"items":[]}`)) })
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := c.ListEvents(ctx, "primary", time.Now(), time.Now().Add(time.Hour), ""); err != nil {
			t.Fatal(err)
		}
	}
	if *n != 1 {
		t.Fatalf("tokens = %d", *n)
	}
	c.expiry = time.Now().Add(-time.Minute)
	c.ListEvents(ctx, "primary", time.Now(), time.Now().Add(time.Hour), "")
	if *n != 2 {
		t.Fatalf("tokens = %d after expiry", *n)
	}
}

func TestCRUD(t *testing.T) {
	var last string
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		last = r.Method + " " + r.URL.EscapedPath()
		switch r.Method {
		case "GET":
			q := r.URL.Query()
			if q.Get("singleEvents") != "true" || q.Get("q") != "dokter" || q.Get("timeMin") == "" {
				t.Errorf("q = %v", q)
			}
			w.Write([]byte(`{"items":[{"id":"e1","summary":"Dokter","start":{"dateTime":"2026-12-10T09:00:00+01:00"},"end":{"dateTime":"2026-12-10T10:00:00+01:00"}}]}`))
		case "POST":
			b, _ := io.ReadAll(r.Body)
			var e Event
			json.Unmarshal(b, &e)
			if e.Summary != "Lunch" || e.Start.Date != "2026-12-28" {
				t.Errorf("body = %s", b)
			}
			w.Write([]byte(`{"id":"new1","summary":"Lunch"}`))
		case "PATCH":
			w.Write([]byte(`{"id":"e1","summary":"Nieuw"}`))
		case "DELETE":
			w.WriteHeader(204)
		}
	})
	ctx := context.Background()
	evs, err := c.ListEvents(ctx, "primary", time.Now(), time.Now().Add(time.Hour), "dokter")
	if err != nil || len(evs) != 1 || evs[0].Summary != "Dokter" {
		t.Fatalf("list = %v %v", evs, err)
	}
	ev, err := c.CreateEvent(ctx, "primary", Event{Summary: "Lunch", Start: EventTime{Date: "2026-12-28"}, End: EventTime{Date: "2026-12-29"}})
	if err != nil || ev.ID != "new1" {
		t.Fatalf("create = %v %v", ev, err)
	}
	if ev, err = c.UpdateEvent(ctx, "primary", "e1", map[string]any{"summary": "Nieuw"}); err != nil || ev.Summary != "Nieuw" {
		t.Fatalf("update = %v %v", ev, err)
	}
	if err := c.DeleteEvent(ctx, "me@x.nl", "e1"); err != nil {
		t.Fatal(err)
	}
	if last != "DELETE /calendar/v3/calendars/me@x.nl/events/e1" && last != "DELETE /calendar/v3/calendars/me%40x.nl/events/e1" {
		t.Errorf("last = %s", last)
	}
}

func TestListCalendars(t *testing.T) {
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/calendar/v3/users/me/calendarList" {
			t.Errorf("path = %s", r.URL.Path)
		}
		w.Write([]byte(`{"items":[{"id":"me@x.nl","summary":"Thijs","accessRole":"writer"}]}`))
	})
	cals, err := c.ListCalendars(context.Background())
	if err != nil || len(cals) != 1 || cals[0].AccessRole != "writer" {
		t.Fatalf("cals = %v %v", cals, err)
	}
}

func TestIDsPathEscaped(t *testing.T) {
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.EscapedPath(), "%2F") {
			t.Errorf("not escaped: %s", r.URL.EscapedPath())
		}
		w.WriteHeader(204)
	})
	c.DeleteEvent(context.Background(), "primary", "../../x")
}

func TestErrorsLeakNothing(t *testing.T) {
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom at-1 PRIVATE", 500) })
	_, err := c.ListEvents(context.Background(), "primary", time.Now(), time.Now(), "")
	if err == nil || !strings.Contains(err.Error(), "500") || strings.Contains(err.Error(), "at-1") || strings.Contains(err.Error(), "PRIVATE") {
		t.Fatalf("err = %v", err)
	}
	for status, want := range map[int]error{401: ErrUnauthorized, 403: ErrUnauthorized, 404: ErrNotFound} {
		c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", status) })
		if _, err := c.ListEvents(context.Background(), "primary", time.Now(), time.Now(), ""); !errors.Is(err, want) {
			t.Errorf("%d: %v", status, err)
		}
	}
	bad, _ := fake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("nope")) })
	if _, err := bad.ListEvents(context.Background(), "p", time.Now(), time.Now(), ""); err == nil {
		t.Error("decode error expected")
	}
	if _, err := bad.CreateEvent(context.Background(), "p", Event{}); err == nil {
		t.Error("decode error expected")
	}
	if _, err := bad.UpdateEvent(context.Background(), "p", "e", nil); err == nil {
		t.Error("decode error expected")
	}
	if _, err := bad.ListCalendars(context.Background()); err == nil {
		t.Error("decode error expected")
	}
}

func TestTokenEndpointFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 400) }))
	defer srv.Close()
	_, pemKey := testKey(t)
	c, _ := New(keyJSON(t, pemKey))
	c.tokenURL = srv.URL
	if _, err := c.ListEvents(context.Background(), "p", time.Now(), time.Now(), ""); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v", err)
	}
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) }))
	defer srv2.Close()
	c.tokenURL = srv2.URL
	if _, err := c.ListEvents(context.Background(), "p", time.Now(), time.Now(), ""); err == nil || errors.Is(err, ErrUnauthorized) {
		t.Errorf("err = %v", err)
	}
}
