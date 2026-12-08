package rest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
)

// HASyncMarks is the part of the Home Assistant sync the owner acts on: items deleted on one side
// (never propagated) wait here until resolved.
type HASyncMarks interface {
	Marked(ctx context.Context) ([]*domain.HASyncItem, error)
	// Resolve settles a marked item: how is "recreate" (default), "unlink" or "complete".
	Resolve(ctx context.Context, kind, kbID, how string) error
}

// WithHASync enables the human-only endpoints that list and resolve marked sync items.
func (s *Server) WithHASync(h HASyncMarks) *Server {
	s.haSync = h
	return s
}

func (s *Server) registerHASyncRoutes(mux *http.ServeMux) {
	if s.haSync == nil || s.agents == nil || s.gateway == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/connectors/homeassistant/sync", s.withHuman(policy.CapConnectorsManage, s.haSyncMarked))
	mux.HandleFunc("POST /api/v1/connectors/homeassistant/sync/resolve", s.withHuman(policy.CapConnectorsManage, s.haSyncResolve))
}

type haSyncMarkView struct {
	Kind         string    `json:"kind"`
	KBID         string    `json:"kb_id"`
	HAEntity     string    `json:"ha_entity"`
	HAUID        string    `json:"ha_uid"`
	Title        string    `json:"title,omitempty"`
	State        string    `json:"state"`
	Note         string    `json:"note,omitempty"`
	LastSyncedAt time.Time `json:"last_synced_at"`
}

func (s *Server) haSyncMarked(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	items, err := s.haSync.Marked(r.Context())
	if err != nil {
		s.logger.Error("list marked sync items failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	out := make([]haSyncMarkView, 0, len(items))
	for _, it := range items {
		out = append(out, haSyncMarkView{Kind: it.Kind, KBID: it.KBID, HAEntity: it.HAEntity, HAUID: it.HAUID, Title: it.Title,
			State: it.State, Note: it.Note, LastSyncedAt: it.LastSyncedAt})
	}
	writeJSON(w, map[string]any{"marked": out})
}

func (s *Server) haSyncResolve(w http.ResponseWriter, r *http.Request, _ *domain.Agent) {
	var body struct {
		Kind    string `json:"kind"`
		KBID    string `json:"kb_id"`
		Resolve string `json:"resolve"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&body); err != nil ||
		(body.Kind != domain.HASyncTask && body.Kind != domain.HASyncEvent) || body.KBID == "" {
		http.Error(w, `kind ("task" or "event") and kb_id are required`, http.StatusBadRequest)
		return
	}
	err := s.haSync.Resolve(r.Context(), body.Kind, body.KBID, body.Resolve)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, services.ErrHASyncBusy):
		http.Error(w, services.ErrHASyncBusy.Error(), http.StatusConflict)
	case errors.Is(err, domain.ErrNotFound):
		http.Error(w, "sync item not found", http.StatusNotFound)
	case errors.Is(err, domain.ErrInvalidInput):
		http.Error(w, "sync item is not marked, or it cannot be resolved that way", http.StatusBadRequest)
	default:
		s.logger.Error("resolve sync item failed", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
	}
}
