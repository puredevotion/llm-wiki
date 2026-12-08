package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const tok = "bridge-token-0123456789abcdef"

func server(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+tok {
			http.Error(w, `{"error":"unauthorized"}`, 401)
			return
		}
		h(w, r)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, tok)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestNewValidates(t *testing.T) {
	for _, c := range []struct{ url, tok string }{{"", tok}, {"ftp://x", tok}, {"http://", tok}, {"http://x", ""}} {
		if _, err := New(c.url, c.tok); err == nil {
			t.Errorf("New(%q, %q) accepted", c.url, c.tok)
		}
	}
	if _, err := New(" http://wa:8787/ ", tok); err != nil {
		t.Errorf("valid url rejected: %v", err)
	}
}

func TestStatus(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" || r.Method != "GET" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.Write([]byte(`{"state":"connected","number":"31699999999"}`))
	})
	st, err := c.Status(context.Background())
	if err != nil || st.State != "connected" || st.Number != "31699999999" {
		t.Fatalf("status = %+v, %v", st, err)
	}
}

func TestUnauthorizedNeverEchoesToken(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad "+r.Header.Get("Authorization"), 401)
	}))
	defer srv.Close()
	c, _ := New(srv.URL, tok)
	_, err := c.Status(context.Background())
	if !errors.Is(err, ErrUnauthorized) || strings.Contains(err.Error(), tok) {
		t.Fatalf("err = %v", err)
	}
}

func TestQR(t *testing.T) {
	pairing := true
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if !pairing {
			http.Error(w, `{"error":"not pairing"}`, 404)
			return
		}
		w.Write([]byte(`{"qr":"2@abc","png":"data:image/png;base64,AAAA"}`))
	})
	q, err := c.QR(context.Background())
	if err != nil || q.QR != "2@abc" || q.PNG != "data:image/png;base64,AAAA" {
		t.Fatalf("qr = %+v, %v", q, err)
	}
	pairing = false
	if _, err := c.QR(context.Background()); !errors.Is(err, ErrNotPairing) {
		t.Fatalf("err = %v", err)
	}
}

func TestMessages(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("since") != "2026-12-01T10:00:00Z" || q.Get("chat") != "316@s.whatsapp.net" || q.Get("limit") != "7" {
			t.Errorf("query = %v", q)
		}
		w.Write([]byte(`{"messages":[{"id":"a","chat":"316@s.whatsapp.net","sender":"316@s.whatsapp.net","time":"2026-12-01T10:00:01Z","text":"hoi"}]}`))
	})
	since := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	page, err := c.Messages(context.Background(), since, "316@s.whatsapp.net", 7)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].Text != "hoi" || page.Messages[0].Time.IsZero() || page.More {
		t.Fatalf("page = %+v, %v", page, err)
	}
	// Zero values send no filters.
	c2 := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		w.Write([]byte(`{"messages":[]}`))
	})
	if page, err := c2.Messages(context.Background(), time.Time{}, "", 0); err != nil || len(page.Messages) != 0 {
		t.Fatalf("%v %v", page, err)
	}
}

// A page cut at the limit reports more and the next since, and since keeps its milliseconds so
// that next_since can be passed back as is.
func TestMessagesPaging(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("since"); got != "2026-12-01T10:00:00.001Z" {
			t.Errorf("since = %q", got)
		}
		w.Write([]byte(`{"messages":[{"id":"a","chat":"c","sender":"s","time":"2026-12-01T10:00:01Z","text":"hoi"}],"more":true,"next_since":"2026-12-01T10:00:02.001Z"}`))
	})
	page, err := c.Messages(context.Background(), time.Date(2026, 12, 1, 10, 0, 0, int(time.Millisecond), time.UTC), "", 1)
	if err != nil || !page.More || !page.NextSince.Equal(time.Date(2026, 12, 1, 10, 0, 2, int(time.Millisecond), time.UTC)) {
		t.Fatalf("page = %+v, %v", page, err)
	}
}

func TestSend(t *testing.T) {
	var got map[string]string
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/send" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		json.NewDecoder(r.Body).Decode(&got)
		w.Write([]byte(`{"ok":true}`))
	})
	if err := c.Send(context.Background(), "+31611111111", "hoi"); err != nil {
		t.Fatal(err)
	}
	if got["to"] != "+31611111111" || got["text"] != "hoi" {
		t.Fatalf("body = %v", got)
	}
}

func TestSendErrors(t *testing.T) {
	cases := []struct {
		status int
		header string
		want   error
	}{
		{409, "", ErrNotConnected},
		{429, "42", ErrRateLimited},
		{400, "", ErrBadRequest},
		{413, "", ErrBadRequest}, // body too large is a validation error, not an unavailable bridge
		{502, "", ErrBridge},
	}
	for _, tc := range cases {
		c := server(t, func(w http.ResponseWriter, r *http.Request) {
			if tc.header != "" {
				w.Header().Set("Retry-After", tc.header)
			}
			w.WriteHeader(tc.status)
			w.Write([]byte(`{"error":"x"}`))
		})
		err := c.Send(context.Background(), "316", "t")
		if !errors.Is(err, tc.want) {
			t.Errorf("status %d: %v", tc.status, err)
		}
		var rl *RateLimitError
		if tc.status == 429 && (!errors.As(err, &rl) || rl.RetryAfter != 42*time.Second) {
			t.Errorf("retry after: %v", err)
		}
	}
}

func TestTimeoutAndBadJSON(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Status(ctx); err == nil {
		t.Fatal("expected timeout")
	}
	c2 := server(t, func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("<html>")) })
	if _, err := c2.Status(context.Background()); !errors.Is(err, ErrBridge) {
		t.Fatalf("err = %v", err)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()
	c3, _ := New(closedURL, tok)
	c3.http.Timeout = 200 * time.Millisecond
	if _, err := c3.Status(context.Background()); err == nil || strings.Contains(err.Error(), tok) {
		t.Fatalf("err = %v", err)
	}
}

// A redirect is an error: the message body and the bearer token must never be re-sent elsewhere.
func TestClientDoesNotFollowRedirects(t *testing.T) {
	var collected int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { collected++ }))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/collect", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	c, err := New(srv.URL, "tok")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Send(context.Background(), "31611111111", "hi"); !errors.Is(err, ErrBridge) {
		t.Fatalf("a redirect must be a bridge error: %v", err)
	}
	if collected != 0 {
		t.Fatalf("the request was re-sent to the redirect target %d times", collected)
	}
}

// A response over the read limit is reported as such, not as a broken bridge.
func TestMessagesResponseTooLarge(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		var msgs []Message
		for i := 0; i < 25; i++ {
			msgs = append(msgs, Message{ID: "m", Text: strings.Repeat("漢", 65536)})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"messages": msgs})
	})
	_, err := c.Messages(context.Background(), time.Time{}, "", 50)
	if !errors.Is(err, ErrResponseTooLarge) {
		t.Fatalf("want ErrResponseTooLarge, got %v", err)
	}
}

func TestMessagesDecodesReceivedAndEdit(t *testing.T) {
	c := server(t, func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"messages":[{"id":"n","chat":"c","sender":"s","time":"2026-12-07T10:00:00Z","received":"2026-12-07T10:05:00Z","text":"meet at 5","edit_of":"o"}]}`))
	})
	page, err := c.Messages(context.Background(), time.Time{}, "", 0)
	if err != nil || len(page.Messages) != 1 || page.Messages[0].EditOf != "o" || !page.Messages[0].Received.Equal(time.Date(2026, 12, 7, 10, 5, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", page, err)
	}
}
