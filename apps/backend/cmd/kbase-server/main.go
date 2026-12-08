package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"llm-wiki/apps/backend/internal/clients/embeddings"
	"llm-wiki/apps/backend/internal/config"
	"llm-wiki/apps/backend/internal/connectors"
	"llm-wiki/apps/backend/internal/controllers/rest"
	"llm-wiki/apps/backend/internal/secretbox"
	"llm-wiki/apps/backend/internal/services"
	"llm-wiki/apps/backend/internal/storage/activity"
	"llm-wiki/apps/backend/internal/storage/graph"
	"llm-wiki/apps/backend/internal/storage/turso"
)

func main() {
	if err := run(); err != nil {
		slog.Error("application failed", "error", err)
		os.Exit(1)
	}
}

func run() error {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg := config.FromEnv()
	if err := cfg.Validate(); err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 1. Initialize Turso
	sqlStore, err := turso.NewStore(cfg.TursoDSN)
	if err != nil {
		return err
	}
	defer sqlStore.Close()

	migrationsPath := os.Getenv("KBASE_MIGRATIONS_PATH")
	if migrationsPath == "" {
		migrationsPath = "migrations"
	}
	// Apply pending migrations (schema_migrations). A failure is fatal: the
	// server must not run against a half-migrated schema.
	if err := sqlStore.MigrateDir(ctx, migrationsPath); err != nil {
		logger.Error("turso migration failed", "error", err)
		return fmt.Errorf("turso migration failed: %w", err)
	}
	logger.Info("turso migrated")

	// 2. Initialize Graph
	graphStore, err := graph.NewStoreWithOptions(cfg.GraphDBPath, graph.Options{
		BufferPoolBytes: cfg.GraphBufferPoolBytes,
		MaxThreads:      cfg.GraphMaxThreads,
		MaxDBBytes:      cfg.GraphMaxDBBytes,
	})
	if err != nil {
		return err
	}
	defer graphStore.Close()

	// Auto-migrate Graph
	if err := graphStore.Migrate(ctx); err != nil {
		logger.Warn("graph migration failed", "error", err)
	} else {
		logger.Info("graph migrated")
	}

	// 3. Initialize Services
	// Embeddings are an optional extra: without OPENAI_API_KEY the client stays
	// a nil interface, so ingestion, sync and search skip them silently and
	// search is keyword-only (the calling model supplies the semantics).
	var embeds embeddings.Client
	if cfg.OpenAIAPIKey != "" {
		embeds = embeddings.NewOpenAIClient(cfg.OpenAIAPIKey)
		logger.Info("embeddings enabled")
	}

	ingestion := services.NewIngestionService(
		sqlStore.Actors(),
		sqlStore.Sources(),
		sqlStore.Zettels(),
		sqlStore.Topics(),
		graphStore.Graph(),
		sqlStore.Operations(),
		sqlStore.Vectors(),
		embeds,
	)
	searchSvc := services.NewSearchService(sqlStore.Zettels(), sqlStore.Vectors(), embeds).WithIndex(sqlStore.SearchIndex())
	syncSvc := services.NewSyncService(sqlStore.Operations(), sqlStore.Zettels(), sqlStore.Topics(), sqlStore.Vectors(), sqlStore.Timeline(), sqlStore.Actors(), sqlStore.Identity(), embeds)
	idSvc := services.NewIdentityService(sqlStore.Actors(), sqlStore.Identity(), graphStore.Graph(), sqlStore.Operations())
	timeSvc := services.NewTimelineService(sqlStore.Timeline(), graphStore.Graph(), sqlStore.Operations()).WithEventLinks(sqlStore.EventLinks())
	graphSvc := services.NewGraphService(graphStore.Graph())

	humanToken := cfg.HumanBootstrapToken()
	if humanToken == "" {
		logger.Warn("KBASE_HUMAN_TOKEN unset, default or equal to KBASE_AGENT_TOKEN: no bootstrap human principal; approvals cannot be decided until a human agent exists")
	}
	// Event-driven activity: services write domain events to the outbox in the
	// same transaction as the audit/approval row; the projector below turns
	// them into timeline entries and graph edges.
	outbox := sqlStore.Events()
	agentSvc := services.NewAgentService(sqlStore.Agents(), cfg.AgentToken, services.WithHumanToken(humanToken),
		services.WithActors(sqlStore.Actors()), services.WithAgentEvents(sqlStore, outbox))
	if err := agentSvc.SyncBootstrapActors(ctx); err != nil {
		return fmt.Errorf("bootstrap actors: %w", err)
	}
	gatewaySvc := services.NewGatewayService(sqlStore.Approvals(), sqlStore.Audit()).WithEvents(sqlStore, outbox)
	ingestion.WithEvents(outbox)
	activitySvc := services.NewActivityService(activity.New(outbox, graphStore.Activity()))
	// Projects and tasks write task.* and project.* domain events to the same
	// outbox, in the same transaction as the write.
	taskEvents := services.WithDomainEvents(sqlStore, outbox)
	projectSvc := services.NewProjectService(sqlStore.Projects(), graphStore.Graph(), taskEvents)
	taskSvc := services.NewTaskService(sqlStore.Tasks(), graphStore.Graph(), taskEvents)
	overviewSvc := services.NewOverviewService(sqlStore.Tasks(), sqlStore.Projects(), sqlStore.Actors(), gatewaySvc.CountPending)
	// News feeds: company profiles and idempotent feed import (company.* and
	// feed.imported go to the same outbox, in the same transaction).
	companySvc := services.NewCompanyService(sqlStore.Companies(), sqlStore.EventLinks(), sqlStore.Timeline(), graphStore.Graph(), taskEvents)
	feedSvc := services.NewFeedImportService(companySvc, projectSvc, sqlStore.Timeline(), sqlStore.EventLinks(), sqlStore.Operations(), graphStore.Graph(), taskEvents)
	// Connected accounts. Secrets are sealed with KBASE_SECRET_KEY; without it they cannot be stored.
	var secretBox *secretbox.Box
	if cfg.SecretKey != "" {
		if secretBox, err = secretbox.FromBase64(cfg.SecretKey); err != nil {
			return fmt.Errorf("KBASE_SECRET_KEY: %w", err)
		}
	} else {
		logger.Warn("KBASE_SECRET_KEY unset: connector secrets cannot be stored")
	}
	connectorSvc := services.NewConnectorService(sqlStore.Connectors(), secretBox).WithEnvHomeAssistant(cfg.HAURL, cfg.HAToken)
	connectors.Register(connectorSvc)
	waSvc := services.NewWhatsAppService(connectorSvc)
	signalBridge := connectors.NewSignalBridge(connectorSvc.Credentials)
	// Contact discovery and the message store. When it runs, the poller is the only reader of
	// the Signal bridge (reading consumes there): it stores every message, creates a person for
	// every new author, and the agent reads the stored messages. Sent messages are recorded too.
	messageSvc := services.NewMessageService(sqlStore.Messages(), cfg.MessagesMax, cfg.OwnerNumber)
	var contactPoller *services.ContactPoller
	if cfg.ContactsPollInterval > 0 {
		waSvc.WithMessages(messageSvc)
		signalBridge.WithRecorder(messageSvc)
		contactSvc := services.NewContactService(sqlStore.Actors(), idSvc, cfg.OwnerNumber).WithLogger(logger)
		contactPoller = services.NewContactPoller(contactSvc, waSvc, signalBridge, messageSvc, cfg.OwnerNumber).WithLogger(logger)
	}
	server := rest.NewServer(cfg, logger, ingestion, searchSvc, syncSvc, idSvc, timeSvc, graphSvc).
		WithAgents(agentSvc, gatewaySvc).
		WithActivity(activitySvc).
		WithTasks(projectSvc, taskSvc, overviewSvc).
		WithFeeds(companySvc, feedSvc).
		WithConnectors(connectorSvc).
		WithWhatsApp(waSvc).
		WithSignal(signalBridge).
		WithMessages(messageSvc)
	if contactPoller != nil {
		server.WithSignalReader(services.NewSignalReader(messageSvc))
	}
	projector := services.NewProjector(outbox, timeSvc, graphStore.Graph(), agentSvc.Lookup, logger).
		WithActors(sqlStore.Actors()).WithInterval(cfg.ProjectorInterval)
	projectorDone := make(chan struct{})
	go func() {
		defer close(projectorDone)
		projector.Run(ctx)
	}()
	// Two-way sync of flagged tasks and calendar events with Home Assistant. A tick does nothing
	// while the homeassistant connector is not configured.
	haSync := services.NewHASyncService(connectorSvc, sqlStore.Tasks(), taskSvc, timeSvc, sqlStore.HASync()).
		WithEntities(cfg.HATodoLists, cfg.HACalendars)
	server.WithHASync(haSync)
	haSyncDone := make(chan struct{})
	go func() {
		defer close(haSyncDone)
		haSync.Run(ctx, cfg.HASyncInterval)
	}()
	contactsDone := make(chan struct{})
	go func() {
		defer close(contactsDone)
		if contactPoller != nil {
			contactPoller.Run(ctx, cfg.ContactsPollInterval)
		}
	}()
	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           server.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	go func() {
		logger.Info("backend listening", "addr", cfg.HTTPAddr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("backend stopped unexpectedly", "error", err)
			stop()
		}
	}()

	<-ctx.Done()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	err = httpServer.Shutdown(shutdownCtx)
	// The projector stops with ctx; wait so the stores are not closed under it.
	select {
	case <-projectorDone:
	case <-shutdownCtx.Done():
		logger.Warn("projector did not stop in time")
	}
	select {
	case <-haSyncDone:
	case <-shutdownCtx.Done():
		logger.Warn("home assistant sync did not stop in time")
	}
	select {
	case <-contactsDone:
	case <-shutdownCtx.Done():
		logger.Warn("contact discovery did not stop in time")
	}
	return err
}
