package mcp

import (
	"log/slog"
	"net/http"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/services"
)

func NewHandler(cfg config.Config, logger *slog.Logger, ingestion *services.IngestionService, searchSvc *services.SearchService, idSvc *services.IdentityService, timeSvc *services.TimelineService) http.Handler {
	return requireBearer(cfg.AgentToken, mcpsdk.NewStreamableHTTPHandler(mcpServerFactory(cfg, logger, ingestion, searchSvc, idSvc, timeSvc), nil))
}

func mcpServerFactory(cfg config.Config, logger *slog.Logger, ingestion *services.IngestionService, searchSvc *services.SearchService, idSvc *services.IdentityService, timeSvc *services.TimelineService) func(r *http.Request) *mcpsdk.Server {
	return func(r *http.Request) *mcpsdk.Server {
		server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "llm-wiki", Version: "0.1.0"}, &mcpsdk.ServerOptions{Instructions: serverInstructions})
		registerSearchTool(server, logger, searchSvc)
		registerIngestTool(server, logger, ingestion, cfg.AgentToken)
		registerIdentityTools(server, logger, idSvc, cfg.AgentToken)
		registerTimelineTools(server, logger, timeSvc, cfg.AgentToken)
		return server
	}
}

const serverInstructions = `Personal knowledge base ("kb"). Pick the tool by intent:
- Look something up, recall a decision, find notes: kb.search {query, limit?}.
- Save what was discussed or decided in this conversation: kb.ingest_summary {project, participants[], topics[], timestamp (RFC3339), summary, conclusions[]}. Write a self-contained summary; do not paste raw transcripts.
- Record a dated thing (meeting, milestone, task, decision, log) or ask "what happened between X and Y": kb.manage_timeline (record_event / get_timeline / relate_event).
- Add or link people, agents and teams: kb.manage_identity (create_actor / create_team / add_member / set_manager).
Timestamps are RFC3339, for example 2026-12-06T10:00:00Z. IDs are optional on create and returned in the result.`
