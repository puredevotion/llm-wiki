package rest

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

type agentHandler func(w http.ResponseWriter, r *http.Request, agent *domain.Agent)

// guard protects a plain handler with withCapability.
func (s *Server) guard(capability string, h http.HandlerFunc) http.HandlerFunc {
	return s.withCapability(capability, func(w http.ResponseWriter, r *http.Request, _ *domain.Agent) { h(w, r) })
}

func bearer(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	return token, ok && strings.EqualFold(scheme, "Bearer") && token != ""
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="kbase"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

// withCapability is the single REST guard. With per-agent identities it
// requires a bearer token of an agent whose grants allow capability outright
// (approve tier does not apply to REST: nothing is parked) and audits the
// call like the MCP gate: a denial row, or an attempt row before the handler
// runs (a non-read call is refused if that write fails) and a result row
// after. Without identities (legacy mode) it requires the shared
// KBASE_AGENT_TOKEN and fails closed when none is configured.
func (s *Server) withCapability(capability string, h agentHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token, ok := bearer(r)
		if s.agents == nil || s.gateway == nil {
			if !ok || s.cfg.AgentToken == "" || subtle.ConstantTimeCompare([]byte(token), []byte(s.cfg.AgentToken)) != 1 {
				unauthorized(w)
				return
			}
			h(w, r, nil)
			return
		}
		var agent *domain.Agent
		if ok {
			var err error
			if agent, err = s.agents.Authenticate(r.Context(), token); err != nil {
				s.logger.Error("agent authentication failed", "error", err)
				http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		if agent == nil {
			unauthorized(w)
			return
		}
		decision := policy.Evaluate(agent, capability, nil)
		if decision.Effect != policy.Allow {
			decision.Effect = policy.Deny
		}
		// Domain events written by the handler share the audit rows' request id.
		requestID := services.NewRequestID()
		r = r.WithContext(services.WithCall(r.Context(), services.CallInfo{AgentID: agent.ID, RequestID: requestID}))
		record := s.auditor(r, agent, capability, decision.Effect.String(), requestID)
		if decision.Effect != policy.Allow {
			_ = record("denied")
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if err := record("attempt"); err != nil && !strings.HasSuffix(capability, ":read") {
			http.Error(w, "audit log unavailable", http.StatusServiceUnavailable)
			return
		}
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h(sw, r, agent)
		result := "ok"
		if sw.status >= 400 {
			result = "error"
		}
		_ = record(result)
	}
}

// auditor returns a function that appends one audit row per call phase.
// Only query parameter names and value shapes are recorded, never bodies or
// values. Writes outlive the request context.
func (s *Server) auditor(r *http.Request, agent *domain.Agent, capability, decision, requestID string) func(result string) error {
	q := map[string]string{}
	for k := range r.URL.Query() {
		q[k] = r.URL.Query().Get(k)
	}
	raw, _ := json.Marshal(q)
	hash, summary := services.SummarizeArgs(raw)
	pattern := r.Pattern
	if _, rest, ok := strings.Cut(pattern, " "); ok {
		pattern = rest
	}
	base := domain.AuditEntry{AgentID: agent.ID, Tool: r.Method + " " + pattern, Capability: capability, Decision: decision,
		ArgsHash: hash, ArgsSummary: summary, RequestID: requestID}
	ctx := context.WithoutCancel(r.Context())
	return func(result string) error {
		row := base
		row.ResultStatus = result
		if err := s.gateway.Record(ctx, &row); err != nil {
			s.logger.Error("audit write failed", "error", err, "request_id", row.RequestID, "result", result)
			return err
		}
		return nil
	}
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}
