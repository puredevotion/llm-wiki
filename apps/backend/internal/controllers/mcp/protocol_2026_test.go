package mcp

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/services"
)

const testToken = "s3cret"

func newTestServerURL(t *testing.T) string {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	srv := httptest.NewServer(NewHandler(config.Config{AgentToken: testToken}, logger, nil, nil, idSvc, nil))
	t.Cleanup(srv.Close)
	return srv.URL
}

// recordingRT records every response's Mcp-Session-Id header.
type recordingRT struct {
	mu       sync.Mutex
	sessions []string
}

func (r *recordingRT) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set("Authorization", "Bearer "+testToken)
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err == nil {
		r.mu.Lock()
		r.sessions = append(r.sessions, resp.Header.Get("Mcp-Session-Id"))
		r.mu.Unlock()
	}
	return resp, err
}

func connectNew(t *testing.T, url string, rt http.RoundTripper) *mcpsdk.ClientSession {
	t.Helper()
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).
		Connect(context.Background(), &mcpsdk.StreamableClientTransport{Endpoint: url, HTTPClient: &http.Client{Transport: rt}}, nil)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// The go-sdk client speaks 2026-07-28: no initialize handshake, no session id.
func TestStatelessHTTP_2026Client(t *testing.T) {
	url := newTestServerURL(t)
	rt := &recordingRT{}
	cs := connectNew(t, url, rt)
	ctx := context.Background()

	if v := cs.InitializeResult().ProtocolVersion; v != protocolVersion2026 {
		t.Fatalf("negotiated %q, want %q", v, protocolVersion2026)
	}
	res, err := cs.ListTools(ctx, nil)
	if err != nil || len(res.Tools) == 0 {
		t.Fatalf("list tools: %v %v", res, err)
	}
	if res.TTLMs <= 0 || res.CacheScope != "private" {
		t.Errorf("tools/list cache hints = %d/%q, want positive ttl and private", res.TTLMs, res.CacheScope)
	}
	d, err := cs.Discover(ctx, nil)
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	if len(d.SupportedVersions) == 0 || d.SupportedVersions[0] != protocolVersion2026 {
		t.Errorf("supported versions = %v", d.SupportedVersions)
	}
	if d.Capabilities == nil || d.Capabilities.Tools == nil {
		t.Errorf("discover capabilities missing tools: %+v", d.Capabilities)
	}
	if !strings.Contains(d.Instructions, "kb.search") {
		t.Errorf("discover instructions missing")
	}
	if d.TTLMs <= 0 {
		t.Errorf("discover ttl = %d", d.TTLMs)
	}
	call, err := cs.CallTool(ctx, &mcpsdk.CallToolParams{
		Name:      "kb.manage_identity",
		Arguments: map[string]any{"action": string(ActionCreateActor), "actor": map[string]any{"display_name": "Alice", "kind": "person"}},
	})
	if err != nil || call.IsError {
		t.Fatalf("call: %v %+v", err, call)
	}
	if call.StructuredContent == nil {
		t.Error("expected structuredContent")
	}
	rt.mu.Lock()
	defer rt.mu.Unlock()
	for _, s := range rt.sessions {
		if s != "" {
			t.Errorf("stateless server issued session id %q", s)
		}
	}
}

func post(t *testing.T, url, version, body string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Authorization", "Bearer "+testToken)
	if version != "" {
		req.Header.Set("MCP-Protocol-Version", version)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, string(b)
}

// Legacy clients (Claude Code today) still send initialize on 2025 revisions
// and must keep working against the sessionless server.
func TestStatelessHTTP_LegacyInitialize(t *testing.T) {
	url := newTestServerURL(t)
	for _, v := range []string{"2025-06-18", "2025-11-25"} {
		t.Run(v, func(t *testing.T) {
			resp, body := post(t, url, "", `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+v+`","capabilities":{},"clientInfo":{"name":"legacy","version":"1"}}}`)
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("initialize status %d: %s", resp.StatusCode, body)
			}
			if !strings.Contains(body, `"protocolVersion":"`+v+`"`) {
				t.Errorf("did not negotiate %s: %s", v, body)
			}
			if !strings.Contains(body, "llm-wiki") {
				t.Errorf("serverInfo missing: %s", body)
			}
			resp, body = post(t, url, v, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, "kb.search") {
				t.Fatalf("tools/list status %d: %s", resp.StatusCode, body)
			}
			resp, body = post(t, url, v, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kb.manage_identity","arguments":{"action":"create_actor","actor":{"display_name":"Bob","kind":"person"}}}}`)
			if resp.StatusCode != http.StatusOK || !strings.Contains(body, "structuredContent") {
				t.Fatalf("tools/call status %d: %s", resp.StatusCode, body)
			}
		})
	}
}

func TestStatelessHTTP_UnauthenticatedDiscoverRejected(t *testing.T) {
	url := newTestServerURL(t)
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"server/discover"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401", resp.StatusCode)
	}
}

// Sessionless: GET (the old standalone SSE stream) is not offered.
func TestStatelessHTTP_NoGetStream(t *testing.T) {
	url := newTestServerURL(t)
	req, _ := http.NewRequest(http.MethodGet, url, nil)
	req.Header.Set("Authorization", "Bearer "+testToken)
	req.Header.Set("Accept", "text/event-stream")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET status %d, want 405", resp.StatusCode)
	}
}

func listAllTools(t *testing.T) []*mcpsdk.Tool {
	t.Helper()
	cs := connectNew(t, newTestServerURL(t), &recordingRT{})
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Tools
}

func TestEveryToolHasAnnotationsAndOutputSchema(t *testing.T) {
	tools := listAllTools(t)
	want := map[string]bool{"kb.search": true, "kb.ingest_summary": true, "kb.manage_identity": true, "kb.manage_timeline": true}
	for _, tool := range tools {
		delete(want, tool.Name)
		if tool.OutputSchema == nil {
			t.Errorf("%s: missing outputSchema", tool.Name)
		}
		a := tool.Annotations
		if a == nil {
			t.Errorf("%s: missing annotations", tool.Name)
			continue
		}
		if a.Title == "" {
			t.Errorf("%s: missing annotation title", tool.Name)
		}
		if a.DestructiveHint == nil || a.OpenWorldHint == nil {
			t.Errorf("%s: destructive/openWorld hints must be explicit (spec defaults are true)", tool.Name)
			continue
		}
		if *a.OpenWorldHint {
			t.Errorf("%s: kb tools are a closed world", tool.Name)
		}
		if a.ReadOnlyHint && (*a.DestructiveHint || a.IdempotentHint != true) {
			t.Errorf("%s: read-only tool must be non-destructive and idempotent", tool.Name)
		}
		if tool.Name == "kb.search" && !a.ReadOnlyHint {
			t.Errorf("kb.search must be readOnly")
		}
		if tool.Name != "kb.search" && a.ReadOnlyHint {
			t.Errorf("%s writes and must not be readOnly", tool.Name)
		}
		if *a.DestructiveHint {
			t.Errorf("%s: kb tools are additive, not destructive", tool.Name)
		}
	}
	if len(want) > 0 {
		t.Errorf("tools missing from list: %v", want)
	}
}

func TestProtocolVersionsNarrowedToSupported(t *testing.T) {
	opts := serverOptions("hi")
	if opts.Instructions != "hi" || opts.SetCacheable == nil {
		t.Fatalf("bad options: %+v", opts)
	}
	for _, v := range opts.SupportedProtocolVersions {
		if v < "2025-03-26" {
			t.Errorf("advertises ancient version %s", v)
		}
	}
	if len(opts.SupportedProtocolVersions) == 0 || opts.SupportedProtocolVersions[0] != protocolVersion2026 {
		t.Errorf("versions = %v", opts.SupportedProtocolVersions)
	}
}

func TestUnsupportedProtocolVersionIsRejected(t *testing.T) {
	url := newTestServerURL(t)
	// A 2026-style request at a version we do not serve must fail with a
	// JSON-RPC error the client can renegotiate from, not hang or 500.
	resp, body := post(t, url, "2099-01-01", `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	if resp.StatusCode == http.StatusOK && !strings.Contains(body, `"error"`) {
		t.Fatalf("unsupported version accepted: %d %s", resp.StatusCode, body)
	}
}

// ---- input-required (MRTR) hook ----

type fakeGate struct {
	calls int
}

func (g *fakeGate) Check(ctx context.Context, call ToolCall) (*InputRequirement, error) {
	g.calls++
	if call.Name != "kb.manage_identity" {
		return nil, nil
	}
	if call.State == "" {
		return &InputRequirement{Requests: ApprovalRequest("approve?", "k"), State: "asked"}, nil
	}
	if !Approved(call.Responses, "k") {
		return nil, errors.New("denied by approver")
	}
	return nil, nil
}

func gatedFactory(gate InputGate) func(*http.Request) *mcpsdk.Server {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	idSvc := services.NewIdentityService(&mockActorRepo{}, &mockIdentityRepo{}, &mockGraphRepo{}, &mockOpRepo{})
	return func(r *http.Request) *mcpsdk.Server {
		s := mcpServerFactory(config.Config{AgentToken: testToken}, logger, nil, nil, idSvc, nil)(r)
		installInputGate(s, gate)
		return s
	}
}

func TestInputGateRoundTripOverStatelessHTTP(t *testing.T) {
	for _, action := range []string{"accept", "decline"} {
		t.Run(action, func(t *testing.T) {
			gate := &fakeGate{}
			srv := httptest.NewServer(requireBearer(testToken, mcpsdk.NewStreamableHTTPHandler(gatedFactory(gate), streamableOptions())))
			defer srv.Close()
			asked := 0
			client := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, &mcpsdk.ClientOptions{
				ElicitationHandler: func(ctx context.Context, req *mcpsdk.ElicitRequest) (*mcpsdk.ElicitResult, error) {
					asked++
					return &mcpsdk.ElicitResult{Action: action, Content: map[string]any{"approve": action == "accept"}}, nil
				},
			})
			cs, err := client.Connect(context.Background(), &mcpsdk.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerRT{testToken}}}, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer cs.Close()
			res, err := cs.CallTool(context.Background(), &mcpsdk.CallToolParams{
				Name:      "kb.manage_identity",
				Arguments: map[string]any{"action": string(ActionCreateActor), "actor": map[string]any{"display_name": "Alice", "kind": "person"}},
			})
			if asked != 1 {
				t.Fatalf("elicitation asked %d times, want 1", asked)
			}
			if action == "accept" && (err != nil || res.IsError) {
				t.Fatalf("approved call failed: %v %+v", err, res)
			}
			if action == "decline" && err == nil && !res.IsError {
				t.Fatalf("declined call must not succeed: %+v", res)
			}
		})
	}
}

func TestInputGatePassThroughAndNil(t *testing.T) {
	gate := &fakeGate{}
	srv := httptest.NewServer(requireBearer(testToken, mcpsdk.NewStreamableHTTPHandler(gatedFactory(gate), streamableOptions())))
	defer srv.Close()
	cs, err := mcpsdk.NewClient(&mcpsdk.Implementation{Name: "t", Version: "1"}, nil).
		Connect(context.Background(), &mcpsdk.StreamableClientTransport{Endpoint: srv.URL, HTTPClient: &http.Client{Transport: bearerRT{testToken}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	if _, err := cs.ListTools(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if gate.calls != 0 {
		t.Errorf("gate consulted for non tools/call: %d", gate.calls)
	}
	// nil gate installs nothing.
	s := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "x", Version: "1"}, nil)
	installInputGate(s, nil)
}

func TestApprovedHelper(t *testing.T) {
	if Approved(nil, "k") {
		t.Error("nil responses approved")
	}
	if Approved(mcpsdk.InputResponseMap{"k": &mcpsdk.ElicitResult{Action: "decline"}}, "k") {
		t.Error("decline approved")
	}
	if !Approved(mcpsdk.InputResponseMap{"k": &mcpsdk.ElicitResult{Action: "accept", Content: map[string]any{"approve": true}}}, "k") {
		t.Error("accept+true not approved")
	}
	if Approved(mcpsdk.InputResponseMap{"k": &mcpsdk.ElicitResult{Action: "accept", Content: map[string]any{"approve": false}}}, "k") {
		t.Error("accept+false approved")
	}
	if Approved(mcpsdk.InputResponseMap{"k": &mcpsdk.ListRootsResult{}}, "k") {
		t.Error("wrong type approved")
	}
}
