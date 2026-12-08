package rest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"

	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/services"
)

// Capabilities guarding the feed and company routes (covered by kb.*).
const (
	capFeedsWrite     = "kb.feeds:write"
	capCompaniesRead  = "kb.companies:read"
	capTimelineRead   = "kb.timeline:read"
	maxFeedBodyBytes  = 2 << 20
	defaultEventLimit = 50
)

// WithFeeds enables the news feed import, company and project-events routes.
// Every route goes through the capability guard and audit.
func (s *Server) WithFeeds(companies *services.CompanyService, feeds *services.FeedImportService) *Server {
	s.companySvc, s.feedSvc = companies, feeds
	return s
}

func (s *Server) registerFeedRoutes(mux *http.ServeMux) {
	if s.companySvc == nil || s.feedSvc == nil {
		return
	}
	mux.HandleFunc("POST /api/v1/feeds/import", s.guard(capFeedsWrite, s.importFeed))
	mux.HandleFunc("GET /api/v1/companies", s.guard(capCompaniesRead, s.listCompanies))
	mux.HandleFunc("GET /api/v1/companies/{id}", s.guard(capCompaniesRead, s.getCompany))
	mux.HandleFunc("GET /api/v1/projects/{id}/events", s.guard(capTimelineRead, s.projectEvents))
	mux.HandleFunc("GET /api/v1/actors/{id}/events", s.guard(capTimelineRead, s.actorEvents))
}

// importFeed handles POST /api/v1/feeds/import (body: the feed payload,
// at most 2 MiB). Item errors are part of a 200 result; request errors are
// 400, an oversized body 413.
func (s *Server) importFeed(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFeedBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			http.Error(w, "request body larger than 2 MiB", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}
	payload, err := services.DecodeFeedPayload(raw)
	if err != nil {
		s.taskError(w, err)
		return
	}
	res, err := s.feedSvc.Import(r.Context(), payload)
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, res)
}

func (s *Server) listCompanies(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.companySvc.List(r.Context(), r.URL.Query().Get("q"), limit)
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, list)
}

func (s *Server) getCompany(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("events"))
	prof, err := s.companySvc.Get(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		s.taskError(w, err)
		return
	}
	writeJSON(w, prof)
}

func (s *Server) projectEvents(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = defaultEventLimit
	}
	list, err := s.feedSvc.ProjectEvents(r.Context(), r.PathValue("id"), limit)
	if err != nil {
		s.taskError(w, err)
		return
	}
	if list == nil {
		list = []*domain.Event{}
	}
	writeJSON(w, list)
}

// actorEvents handles GET /api/v1/actors/{id}/events?limit= : the timeline of a person (or team),
// newest first. An id that is neither a known actor nor a team is a 404.
func (s *Server) actorEvents(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = defaultEventLimit
	}
	known, err := s.knownActorOrTeam(r.Context(), id)
	if err != nil {
		s.logger.Error("failed to look up actor", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if !known {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	list, err := s.feedSvc.ActorEvents(r.Context(), id, limit)
	if err != nil {
		s.taskError(w, err)
		return
	}
	if list == nil {
		list = []*domain.Event{}
	}
	writeJSON(w, list)
}

func (s *Server) knownActorOrTeam(ctx context.Context, id string) (bool, error) {
	if s.idSvc == nil {
		return true, nil
	}
	actors, err := s.idSvc.ListActors(ctx, 1000)
	if err != nil {
		return false, err
	}
	for _, a := range actors {
		if a.ID == id {
			return true, nil
		}
	}
	teams, err := s.idSvc.ListTeams(ctx, 1000)
	if err != nil {
		return false, err
	}
	for _, t := range teams {
		if t.ID == id {
			return true, nil
		}
	}
	return false, nil
}
