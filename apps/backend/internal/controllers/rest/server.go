package rest

import (
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"llm-wiki/apps/backend/internal/config"
	mcpcontroller "llm-wiki/apps/backend/internal/controllers/mcp"
	"llm-wiki/apps/backend/internal/domain"
	"llm-wiki/apps/backend/internal/policy"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/webui"
)

type Server struct {
	cfg       config.Config
	logger    *slog.Logger
	ingestion *services.IngestionService
	searchSvc *services.SearchService
	syncSvc   *services.SyncService
	idSvc     *services.IdentityService
	timeSvc   *services.TimelineService
	graphSvc  *services.GraphService
	agents    *services.AgentService
	gateway   *services.GatewayService
	activity  *services.ActivityService

	projectSvc  *services.ProjectService
	taskSvc     *services.TaskService
	overviewSvc *services.OverviewService

	companySvc *services.CompanyService
	feedSvc    *services.FeedImportService

	connectorSvc *services.ConnectorService
	messageSvc   *services.MessageService
	signalReader *services.SignalReader
	whatsappSvc  *services.WhatsAppService
	signalLinker SignalLinker
	signalBridge mcpcontroller.SignalBridge
	haSync       HASyncMarks

	// webFS is the built web UI; nil means the bundle embedded in the binary.
	webFS fs.FS
}

// WithWebUI overrides the web UI bundle (tests, or a bundle from disk). Without it the
// bundle embedded by internal/webui is served.
func (s *Server) WithWebUI(fsys fs.FS) *Server {
	s.webFS = fsys
	return s
}

func (s *Server) webHandler() http.Handler {
	fsys := s.webFS
	if fsys == nil {
		fsys = webui.Embedded()
	}
	return webui.New(fsys, http.HandlerFunc(s.landing))
}

func NewServer(cfg config.Config, logger *slog.Logger, ingestion *services.IngestionService, searchSvc *services.SearchService, syncSvc *services.SyncService, idSvc *services.IdentityService, timeSvc *services.TimelineService, graphSvc *services.GraphService) *Server {
	return &Server{cfg: cfg, logger: logger, ingestion: ingestion, searchSvc: searchSvc, syncSvc: syncSvc, idSvc: idSvc, timeSvc: timeSvc, graphSvc: graphSvc}
}

func (s *Server) getGraph(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	data, err := s.graphSvc.GetGraph(r.Context())
	if err != nil {
		s.logger.Error("failed to get graph", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(data)
}

func (s *Server) getSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	query := r.URL.Query().Get("q")
	limitStr := r.URL.Query().Get("limit")
	limit := 10
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil {
			limit = l
		}
	}

	if query == "" {
		http.Error(w, "missing query", http.StatusBadRequest)
		return
	}

	if limit < 1 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	var kinds []string
	if k := r.URL.Query().Get("kinds"); k != "" {
		for _, kind := range strings.Split(k, ",") {
			kind = strings.TrimSpace(kind)
			switch kind {
			case domain.SearchKindZettel, domain.SearchKindTopic, domain.SearchKindSource, domain.SearchKindEvent, domain.SearchKindCompany:
				kinds = append(kinds, kind)
			default:
				http.Error(w, "unknown kind: use zettel, topic, source, event or company", http.StatusBadRequest)
				return
			}
		}
	}

	resp, err := s.searchSvc.Query(r.Context(), services.SearchOptions{Query: query, Limit: limit, Kinds: kinds})
	if err != nil {
		s.logger.Error("failed to search", "query", query, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	results := resp.Results
	// Filter by lifecycle if provided
	lifecycle := r.URL.Query().Get("lifecycle")
	if lifecycle != "" {
		filtered := make([]*domain.SearchResult, 0)
		for _, res := range results {
			if res.Lifecycle == lifecycle {
				filtered = append(filtered, res)
			}
		}
		results = filtered
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Search-Mode", resp.Mode)
	json.NewEncoder(w).Encode(results)
}

func (s *Server) getTimeline(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	startsAtStr := r.URL.Query().Get("starts_at")
	endsAtStr := r.URL.Query().Get("ends_at")
	limitStr := r.URL.Query().Get("limit")
	kind := r.URL.Query().Get("kind")

	var startsAt, endsAt *time.Time
	if startsAtStr != "" {
		t, _ := time.Parse(time.RFC3339, startsAtStr)
		startsAt = &t
	}
	if endsAtStr != "" {
		t, _ := time.Parse(time.RFC3339, endsAtStr)
		endsAt = &t
	}

	limit := 50
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil {
			limit = l
		}
	}

	events, err := s.timeSvc.FetchTimeline(r.Context(), startsAt, endsAt, limit)
	if err != nil {
		s.logger.Error("failed to get timeline", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	if kind != "" {
		filtered := make([]*domain.Event, 0)
		for _, e := range events {
			if string(e.Kind) == kind {
				filtered = append(filtered, e)
			}
		}
		events = filtered
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(events)
}

func (s *Server) getActors(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	limit := 100
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil {
			limit = l
		}
	}

	actors, err := s.idSvc.ListActors(r.Context(), limit)
	if err != nil {
		s.logger.Error("failed to list actors", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(actors)
}

func (s *Server) getTeams(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	limit := 100
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil {
			limit = l
		}
	}

	teams, err := s.idSvc.ListTeamsWithMembers(r.Context(), limit)
	if err != nil {
		s.logger.Error("failed to list teams", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(teams)
}

func (s *Server) getOrganizations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	limit := 100
	if lStr := r.URL.Query().Get("limit"); lStr != "" {
		if l, err := strconv.Atoi(lStr); err == nil {
			limit = l
		}
	}

	orgs, err := s.idSvc.ListOrganizations(r.Context(), limit)
	if err != nil {
		s.logger.Error("failed to list organizations", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(orgs)
}

func (s *Server) getZettel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/zettels/")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}

	z, err := s.syncSvc.GetZettel(r.Context(), id)
	if err != nil {
		s.logger.Error("failed to get zettel", "id", id, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if z == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(z)
}

func (s *Server) getEvent(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/events/")
	if id == "" {
		http.Error(w, "missing id", http.StatusBadRequest)
		return
	}

	e, err := s.timeSvc.GetEvent(r.Context(), id)
	if err != nil {
		s.logger.Error("failed to get event", "id", id, "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	if e == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(e)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.health)
	mux.Handle("/mcp", mcpcontroller.NewHandler(s.cfg, s.logger, s.ingestion, s.searchSvc, s.idSvc, s.timeSvc, s.mcpOptions()...))
	s.registerAgentRoutes(mux)
	s.registerTaskRoutes(mux)
	s.registerFeedRoutes(mux)
	s.registerConnectorRoutes(mux)
	s.registerMessageRoutes(mux)
	s.registerWhatsAppRoutes(mux)
	s.registerSignalRoutes(mux)
	s.registerHASyncRoutes(mux)

	// Every application route is behind the capability guard and audited;
	// only the web UI (static files), /healthz and /mcp's own auth are open.
	mux.HandleFunc("/api/v1/sync/operations", s.guard("kb.sync:write", s.syncOperations))
	mux.HandleFunc("/api/v1/sync/changes", s.guard("kb.sync:read", s.syncChanges))
	mux.HandleFunc("/api/v1/sync/bootstrap", s.guard("kb.sync:read", s.syncBootstrap))
	mux.HandleFunc("/api/v1/graph", s.guard("kb.graph:read", s.getGraph))
	mux.HandleFunc("/api/v1/search", s.guard("kb.search:read", s.getSearch))
	mux.HandleFunc("/api/v1/timeline", s.guard("kb.timeline:read", s.getTimeline))
	mux.HandleFunc("/api/v1/actors", s.guard("kb.identity:read", s.getActors))
	mux.HandleFunc("/api/v1/teams", s.guard("kb.identity:read", s.getTeams))
	mux.HandleFunc("/api/v1/organizations", s.guard("kb.identity:read", s.getOrganizations))
	mux.HandleFunc("/api/v1/zettels/", s.guard("kb.search:read", s.getZettel))
	mux.HandleFunc("/api/v1/events/", s.guard("kb.timeline:read", s.getEvent))
	mux.HandleFunc("/api/v1/activity", s.guard(policy.CapActivityRead, s.getActivity))
	mux.HandleFunc("/api//", s.notFound)

	// Catch-all: the web UI only gets what no route above claims ("/" is the least specific
	// pattern; everything under /api/ is already taken by "/api//"). It refuses /api, /mcp,
	// /oauth, /.well-known and /healthz itself, so those never become index.html. Without
	// an embedded bundle it answers "/" with the landing page and other paths with 404.
	mux.Handle("/", s.webHandler())

	return requestLogger(s.logger, mux)
}

const landingHTML = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>kbase</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:40rem;margin:3rem auto;padding:0 1rem}code,pre{background:#8881;padding:.1em .3em;border-radius:4px}pre{padding:.8em;overflow:auto}</style>
</head><body>
<h1>kbase</h1>
<p>Personal knowledge base. This is an MCP server for AI agents, not a web app.</p>
<ul>
<li>MCP endpoint: <code>/mcp</code> (Bearer token required)</li>
<li>Health: <code>/healthz</code></li>
</ul>
<h2>Use it from Claude Code</h2>
<pre>agent-clients/claude-code/install.sh
export NODE_EXTRA_CA_CERTS="$HOME/.claude/kbase-ca.crt"</pre>
<p>Then in any Claude Code session: <code>/kb save: ...</code> or <code>/kb what do I know about ...</code></p>
</body></html>
`

func (s *Server) landing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = w.Write([]byte(landingHTML))
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

func (s *Server) syncOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var batch domain.SyncBatch
	if err := json.NewDecoder(r.Body).Decode(&batch); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	results, err := s.syncSvc.ProcessBatch(r.Context(), batch)
	if err != nil {
		s.logger.Error("failed to process sync batch", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"results": results})
}

func (s *Server) syncChanges(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	cursor := r.URL.Query().Get("cursor")
	limitStr := r.URL.Query().Get("limit")
	limit := 100
	if limitStr != "" {
		if l, err := strconv.Atoi(limitStr); err == nil {
			limit = l
		}
	}

	changes, err := s.syncSvc.FetchChanges(r.Context(), cursor, limit)
	if err != nil {
		s.logger.Error("failed to fetch changes", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"changes": changes})
}

func (s *Server) syncBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	// Not implemented for now, but reserved for full database dump
	http.Error(w, "not implemented", http.StatusNotImplemented)
}

func (s *Server) notFound(w http.ResponseWriter, r *http.Request) {
	http.Error(w, "not found", http.StatusNotFound)
}

func requestLogger(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		logger.Info("request", "method", r.Method, "url", r.URL.String())
		next.ServeHTTP(w, r)
	})
}
