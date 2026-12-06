package mcp

import (
	"log/slog"
	"net/http"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/services"
)

func NewHandler(cfg config.Config, logger *slog.Logger, ingestion *services.IngestionService, searchSvc *services.SearchService, idSvc *services.IdentityService, timeSvc *services.TimelineService, opts ...Option) http.Handler {
	o := applyOptions(opts)
	handler := mcpsdk.NewStreamableHTTPHandler(mcpServerFactory(cfg, logger, ingestion, searchSvc, idSvc, timeSvc, opts...), streamableOptions())
	if o.gate == nil {
		return requireBearer(cfg.AgentToken, handler)
	}
	// Approved calls run through an internal, ungated server instance.
	o.gate.Gateway.SetAgentLookup(o.gate.Agents.Lookup)
	o.gate.Gateway.SetExecutor(newExecutor(mcpServerFactory(cfg, logger, ingestion, searchSvc, idSvc, timeSvc, WithActivity(o.activity)), cfg.AgentToken))
	return requireAgent(o.gate.Agents, logger, handler)
}

func mcpServerFactory(cfg config.Config, logger *slog.Logger, ingestion *services.IngestionService, searchSvc *services.SearchService, idSvc *services.IdentityService, timeSvc *services.TimelineService, opts ...Option) func(r *http.Request) *mcpsdk.Server {
	return func(r *http.Request) *mcpsdk.Server {
		server := mcpsdk.NewServer(&mcpsdk.Implementation{Name: "llm-wiki", Version: "0.1.0"}, serverOptions(serverInstructions))
		registerSearchTool(server, logger, searchSvc)
		registerIngestTool(server, logger, ingestion, cfg.AgentToken)
		registerIdentityTools(server, logger, idSvc, cfg.AgentToken)
		registerTimelineTools(server, logger, timeSvc, cfg.AgentToken)
		registerActivityTool(server, logger, applyOptions(opts).activity)
		installGate(server, logger, applyOptions(opts))
		return server
	}
}

const serverInstructions = `Personal knowledge base ("kb"). Pick the tool by intent:
- Look something up, recall a decision, find notes: kb.search {query, limit?}.
- Save what was discussed or decided in this conversation: kb.ingest_summary {project, participants[], topics[], timestamp (RFC3339), summary, conclusions[]}. Write a self-contained summary; do not paste raw transcripts.
- Record a dated thing (meeting, milestone, task, decision, log) or ask "what happened between X and Y": kb.manage_timeline (record_event / get_timeline / relate_event).
- Add or link people, agents and teams: kb.manage_identity (create_actor / create_team / add_member / set_manager).
Timestamps are RFC3339, for example 2026-12-06T10:00:00Z. IDs are optional on create and returned in the result.
A call may return status "pending_approval" with an approval_id: it is queued, not failed, and runs only after a human approves it outside MCP; you cannot approve it yourself. kb.list_approvals shows its status if you hold that grant. A "denied:" error means your agent has no grant for that capability; do not retry it.`
