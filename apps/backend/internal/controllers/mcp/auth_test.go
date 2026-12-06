package mcp

import (
	"context"
	"encoding/json"
	"io"
	"llm-wiki/apps/backend/internal/services"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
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
		Arguments: map[string]any{"action": string(ActionCreateActor), "actor": map[string]any{"display_name": "Alice", "kind": "person"}},
	})
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if res.IsError {
		b, _ := json.Marshal(res.Content)
		t.Fatalf("tool returned error without token arg: %s", b)
	}
}

// Schema quality guard: every tool's input schema must be usable by an AI
// client without reading source: snake_case property names, a description on
// every property, and no needlessly required fields.
func TestToolSchemasAreClientFriendly(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	server := mcpServerFactory(config.Config{AgentToken: "s3cret"}, logger, nil, nil, idSvc, nil)(nil)
	ct, st := mcpsdk.NewInMemoryTransports()
	ctx := context.Background()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Tools) == 0 {
		t.Fatal("no tools")
	}
	for _, tool := range res.Tools {
		raw, _ := json.Marshal(tool.InputSchema)
		var schema map[string]any
		if err := json.Unmarshal(raw, &schema); err != nil {
			t.Fatalf("%s: schema: %v", tool.Name, err)
		}
		if tool.Description == "" {
			t.Errorf("%s: missing tool description", tool.Name)
		}
		checkSchema(t, tool.Name, "", schema)
		if req, _ := schema["required"].([]any); len(req) > 0 {
			for _, r := range req {
				if r == "token" {
					t.Errorf("%s: token must not be required", tool.Name)
				}
			}
		}
	}
}

func checkSchema(t *testing.T, tool, path string, schema map[string]any) {
	t.Helper()
	props, _ := schema["properties"].(map[string]any)
	for name, p := range props {
		full := path + "." + name
		if name != strings.ToLower(name) || strings.ContainsAny(name, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
			t.Errorf("%s%s: property name must be snake_case", tool, full)
		}
		ps, _ := p.(map[string]any)
		if d, _ := ps["description"].(string); d == "" {
			t.Errorf("%s%s: missing description", tool, full)
		}
		if ps["type"] == "object" || ps["properties"] != nil {
			checkSchema(t, tool, full, ps)
		}
	}
}
