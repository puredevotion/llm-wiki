package mcp

import (
	"context"
	"encoding/json"
	"io"
	"llm-wiki/apps/backend/internal/services"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
)

func TestServerDoesNotExposeToken(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	server := mcpServerFactory(config.Config{AgentToken: "s3cret"}, logger, nil, nil, nil, nil)(nil)

	ct, st := mcpsdk.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatalf("server connect: %v", err)
	}
	defer ss.Close()
	client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer cs.Close()

	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	for _, tool := range res.Tools {
		if tool.Name == "kb.get_token" {
			t.Fatal("kb.get_token must not be exposed: it leaks the agent token to any caller")
		}
	}
}

func TestTokenValid(t *testing.T) {
	cases := []struct {
		name, provided, expected string
		want                     bool
	}{
		{"match", "abc", "abc", true},
		{"mismatch", "abd", "abc", false},
		{"empty provided", "", "abc", false},
		{"empty expected never valid", "", "", false},
		{"length differs", "abcd", "abc", false},
	}
	for _, c := range cases {
		if got := tokenValid(c.provided, c.expected); got != c.want {
			t.Errorf("%s: tokenValid(%q,%q)=%v want %v", c.name, c.provided, c.expected, got, c.want)
		}
	}
}

func TestRequireBearer(t *testing.T) {
	var sawAuthed bool
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuthed = authenticated(r.Context())
		w.WriteHeader(http.StatusOK)
	})
	h := requireBearer("s3cret", next)

	cases := []struct {
		name, header string
		wantCode     int
	}{
		{"missing header", "", http.StatusUnauthorized},
		{"wrong token", "Bearer nope", http.StatusUnauthorized},
		{"wrong scheme", "Basic s3cret", http.StatusUnauthorized},
		{"valid token", "Bearer s3cret", http.StatusOK},
	}
	for _, c := range cases {
		sawAuthed = false
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		if c.header != "" {
			req.Header.Set("Authorization", c.header)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.wantCode {
			t.Errorf("%s: code=%d want %d", c.name, rec.Code, c.wantCode)
		}
		if c.wantCode == http.StatusOK && !sawAuthed {
			t.Errorf("%s: handler did not see authenticated context", c.name)
		}
		if c.wantCode != http.StatusOK && sawAuthed {
			t.Errorf("%s: handler must not run", c.name)
		}
	}
	// An unset server token must fail closed, even for an empty bearer.
	closed := requireBearer("", next)
	req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer ")
	rec := httptest.NewRecorder()
	closed.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("empty server token must reject, got %d", rec.Code)
	}
}

func TestAuthorized(t *testing.T) {
	if authorized(context.Background(), "", "tok") {
		t.Error("no ctx auth and empty token must be rejected")
	}
	if !authorized(context.Background(), "tok", "tok") {
		t.Error("matching argument token must be accepted")
	}
	if !authorized(withAuthenticated(context.Background()), "", "tok") {
		t.Error("bearer-authenticated context must be accepted without argument token")
	}
}

type bearerRT struct{ token string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	if b.token != "" {
		r.Header.Set("Authorization", "Bearer "+b.token)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// End to end over real HTTP: a bearer-authenticated client can call a
// write tool without passing a token argument; an unauthenticated one cannot connect.
func TestMCPOverHTTPBearer(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	srv := httptest.NewServer(NewHandler(config.Config{AgentToken: "s3cret"}, logger, nil, nil, idSvc, nil))
	defer srv.Close()
	ctx := context.Background()

	bad := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil)
	if _, err := bad.Connect(ctx, &mcpsdk.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerRT{}}}, nil); err == nil {
		t.Fatal("connect without bearer must fail")
	}

	good := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil)
	cs, err := good.Connect(ctx, &mcpsdk.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerRT{"s3cret"}}}, nil)
	if err != nil {
		t.Fatalf("connect with bearer: %v", err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "kb.manage_identity",
		Arguments: map[string]any{"action": string(ActionCreateActor), "actor": map[string]any{"ID": "", "DisplayName": "Alice", "Kind": "person", "Metadata": map[string]any{}, "CreatedAt": "2026-01-01T00:00:00Z"}},
	})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if res.IsError {
		b, _ := json.Marshal(res.Content)
		t.Fatalf("tool returned error without token arg: %s", b)
	}
}
