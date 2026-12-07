package rest

import (
	"encoding/json"
	"errors"
	"net/http"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

// WithConnectors enables the connected-accounts endpoints (human only).
func (s *Server) WithConnectors(c *services.ConnectorService) *Server {
	s.connectorSvc = c
	return s
}

func (s *Server) registerConnectorRoutes(mux *http.ServeMux) {
	if s.connectorSvc == nil || s.agents == nil || s.gateway == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/connectors", s.withHuman(policy.CapConnectorsManage, s.listConnectors))
	mux.HandleFunc("PUT /api/v1/connectors/{kind}", s.withHuman(policy.CapConnectorsManage, s.putConnector))
	mux.HandleFunc("DELETE /api/v1/connectors/{kind}", s.withHuman(policy.CapConnectorsManage, s.deleteConnector))
	mux.HandleFunc("POST /api/v1/connectors/{kind}/test", s.withHuman(policy.CapConnectorsManage, s.testConnector))
}

// connectorError maps service errors to HTTP. Secret values are never part of a message.
func (s *Server) connectorError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, services.ErrUnknownConnector):
		http.Error(w, "unknown connector", http.StatusNotFound)
	case errors.Is(err, services.ErrConnectorReadOnly), errors.Is(err, services.ErrNotConfigured):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, services.ErrInvalidConnectorConfig):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, services.ErrSecretKeyMissing):
		http.Error(w, err.Error(), http.StatusServiceUnavailable)
	case errors.Is(err, services.ErrSecretsUnreadable):
		http.Error(w, services.ErrSecretsUnreadable.Error(), http.StatusConflict)
	default:
		s.logger.Error("connector request failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}

func (s *Server) listConnectors(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	list, err := s.connectorSvc.List(r.Context())
	if err != nil {
		s.connectorError(w, err)
		return
	}
	writeJSON(w, list)
}

func (s *Server) putConnector(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	var body struct {
		Config map[string]string `json:"config"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	v, err := s.connectorSvc.Set(r.Context(), r.PathValue("kind"), body.Config)
	if err != nil {
		s.connectorError(w, err)
		return
	}
	writeJSON(w, v)
}

func (s *Server) deleteConnector(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	if err := s.connectorSvc.Delete(r.Context(), r.PathValue("kind")); err != nil {
		s.connectorError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) testConnector(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	ok, msg, err := s.connectorSvc.Test(r.Context(), r.PathValue("kind"))
	if err != nil {
		s.connectorError(w, err)
		return
	}
	writeJSON(w, map[string]any{"ok": ok, "message": msg})
}
