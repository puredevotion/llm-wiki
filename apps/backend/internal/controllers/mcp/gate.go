package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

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

type options struct {
	gate     *Gate
	activity *services.ActivityService
	projects *services.ProjectService
	tasks    *services.TaskService

	companies *services.CompanyService
	feeds     *services.FeedImportService

	workspace *Workspace
	whatsapp  *whatsappOpt
	signal    SignalBridge
	signalMsg *services.SignalReader

	// internal marks the ungated server that runs approved calls; it is never exposed.
	internal bool
}

// withInternal marks the internal executor server.
func withInternal() Option { return func(o *options) { o.internal = true } }

// outboundServed reports whether tools that act on the outside world (mail, calendar, Signal) may
// be served: only behind the gate (grants, approvals, audit) or on the internal executor server.
// In legacy shared-token mode the shared token would bypass approvals.
func outboundServed(o options) bool { return o.gate != nil || o.internal }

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
	case "kb.manage_project":
		if a, _ := args["action"].(string); a == actionGet || a == actionList {
			return "kb.projects:read"
		}
		return "kb.projects:write"
	case "kb.manage_task":
		if a, _ := args["action"].(string); a == actionGet {
			return "kb.tasks:read"
		}
		return "kb.tasks:write"
	case "kb.list_tasks":
		return "kb.tasks:read"
	case "kb.signal":
		// The handler matches the raw action too: anything that is not exactly a
		// read action takes the stricter capability (fail closed).
		if a, _ := args["action"].(string); a == signalStatus || a == signalMessages {
			return policy.CapSignalRead
		}
		return "signal.send"
	case "kb.import_feed":
		return "kb.feeds:write"
	case "kb.manage_company":
		if a, _ := args["action"].(string); a == actionGet || a == actionList {
			return "kb.companies:read"
		}
		return "kb.companies:write"
	case "kb.whatsapp":
		if a, _ := args["action"].(string); a == waStatus || a == waMessages {
			return policy.CapWhatsAppRead
		}
		return "whatsapp.send" // send and anything unknown: the stricter capability
	case "kb.manage_identity":
		return "kb.identity:write"
	case "kb.mail", "kb.calendar":
		a, _ := args["action"].(string)
		return policy.WorkspaceCapability(tool, a)
	case "kb.activity":
		return policy.CapActivityRead
	case "kb.list_approvals":
		return policy.CapApprovalsRead
	case "kb.audit_log":
		return policy.CapAuditRead
	}
	return "unmapped." + tool
}

// adminCapabilities cannot be parked for approval: the approver would be an
// admin tool call itself.
func isAdminCapability(c string) bool { return policy.IsAdminCapability(c) }

// isReadCapability reports whether c is a read-only capability (":read"
// class).
func isReadCapability(c string) bool { return policy.IsReadCapability(c) }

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
	decision := policy.Floor(g.Gateway.Authorize(agent, capability, args), agent, capability, args)
	if decision.Effect == policy.Approve && isAdminCapability(capability) {
		decision = policy.Decision{Effect: policy.Deny, Reason: fmt.Sprintf("capability %s cannot be queued for approval", capability)}
	}
	// The summary records key names and value shapes only (credential keys
	// masked), never content.
	hash, summary := services.SummarizeArgs(p.Arguments)
	entry := &domain.AuditEntry{
		Tool: p.Name, Capability: capability, Decision: decision.Effect.String(),
		ArgsHash: hash, ArgsSummary: summary, RequestID: services.NewRequestID(),
	}
	if agent != nil {
		entry.AgentID = agent.ID
	}
	// Audit writes use a context that outlives the request, so a client
	// disconnect can never skip them. Each write is its own row (the log is
	// append-only); rows of one call share RequestID.
	auditCtx := context.WithoutCancel(ctx)
	// Services attribute what they record (domain events) to this agent and
	// request.
	if agent != nil {
		ctx = services.WithCall(ctx, services.CallInfo{AgentID: agent.ID, RequestID: entry.RequestID})
	}
	record := func(result string) error {
		row := *entry
		row.ID, row.CreatedAt, row.ResultStatus = "", time.Time{}, result
		if err := g.Gateway.Record(auditCtx, &row); err != nil {
			logger.ErrorContext(ctx, "audit write failed", "error", err, "request_id", entry.RequestID, "result", result)
			return err
		}
		return nil
	}

	switch decision.Effect {
	case policy.Deny:
		_ = record("denied")
		return toolError("denied: " + decision.Reason), nil
	case policy.Approve:
		if err := validateBeforePark(p.Name, p.Arguments); err != nil {
			_ = record("rejected_args")
			return toolError("refused: " + err.Error()), nil
		}
		a, err := g.Gateway.Park(ctx, agent, p.Name, capability, p.Arguments)
		if errors.Is(err, services.ErrCredentialArgs) {
			_ = record("rejected_credentials")
			return toolError("refused: " + err.Error()), nil
		}
		if err != nil {
			_ = record("error")
			logger.ErrorContext(ctx, "failed to park approval", "error", err)
			return toolError("could not queue approval request"), nil
		}
		entry.ApprovalID = a.ID
		_ = record("pending")
		body := map[string]any{
			"status": "pending_approval", "approval_id": a.ID, "capability": capability,
			"expires_at": a.ExpiresAt, "message": "This action needs approval. It runs only after a human approves it; you cannot approve it yourself.",
		}
		text, _ := json.Marshal(body)
		return &mcpsdk.CallToolResult{Content: []mcpsdk.Content{&mcpsdk.TextContent{Text: string(text)}}, StructuredContent: body}, nil
	}

	// Allowed: the attempt is on record before anything runs. Without it a
	// non-read call is refused (fail closed); reads may proceed.
	if err := record("attempt"); err != nil && !isReadCapability(capability) {
		return toolError("denied: audit log unavailable, refusing to run " + capability), nil
	}
	res, err := next(ctx, method, req)
	status := "ok"
	if r, ok := res.(*mcpsdk.CallToolResult); err != nil || (ok && r != nil && r.IsError) {
		status = "error"
	}
	_ = record(status)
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
