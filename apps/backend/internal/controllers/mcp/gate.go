package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

// Gate enforces per-agent policy on every tool call through one middleware:
// authorize, then allow (run, audit), approve (park, audit) or deny (audit).
type Gate struct {
	Agents  *services.AgentService
	Gateway *services.GatewayService
}

// Option customises NewHandler and the server factory.
type Option func(*options)

type options struct{ gate *Gate }

// WithGate turns on per-agent authentication, policy, approvals and audit.
// Without it the handler keeps the legacy single shared bearer token.
func WithGate(g *Gate) Option { return func(o *options) { o.gate = g } }

func applyOptions(opts []Option) options {
	var o options
	for _, f := range opts {
		f(&o)
	}
	return o
}

type agentCtxKey struct{}

func withAgent(ctx context.Context, a *domain.Agent) context.Context {
	return context.WithValue(ctx, agentCtxKey{}, a)
}

func agentFrom(ctx context.Context) *domain.Agent {
	a, _ := ctx.Value(agentCtxKey{}).(*domain.Agent)
	return a
}

// requireAgent authenticates the bearer token as a named agent.
func requireAgent(agents *services.AgentService, logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		var agent *domain.Agent
		if ok && strings.EqualFold(scheme, "Bearer") {
			var err error
			if agent, err = agents.Authenticate(r.Context(), token); err != nil {
				logger.ErrorContext(r.Context(), "agent authentication failed", "error", err)
				http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		if agent == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="kbase"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(withAgent(withAuthenticated(r.Context()), agent)))
	})
}

// capabilityFor maps a tool call to the capability the policy is checked
// against. Unknown tools map to a name only a "*" grant can match.
func capabilityFor(tool string, args map[string]any) string {
	switch tool {
	case "kb.search":
		return "kb.search:read"
	case "kb.ingest_summary":
		return "kb.ingest:write"
	case "kb.manage_timeline":
		if a, _ := args["action"].(string); a == "get_timeline" {
			return "kb.timeline:read"
		}
		return "kb.timeline:write"
	case "kb.manage_identity":
		return "kb.identity:write"
	case "kb.list_approvals":
		return policy.CapApprovalsRead
	case "kb.decide_approval":
		return policy.CapApprovalsDecide
	case "kb.audit_log":
		return policy.CapAuditRead
	case "kb.manage_agents":
		return policy.CapAgentsAdmin
	}
	return "unmapped." + tool
}

// adminCapabilities cannot be parked for approval: the approver would be an
// admin tool call itself.
func isAdminCapability(c string) bool {
	switch c {
	case policy.CapApprovalsRead, policy.CapApprovalsDecide, policy.CapAuditRead, policy.CapAgentsAdmin:
		return true
	}
	return false
}

func toolError(msg string) *mcpsdk.CallToolResult {
	return &mcpsdk.CallToolResult{IsError: true, Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: msg}}}
}

func (g *Gate) middleware(logger *slog.Logger) mcpsdk.Middleware {
	return func(next mcpsdk.MethodHandler) mcpsdk.MethodHandler {
		return func(ctx context.Context, method string, req mcpsdk.Request) (mcpsdk.Result, error) {
			call, ok := req.(*mcpsdk.CallToolRequest)
			if method != "tools/call" || !ok || call.Params == nil {
				return next(ctx, method, req)
			}
			return g.gateCall(ctx, logger, next, method, req, call.Params)
		}
	}
}

func (g *Gate) gateCall(ctx context.Context, logger *slog.Logger, next mcpsdk.MethodHandler, method string, req mcpsdk.Request, p *mcpsdk.CallToolParamsRaw) (mcpsdk.Result, error) {
	agent := agentFrom(ctx)
	var args map[string]any
	_ = json.Unmarshal(p.Arguments, &args)
	capability := capabilityFor(p.Name, args)
	decision := g.Gateway.Authorize(agent, capability, args)
	if decision.Effect == policy.Approve && isAdminCapability(capability) {
		decision = policy.Decision{Effect: policy.Deny, Reason: fmt.Sprintf("capability %s cannot be queued for approval", capability)}
	}
	safeArgs := services.StripSecrets(p.Arguments)
	hash, summary := services.SummarizeArgs(safeArgs)
	entry := &domain.AuditEntry{
		Tool: p.Name, Capability: capability, Decision: decision.Effect.String(),
		ArgsHash: hash, ArgsSummary: summary, RequestID: services.NewRequestID(),
	}
	if agent != nil {
		entry.AgentID = agent.ID
	}
	record := func(result string) {
		entry.ResultStatus = result
		if err := g.Gateway.Record(ctx, entry); err != nil {
			logger.ErrorContext(ctx, "audit write failed", "error", err, "request_id", entry.RequestID)
		}
	}

	switch decision.Effect {
	case policy.Deny:
		record("denied")
		return toolError("denied: " + decision.Reason), nil
	case policy.Approve:
		a, err := g.Gateway.Park(ctx, agent, p.Name, capability, safeArgs)
		if err != nil {
			record("error")
			logger.ErrorContext(ctx, "failed to park approval", "error", err)
			return toolError("could not queue approval request"), nil
		}
		entry.ApprovalID = a.ID
		record("pending")
		body := map[string]any{
			"status": "pending_approval", "approval_id": a.ID, "capability": capability,
			"expires_at": a.ExpiresAt, "message": "This action needs approval. It will run once an admin approves it; poll kb.list_approvals or ask an admin.",
		}
		text, _ := json.Marshal(body)
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(text)}}, StructuredContent: body}, nil
	}

	res, err := next(ctx, method, req)
	status := "ok"
	if r, ok := res.(*mcpsdk.CallToolResult); err != nil || (ok && r != nil && r.IsError) {
		status = "error"
	}
	record(status)
	return res, err
}

// installGate registers the middleware and admin tools on a server.
func installGate(server *mcpsdk.Server, logger *slog.Logger, o options) {
	if o.gate == nil {
		return
	}
	server.AddReceivingMiddleware(o.gate.middleware(logger))
	registerAdminTools(server, o.gate)
}
