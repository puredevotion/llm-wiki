package rest

import (
	"errors"
	"net/http"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

// WithWhatsApp enables the pairing endpoint and the kb.whatsapp MCP tool.
func (s *Server) WithWhatsApp(w *services.WhatsAppService) *Server {
	s.whatsappSvc = w
	return s
}

func (s *Server) registerWhatsAppRoutes(mux *http.ServeMux) {
	if s.whatsappSvc == nil || s.agents == nil || s.gateway == nil {
		return
	}
	// Human only: the QR links the number to this server, so no machine token may read it.
	mux.HandleFunc("GET /api/v1/connectors/whatsapp/qr", s.withHuman(policy.CapConnectorsManage, s.whatsappQR))
}

// whatsappQR proxies the bridge's pairing state. The QR code changes every few seconds and
// is a credential while valid, so nothing is cached here or by the browser.
func (s *Server) whatsappQR(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	p, err := s.whatsappSvc.Pairing(r.Context())
	if err != nil {
		if errors.Is(err, services.ErrNotConfigured) || errors.Is(err, services.ErrSecretKeyMissing) ||
			errors.Is(err, services.ErrSecretsUnreadable) || errors.Is(err, services.ErrInvalidConnectorConfig) {
			w.Header().Set("Cache-Control", "no-store")
			s.connectorError(w, err)
			return
		}
		// Bridge unreachable or it rejected our token; the cause may name the URL, never a secret.
		s.logger.Error("whatsapp bridge request failed", "error", err)
		w.Header().Set("Cache-Control", "no-store")
		http.Error(w, "whatsapp bridge unavailable", http.StatusBadGateway)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, p)
}
