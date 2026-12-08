package connectors

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"llm-wiki/apps/backend/internal/controllers/rest"
	"llm-wiki/apps/backend/internal/services"
)

// The bridge is what main wires into the REST server (QR route and kb.signal tool).
var _ rest.SignalBridge = (*SignalBridge)(nil)

func signalServer(t *testing.T, sends *int32) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1/about":
			w.Write([]byte(`{"version":"0.102","mode":"normal"}`))
		case r.URL.Path == "/v1/accounts":
			w.Write([]byte(`["+31612345678"]`))
		case strings.HasPrefix(r.URL.Path, "/v1/receive/"):
			w.Write([]byte(`[{"envelope":{"sourceNumber":"+31600000001","dataMessage":{"message":"hi"}}}]`))
		case r.URL.Path == "/v1/qrcodelink":
			w.Write([]byte("\x89PNG\r\n\x1a\nxx"))
		case r.URL.Path == "/v2/send":
			atomic.AddInt32(sends, 1)
			w.WriteHeader(201)
			w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func creds(url string) CredentialsFunc {
	return func(context.Context, string) (map[string]string, map[string]string, error) {
		return map[string]string{"api_url": url, "number": "+31612345678"}, map[string]string{}, nil
	}
}

func TestSignalTester(t *testing.T) {
	var n int32
	srv := signalServer(t, &n)
	if err := Signal(context.Background(), map[string]string{"api_url": srv.URL, "number": "+31612345678"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := Signal(context.Background(), map[string]string{"api_url": "nope", "number": "+31612345678"}, nil); err == nil {
		t.Fatal("want error")
	}
	bad := httptest.NewServer(http.NotFoundHandler())
	defer bad.Close()
	if err := Signal(context.Background(), map[string]string{"api_url": bad.URL, "number": "+31612345678"}, nil); err == nil {
		t.Fatal("want error")
	}
	// The bridge is up but the number was never linked: the check must say so.
	err := Signal(context.Background(), map[string]string{"api_url": srv.URL, "number": "+31600000009"}, nil)
	if err == nil || !strings.Contains(err.Error(), "not linked") {
		t.Fatalf("unlinked number: %v", err)
	}
}

func TestSignalBridge(t *testing.T) {
	var n int32
	srv := signalServer(t, &n)
	b := NewSignalBridge(creds(srv.URL))
	ctx := context.Background()
	if s, err := b.Status(ctx); err != nil || s.Version != "0.102" {
		t.Fatalf("%v", err)
	}
	if m, err := b.Receive(ctx, 5, 1); err != nil || len(m) != 1 {
		t.Fatalf("%v", err)
	}
	if png, err := b.LinkQR(ctx); err != nil || len(png) == 0 {
		t.Fatalf("%v", err)
	}
	if err := b.Send(ctx, []string{"+31600000001"}, "hello"); err != nil || n != 1 {
		t.Fatalf("%v", err)
	}
}

func TestSignalBridgeRateLimit(t *testing.T) {
	var n int32
	srv := signalServer(t, &n)
	b := NewSignalBridge(creds(srv.URL))
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	ctx := context.Background()
	for i := 0; i < SignalSendsPerHour; i++ {
		if err := b.Send(ctx, []string{"+31600000001"}, "x"); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Send(ctx, []string{"+31600000001"}, "x"); !errors.Is(err, ErrSignalRateLimited) {
		t.Fatalf("%v", err)
	}
	if n != SignalSendsPerHour {
		t.Fatalf("sent %d", n)
	}
	now = now.Add(61 * time.Minute)
	if err := b.Send(ctx, []string{"+31600000001"}, "x"); err != nil {
		t.Fatalf("window should have passed: %v", err)
	}
	// Invalid sends do not consume the budget or reach the bridge.
	if err := b.Send(ctx, []string{"bad"}, "x"); err == nil {
		t.Fatal("want invalid")
	}
}

func TestSignalBridgeNotConfigured(t *testing.T) {
	b := NewSignalBridge(func(context.Context, string) (map[string]string, map[string]string, error) {
		return nil, nil, errors.New("connector is not configured")
	})
	ctx := context.Background()
	if _, err := b.Status(ctx); err == nil {
		t.Fatal("want error")
	}
	if _, err := b.Receive(ctx, 1, 1); err == nil {
		t.Fatal("want error")
	}
	if _, err := b.LinkQR(ctx); err == nil {
		t.Fatal("want error")
	}
	if err := b.Send(ctx, []string{"+31600000001"}, "x"); err == nil {
		t.Fatal("want error")
	}
}

// Sends the bridge rejects or never receives do not use up the hourly budget.
func TestSignalBridgeFailedSendsGiveTheSlotBack(t *testing.T) {
	var fail atomic.Bool
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			http.Error(w, "unregistered", http.StatusBadRequest)
			return
		}
		atomic.AddInt32(&n, 1)
		w.WriteHeader(201)
	}))
	t.Cleanup(srv.Close)
	b := NewSignalBridge(creds(srv.URL))
	ctx := context.Background()
	fail.Store(true)
	for i := 0; i < SignalSendsPerHour; i++ {
		if err := b.Send(ctx, []string{"+31600000001"}, "x"); err == nil || errors.Is(err, ErrSignalRateLimited) {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	fail.Store(false)
	if err := b.Send(ctx, []string{"+31600000001"}, "ok"); err != nil || n != 1 {
		t.Fatalf("a valid send after failed ones must go out: %v", err)
	}
}

// An invalid stored config is a configuration error, not an unavailable bridge.
func TestSignalBridgeConfigErrorsAreConfigErrors(t *testing.T) {
	b := NewSignalBridge(creds("not a url"))
	if _, err := b.LinkQR(context.Background()); !errors.Is(err, services.ErrInvalidConnectorConfig) {
		t.Fatalf("err = %v", err)
	}
}

// A send that may already have gone out keeps its slot: the hourly cap protects the account from a
// ban, so a timeout, a 5xx or a 400 for several recipients (partial delivery) counts as sent. Only
// definite rejections give it back.
func TestSignalBridgeKeepsTheSlotWhenTheSendMayHaveGoneOut(t *testing.T) {
	var status atomic.Int32
	var n int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&n, 1)
		w.WriteHeader(int(status.Load()))
	}))
	t.Cleanup(srv.Close)
	b := NewSignalBridge(creds(srv.URL))
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	ctx := context.Background()
	two := []string{"+31600000001", "+31600000002"}
	status.Store(http.StatusInternalServerError)
	for i := 0; i < 4; i++ {
		_ = b.Send(ctx, []string{"+31600000001"}, "x")
	}
	status.Store(http.StatusBadRequest)
	for i := 0; i < 4; i++ {
		_ = b.Send(ctx, two, "x")
	}
	// Definite rejections (single-recipient 400, 401) give the slot back.
	_ = b.Send(ctx, []string{"+31600000001"}, "x")
	status.Store(http.StatusUnauthorized)
	_ = b.Send(ctx, []string{"+31600000001"}, "x")
	status.Store(http.StatusCreated)
	for i := 0; i < 2; i++ {
		if err := b.Send(ctx, []string{"+31600000001"}, "x"); err != nil {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if err := b.Send(ctx, []string{"+31600000001"}, "x"); !errors.Is(err, ErrSignalRateLimited) {
		t.Fatalf("sends that may have gone out must count: %v", err)
	}
}

// A request that times out after the bridge got it keeps the slot.
func TestSignalBridgeTimeoutKeepsTheSlot(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) }) // runs first: lets the handlers return before Close waits
	b := NewSignalBridge(creds(srv.URL))
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	for i := 0; i < SignalSendsPerHour; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		_ = b.Send(ctx, []string{"+31600000001"}, "x")
		cancel()
	}
	if err := b.Send(context.Background(), []string{"+31600000001"}, "x"); !errors.Is(err, ErrSignalRateLimited) {
		t.Fatalf("timed-out sends must count: %v", err)
	}
}

// A bridge that refuses the connection never got the message: the slot comes back.
func TestSignalBridgeUnreachableGivesTheSlotBack(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	b := NewSignalBridge(creds(url))
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	for i := 0; i < SignalSendsPerHour+1; i++ {
		if err := b.Send(context.Background(), []string{"+31600000001"}, "x"); err == nil || errors.Is(err, ErrSignalRateLimited) {
			t.Fatalf("send %d: %v", i, err)
		}
	}
}
