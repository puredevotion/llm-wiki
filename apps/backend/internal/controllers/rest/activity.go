package rest

import (
	"net/http"
	"strconv"
	"time"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

// WithActivity enables GET /api/v1/activity and the kb.activity MCP tool.
func (s *Server) WithActivity(svc *services.ActivityService) *Server {
	s.activity = svc
	return s
}

// getActivity answers "who did what, when, connected to whom":
// GET /api/v1/activity?entity=&actor=&from=&to=&limit= . Times are RFC3339.
func (s *Server) getActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.activity == nil {
		http.Error(w, "activity unavailable", http.StatusServiceUnavailable)
		return
	}
	q := r.URL.Query()
	f := domain.EventFilter{Entity: q.Get("entity"), ActorID: q.Get("actor")}
	for _, p := range []struct {
		name string
		dst  **time.Time
	}{{"from", &f.From}, {"to", &f.To}} {
		if v := q.Get(p.name); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				http.Error(w, p.name+" must be an RFC3339 timestamp", http.StatusBadRequest)
				return
			}
			*p.dst = &t
		}
	}
	if f.From != nil && f.To != nil && f.To.Before(*f.From) {
		http.Error(w, "to must not be before from", http.StatusBadRequest)
		return
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			http.Error(w, "limit must be a non-negative integer", http.StatusBadRequest)
			return
		}
		f.Limit = n
	}
	out, err := s.activity.List(r.Context(), f)
	if err != nil {
		s.logger.Error("failed to query activity", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	writeJSON(w, out)
}
