package rest

import (
	"errors"
	"net/http"

	"context"

	mcpcontroller "llm-wiki/apps/backend/internal/controllers/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

// SignalLinker fetches a fresh device-link QR (PNG) from the Signal bridge.
type SignalLinker interface {
	LinkQR(ctx context.Context) ([]byte, error)
}

// WithSignalLinker enables GET /api/v1/connectors/signal/qr (human only).
func (s *Server) WithSignalLinker(l SignalLinker) *Server {
	s.signalLinker = l
	return s
}

// SignalBridge is everything the Signal sidecar offers: the QR link for REST and the
// status/receive/send surface for the kb.signal MCP tool.
type SignalBridge interface {
	SignalLinker
	mcpcontroller.SignalBridge
}

// WithSignal enables both the QR route and the kb.signal MCP tool.
func (s *Server) WithSignal(b SignalBridge) *Server {
	s.signalLinker, s.signalBridge = b, b
	return s
}

func (s *Server) registerSignalRoutes(mux *http.ServeMux) {
	if s.signalLinker == nil || s.agents == nil || s.gateway == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/connectors/signal/qr", s.withHuman(policy.CapConnectorsManage, s.signalQR))
}

// signalQR proxies the link QR. Signal rotates the code on every request, so it is never cached.
func (s *Server) signalQR(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	png, err := s.signalLinker.LinkQR(r.Context())
	if err != nil {
		if errors.Is(err, services.ErrNotConfigured) {
			http.Error(w, "signal connector is not configured", http.StatusConflict)
			return
		}
		if errors.Is(err, services.ErrInvalidConnectorConfig) {
			http.Error(w, "signal connector settings are invalid: check the bridge URL and number", http.StatusBadRequest)
			return
		}
		if errors.Is(err, services.ErrSecretsUnreadable) {
			http.Error(w, services.ErrSecretsUnreadable.Error(), http.StatusConflict)
			return
		}
		if errors.Is(err, services.ErrSecretKeyMissing) {
			http.Error(w, "signal connector secrets cannot be read: KBASE_SECRET_KEY is not set", http.StatusServiceUnavailable)
			return
		}
		s.logger.Error("signal link qr failed", "error", err)
		http.Error(w, "signal bridge unavailable or already linked", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(png)
}
