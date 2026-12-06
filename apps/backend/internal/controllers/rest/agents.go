package rest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	mcpcontroller "llm-wiki/apps/backend/internal/controllers/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

// WithAgents enables per-agent identities, policy, approvals and audit on the
// MCP endpoint and exposes the approval and audit REST endpoints.
func (s *Server) WithAgents(agents *services.AgentService, gateway *services.GatewayService) *Server {
	s.agents, s.gateway = agents, gateway
	return s
}

func (s *Server) mcpOptions() []mcpcontroller.Option {
	if s.agents == nil || s.gateway == nil {
		return nil
	}
	return []mcpcontroller.Option{mcpcontroller.WithGate(&mcpcontroller.Gate{Agents: s.agents, Gateway: s.gateway})}
}

func (s *Server) registerAgentRoutes(mux *http.ServeMux) {
	if s.agents == nil || s.gateway == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/approvals", s.withCapability(policy.CapApprovalsRead, s.listApprovals))
	mux.HandleFunc("POST /api/v1/approvals/{id}/decision", s.withCapability(policy.CapApprovalsDecide, s.decideApproval))
	mux.HandleFunc("GET /api/v1/audit", s.withCapability(policy.CapAuditRead, s.listAudit))
	// Agent management is REST-only and human-only.
	mux.HandleFunc("GET /api/v1/agents", s.withHuman(policy.CapAgentsManage, s.listAgents))
	mux.HandleFunc("POST /api/v1/agents", s.withHuman(policy.CapAgentsManage, s.createAgent))
	mux.HandleFunc("POST /api/v1/agents/{id}/revoke", s.withHuman(policy.CapAgentsManage, s.revokeAgent))
}

// withHuman is withCapability restricted to human principals.
func (s *Server) withHuman(capability string, h agentHandler) http.HandlerFunc {
	return s.withCapability(capability, func(w http.ResponseWriter, r *http.Request, agent *domain.Agent) {
		if !agent.IsHuman() {
			http.Error(w, "forbidden: human principal required", http.StatusForbidden)
			return
		}
		h(w, r, agent)
	})
}

type agentHandler func(w http.ResponseWriter, r *http.Request, agent *domain.Agent)

// withCapability requires a bearer token of an agent whose grants allow
// capability outright (approve tier does not apply to admin endpoints).
func (s *Server) withCapability(capability string, h agentHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		var agent *domain.Agent
		if ok && strings.EqualFold(scheme, "Bearer") {
			var err error
			if agent, err = s.agents.Authenticate(r.Context(), token); err != nil {
				s.logger.Error("agent authentication failed", "error", err)
				http.Error(w, "authentication unavailable", http.StatusServiceUnavailable)
				return
			}
		}
		if agent == nil {
			w.Header().Set("WWW-Authenticate", `Bearer realm="kbase"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if policy.Evaluate(agent, capability, nil).Effect != policy.Allow {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h(w, r, agent)
	}
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) listApprovals(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.gateway.ListApprovals(r.Context(), domain.ApprovalStatus(r.URL.Query().Get("status")), limit)
	if err != nil {
		s.logger.Error("failed to list approvals", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if list == nil {
		list = []*domain.Approval{}
	}
	writeJSON(w, list)
}

func (s *Server) decideApproval(w http.ResponseWriter, r *http.Request, agent *domain.Agent) {
	var body struct {
		Decision string `json:"decision"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil || (body.Decision != "approve" && body.Decision != "deny") {
		http.Error(w, `decision must be "approve" or "deny"`, http.StatusBadRequest)
		return
	}
	a, err := s.gateway.Decide(r.Context(), agent, r.PathValue("id"), body.Decision == "approve")
	switch {
	case errors.Is(err, services.ErrApprovalNotFound):
		http.Error(w, "approval not found", http.StatusNotFound)
	case errors.Is(err, services.ErrSelfApproval), errors.Is(err, services.ErrNotHuman):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, services.ErrNotPending):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		s.logger.Error("failed to decide approval", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	default:
		writeJSON(w, a)
	}
}

func (s *Server) listAudit(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	entries, err := s.gateway.ListAudit(r.Context(), r.URL.Query().Get("agent_id"), limit)
	if err != nil {
		s.logger.Error("failed to list audit log", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if entries == nil {
		entries = []*domain.AuditEntry{}
	}
	writeJSON(w, entries)
}

func (s *Server) listAgents(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	list, err := s.agents.List(r.Context())
	if err != nil {
		s.logger.Error("failed to list agents", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, list)
}

func (s *Server) agentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, services.ErrAgentAdminForbidden), errors.Is(err, services.ErrGrantExceedsCreator):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, services.ErrInvalidAgent):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, services.ErrAgentNotFound):
		http.Error(w, "agent not found", http.StatusNotFound)
	default:
		s.logger.Error("agent management failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

// createAgent returns the new agent and its bearer token. The token is shown
// once and never stored.
func (s *Server) createAgent(w http.ResponseWriter, r *http.Request, creator *domain.Agent) {
	var req services.NewAgent
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	a, token, err := s.agents.Create(r.Context(), creator, req)
	if err != nil {
		s.agentError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusCreated)
	_ = json.NewEncoder(w).Encode(map[string]any{"agent": a, "token": token})
}

func (s *Server) revokeAgent(w http.ResponseWriter, r *http.Request, actor *domain.Agent) {
	if err := s.agents.Revoke(r.Context(), actor, r.PathValue("id")); err != nil {
		s.agentError(w, err)
		return
	}
	writeJSON(w, map[string]string{"status": "revoked"})
}
