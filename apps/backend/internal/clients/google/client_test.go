package google

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Built at runtime so secret scanners do not flag the fake fixtures.
var (
	secret  = "fake-" + "client-value-xyz"
	refresh = "fake-" + "refresh-value-abc"
)

// fake serves both the token endpoint and the APIs.
func fake(t *testing.T, api http.HandlerFunc) (*Client, *int32) {
	t.Helper()
	var refreshes int32
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("grant_type") != "refresh_token" || r.Form.Get("refresh_token") != refresh ||
			r.Form.Get("client_id") != "cid" || r.Form.Get("client_secret") != secret {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		atomic.AddInt32(&refreshes, 1)
		w.Write([]byte(`{"access_token":"at-1","expires_in":3600,"token_type":"Bearer"}`))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-1" {
			t.Errorf("bad auth header %q", r.Header.Get("Authorization"))
		}
		api(w, r)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	c, err := New(Credentials{ClientID: "cid", ClientSecret: secret, RefreshToken: refresh})
	if err != nil {
		t.Fatal(err)
	}
	c.tokenURL = srv.URL + "/token"
	c.gmailBase = srv.URL + "/gmail/v1/users/me"
	c.calBase = srv.URL + "/calendar/v3"
	return c, &refreshes
}

func TestNewValidation(t *testing.T) {
	for _, c := range []Credentials{{}, {ClientID: "a", ClientSecret: "b"}, {ClientID: "a", RefreshToken: "c"}, {ClientSecret: "b", RefreshToken: "c"}} {
		if _, err := New(c); err == nil {
			t.Errorf("%+v: expected error", c)
		}
	}
}

func TestTokenCachedAndRefreshedOnExpiry(t *testing.T) {
	c, n := fake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"items":[]}`)) })
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := c.ListEvents(ctx, "primary", time.Now(), time.Now().Add(time.Hour), ""); err != nil {
			t.Fatal(err)
		}
	}
	if *n != 1 {
		t.Fatalf("refreshes = %d, want 1 (cached)", *n)
	}
	c.expiry = time.Now().Add(-time.Minute)
	c.ListEvents(ctx, "primary", time.Now(), time.Now().Add(time.Hour), "")
	if *n != 2 {
		t.Fatalf("refreshes = %d, want 2 after expiry", *n)
	}
}

func TestReauthRequired(t *testing.T) {
	c, _ := fake(t, nil)
	c.creds.RefreshToken = "revoked"
	_, err := c.ListEvents(context.Background(), "primary", time.Now(), time.Now(), "")
	if !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "revoked") {
		t.Error("error leaks credentials")
	}
}

func TestCalendarCRUD(t *testing.T) {
	var seen []string
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.EscapedPath())
		switch {
		case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/events"):
			q := r.URL.Query()
			if q.Get("singleEvents") != "true" || q.Get("q") != "dokter" || q.Get("timeMin") == "" || q.Get("timeMax") == "" {
				t.Errorf("query = %v", q)
			}
			w.Write([]byte(`{"items":[{"id":"e1","summary":"Dokter","start":{"dateTime":"2026-12-10T09:00:00+01:00"},"end":{"dateTime":"2026-12-10T10:00:00+01:00"}}]}`))
		case r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			var e Event
			json.Unmarshal(b, &e)
			if e.Summary != "Lunch" || e.Start.Date != "2026-12-28" {
				t.Errorf("event body = %s", b)
			}
			w.Write([]byte(`{"id":"new1","summary":"Lunch","start":{"date":"2026-12-28"},"end":{"date":"2026-12-29"}}`))
		case r.Method == "PATCH":
			w.Write([]byte(`{"id":"e1","summary":"Nieuw"}`))
		case r.Method == "DELETE":
			w.WriteHeader(http.StatusNoContent)
		}
	})
	ctx := context.Background()
	evs, err := c.ListEvents(ctx, "primary", time.Now(), time.Now().Add(24*time.Hour), "dokter")
	if err != nil || len(evs) != 1 || evs[0].Summary != "Dokter" {
		t.Fatalf("list = %v, %v", evs, err)
	}
	ev, err := c.CreateEvent(ctx, "primary", Event{Summary: "Lunch", Start: EventTime{Date: "2026-12-28"}, End: EventTime{Date: "2026-12-29"}})
	if err != nil || ev.ID != "new1" {
		t.Fatalf("create = %v, %v", ev, err)
	}
	if ev, err = c.UpdateEvent(ctx, "primary", "e1", map[string]any{"summary": "Nieuw"}); err != nil || ev.Summary != "Nieuw" {
		t.Fatalf("update = %v, %v", ev, err)
	}
	if err := c.DeleteEvent(ctx, "a@b.nl", "e1"); err != nil {
		t.Fatal(err)
	}
	if seen[len(seen)-1] != "DELETE /calendar/v3/calendars/a@b.nl/events/e1" && seen[len(seen)-1] != "DELETE /calendar/v3/calendars/a%40b.nl/events/e1" {
		t.Errorf("last = %s", seen[len(seen)-1])
	}
}

func TestIDsArePathEscaped(t *testing.T) {
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "..") && !strings.Contains(r.URL.EscapedPath(), "%2F") {
			t.Errorf("path traversal reached server: %s", r.URL.EscapedPath())
		}
		w.WriteHeader(http.StatusNoContent)
	})
	c.DeleteEvent(context.Background(), "primary", "../../x")
}

func TestGmailSearchGetDraftSend(t *testing.T) {
	var gotRaw []string
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/gmail/v1/users/me/threads":
			if r.URL.Query().Get("q") != "from:folkert" || r.URL.Query().Get("maxResults") != "5" {
				t.Errorf("q = %v", r.URL.Query())
			}
			w.Write([]byte(`{"threads":[{"id":"t1","snippet":"hoi"}]}`))
		case r.URL.Path == "/gmail/v1/users/me/messages/m1":
			w.Write([]byte(`{"id":"m1","threadId":"t1","snippet":"hoi","payload":{"headers":[{"name":"Subject","value":"Test"},{"name":"From","value":"f@x.nl"}]}}`))
		case r.URL.Path == "/gmail/v1/users/me/drafts" && r.Method == "POST":
			b, _ := io.ReadAll(r.Body)
			var d struct{ Message struct{ Raw string } }
			json.Unmarshal(b, &d)
			gotRaw = append(gotRaw, d.Message.Raw)
			w.Write([]byte(`{"id":"d1"}`))
		case r.URL.Path == "/gmail/v1/users/me/messages/send":
			b, _ := io.ReadAll(r.Body)
			var d struct{ Raw string }
			json.Unmarshal(b, &d)
			gotRaw = append(gotRaw, d.Raw)
			w.Write([]byte(`{"id":"sent1","threadId":"t9"}`))
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	ctx := context.Background()
	th, err := c.SearchThreads(ctx, "from:folkert", 5)
	if err != nil || len(th) != 1 || th[0].ID != "t1" {
		t.Fatalf("threads = %v, %v", th, err)
	}
	m, err := c.GetMessage(ctx, "m1")
	if err != nil || m.Header("subject") != "Test" || m.Header("From") != "f@x.nl" {
		t.Fatalf("msg = %+v, %v", m, err)
	}
	msg := Outgoing{To: []string{"a@b.nl"}, Subject: "Pannen", Body: "Hoi\nGroet"}
	if id, err := c.CreateDraft(ctx, msg); err != nil || id != "d1" {
		t.Fatalf("draft = %q, %v", id, err)
	}
	if id, err := c.SendMessage(ctx, msg); err != nil || id != "sent1" {
		t.Fatalf("send = %q, %v", id, err)
	}
	dec, _ := base64.URLEncoding.DecodeString(gotRaw[0])
	for _, want := range []string{"To: a@b.nl", "Subject: Pannen", "MIME-Version: 1.0", "Hoi\r\nGroet"} {
		if !strings.Contains(string(dec), want) {
			t.Errorf("raw missing %q:\n%s", want, dec)
		}
	}
}

func TestBuildRawRejectsHeaderInjectionAndNonASCIISubject(t *testing.T) {
	if _, err := buildRaw(Outgoing{To: []string{"a@b.nl\r\nBcc: x@y.nl"}, Subject: "s"}); err == nil {
		t.Error("CRLF in recipient accepted")
	}
	if _, err := buildRaw(Outgoing{To: []string{"a@b.nl"}, Subject: "s\nBcc: x"}); err == nil {
		t.Error("newline in subject accepted")
	}
	if _, err := buildRaw(Outgoing{Subject: "s"}); err == nil {
		t.Error("no recipient accepted")
	}
	raw, err := buildRaw(Outgoing{To: []string{"a@b.nl"}, Subject: "Café ☕", Body: "x"})
	if err != nil {
		t.Fatal(err)
	}
	dec, _ := base64.URLEncoding.DecodeString(raw)
	if !strings.Contains(string(dec), "Subject: =?utf-8?") {
		t.Errorf("subject not RFC2047 encoded:\n%s", dec)
	}
}

func TestAPIErrorsHaveNoSecrets(t *testing.T) {
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom at-1 "+secret, http.StatusInternalServerError)
	})
	_, err := c.SearchThreads(context.Background(), "x", 1)
	if err == nil || !strings.Contains(err.Error(), "500") || strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "at-1") {
		t.Fatalf("err = %v", err)
	}
	c2, _ := fake(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", http.StatusUnauthorized) })
	if _, err := c2.SearchThreads(context.Background(), "x", 1); !errors.Is(err, ErrReauthRequired) {
		t.Errorf("401 err = %v", err)
	}
	c3, _ := fake(t, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", http.StatusNotFound) })
	if _, err := c3.GetMessage(context.Background(), "zz"); !errors.Is(err, ErrNotFound) {
		t.Errorf("404 err = %v", err)
	}
}

func TestAuthURLAndExchange(t *testing.T) {
	u := AuthURL("cid", "http://127.0.0.1:5555/cb", "st", "chal")
	p, _ := url.Parse(u)
	q := p.Query()
	if q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("code_challenge") != "chal" ||
		q.Get("state") != "st" || !strings.Contains(q.Get("scope"), "gmail.modify") || !strings.Contains(q.Get("scope"), "auth/calendar") {
		t.Fatalf("url = %s", u)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.Form.Get("code") != "the-code" || r.Form.Get("code_verifier") != "ver" || r.Form.Get("grant_type") != "authorization_code" {
			http.Error(w, "bad", 400)
			return
		}
		w.Write([]byte(`{"access_token":"a","refresh_token":"R","expires_in":3600}`))
	}))
	defer srv.Close()
	rt, err := exchangeCode(context.Background(), srv.URL, "cid", "sec", "the-code", "ver", "http://127.0.0.1:5555/cb")
	if err != nil || rt != "R" {
		t.Fatalf("rt=%q err=%v", rt, err)
	}
	if _, err := exchangeCode(context.Background(), srv.URL, "cid", "sec", "wrong", "ver", "x"); err == nil {
		t.Error("expected error")
	}
}

func TestMoreErrorPaths(t *testing.T) {
	ctx := context.Background()
	// bad JSON from API
	c, _ := fake(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("nope")) })
	if _, err := c.SearchThreads(ctx, "x", 0); err == nil {
		t.Error("decode error expected")
	}
	if _, err := c.GetMessage(ctx, "m"); err == nil {
		t.Error("decode error expected")
	}
	if _, err := c.CreateEvent(ctx, "primary", Event{}); err == nil {
		t.Error("decode error expected")
	}
	if _, err := c.UpdateEvent(ctx, "primary", "e", nil); err == nil {
		t.Error("decode error expected")
	}
	if _, err := c.CreateDraft(ctx, Outgoing{To: []string{"a@b.nl"}, ThreadID: "t1"}); err == nil {
		t.Error("decode error expected")
	}
	if _, err := c.SendMessage(ctx, Outgoing{To: []string{"a@b.nl"}, ThreadID: "t1"}); err == nil {
		t.Error("decode error expected")
	}
	if _, err := c.CreateDraft(ctx, Outgoing{}); err == nil {
		t.Error("no recipient accepted")
	}
	if _, err := c.SendMessage(ctx, Outgoing{}); err == nil {
		t.Error("no recipient accepted")
	}
	// token endpoint failing with 500
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "x", 500) }))
	defer srv.Close()
	c2, _ := New(Credentials{ClientID: "a", ClientSecret: "b", RefreshToken: "c"})
	c2.tokenURL = srv.URL
	if _, err := c2.ListEvents(ctx, "primary", time.Now(), time.Now(), ""); err == nil || errors.Is(err, ErrReauthRequired) {
		t.Errorf("500 on token endpoint: %v", err)
	}
	// code exchange without refresh token
	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte(`{"access_token":"a"}`)) }))
	defer ok.Close()
	if _, err := exchangeCode(ctx, ok.URL, "a", "b", "c", "d", "e"); err == nil {
		t.Error("missing refresh token accepted")
	}
}
