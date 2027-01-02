package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	funnelbarn "github.com/webwiebe/funnelbarn/sdks/go"
	bb "github.com/wiebe-xyz/bugbarn-go"
	"github.com/wiebe-xyz/bugbarn/internal/alert"
	"github.com/wiebe-xyz/bugbarn/internal/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/detect"
	"github.com/wiebe-xyz/bugbarn/internal/digest"
	"github.com/wiebe-xyz/bugbarn/internal/domainevents"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/ingestproc"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
	"github.com/wiebe-xyz/bugbarn/internal/monitorwatch"
	"github.com/wiebe-xyz/bugbarn/internal/mutqueue"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/retention"
	"github.com/wiebe-xyz/bugbarn/internal/selflog"
	"github.com/wiebe-xyz/bugbarn/internal/service/detectionrules"
	logsvc "github.com/wiebe-xyz/bugbarn/internal/service/logs"
	monitorsvc "github.com/wiebe-xyz/bugbarn/internal/service/monitors"
	"github.com/wiebe-xyz/bugbarn/internal/sessionstore"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
	"github.com/wiebe-xyz/bugbarn/internal/telemetry"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
	"github.com/wiebe-xyz/bugbarn/internal/worker"
)

// The writer's phases, in the order run calls them: open storage, start the
// background jobs, build the API server, serve until the context ends.

// writerStorage is what the writer opens before anything runs: the database,
// the on-disk event spool and the queue of admin mutations.
type writerStorage struct {
	store    *storage.Store
	spool    *spool.Spool
	mutQueue *mutqueue.Queue
	logger   *slog.Logger
}

// openWriterStorage opens the database, compacts it when asked, and opens the
// spool and the mutation queue. On an error it closes what it already opened.
func openWriterStorage(cfg config.Config, logger *slog.Logger) (*writerStorage, error) {
	store, err := storage.Open(cfg.DBPath)
	if err != nil {
		return nil, err
	}
	ws := &writerStorage{store: store, logger: logger}
	// Event sampling bounds what a single runaway fingerprint can cost. The
	// writer is the only process that persists events, so this is the only place
	// it needs setting.
	store.SetSampleAfter(int64(cfg.EventSampleAfter))
	if cfg.Compact.OnStart {
		compactStorage(context.Background(), store, cfg, logger)
	}

	if ws.spool, err = spool.NewWithLimit(cfg.SpoolDir, cfg.MaxSpoolBytes); err != nil {
		ws.Close()
		return nil, err
	}
	if ws.mutQueue, err = mutqueue.New(cfg.SpoolDir); err != nil {
		ws.Close()
		return nil, err
	}
	return ws, nil
}

// Close releases what openWriterStorage opened, the queue and the spool first
// and the database last. The final checkpoint runs before the store closes, so
// a clean shutdown folds the WAL back into the main database file.
func (w *writerStorage) Close() {
	if w.mutQueue != nil {
		w.mutQueue.Close()
	}
	if w.spool != nil {
		w.spool.Close()
	}
	w.store.FinalCheckpoint(w.logger)
	w.store.Close()
}

// backgroundJobs is what startBackgroundJobs hands to the later phases: the
// pieces the API server is wired to, and the group the jobs run in.
type backgroundJobs struct {
	wg sync.WaitGroup
	// logger reports to BugBarn itself once self-reporting is on, so every
	// phase after the jobs uses this one.
	logger          *slog.Logger
	selfReporting   bool
	status          *worker.Status
	telemetry       *telemetry.Ingester
	closeTelemetry  func()
	heldReplayer    *ingestproc.Replayer
	engine          *detect.Engine
	monitorReporter *monitorwatch.Reporter
	// mails is the one mail budget every mail path of the process shares.
	mails *mailbudget.Budget
}

// digestConfig is the digest configuration with the process's mail budget
// attached. The budget is built after the config is loaded, so it joins here.
func digestConfig(cfg config.Config, mails *mailbudget.Budget) digest.Config {
	d := cfg.Digest
	d.MailBudget = mails
	return d
}

// startBackgroundJobs starts every writer-only loop: the checkpoint, the alert
// evaluator, the spool worker, digests, analytics, retention, telemetry, the
// detections, monitors, silence rules and the Redis consumer. The mail budget
// it builds travels in jobs.mails to the API server.
func startBackgroundJobs(ctx context.Context, cfg config.Config, ws *writerStorage, logHandler slog.Handler, logger *slog.Logger) *backgroundJobs {
	store := ws.store
	// Nothing else checkpoints the WAL: sqliteDSN sets wal_autocheckpoint(0),
	// and Litestream — which used to own checkpointing — is gone. Without this
	// loop the WAL grows without bound and every write slows down as it walks
	// an ever-larger WAL index.
	go store.RunPeriodicCheckpoint(ctx, cfg.WAL.CheckpointInterval, storage.CheckpointPolicy{
		TruncateEvery:       cfg.WAL.TruncateEvery,
		TruncateBusyTimeout: cfg.WAL.TruncateBusyTimeout,
		WALSize:             storage.WALFileSize(cfg.DBPath),
		WarnBytes:           cfg.WAL.WarnBytes,
	}, logger)

	eventPub, mails := wireAlerting(cfg, store, logger)
	jobs := &backgroundJobs{logger: logger, mails: mails}
	jobs.logger, jobs.selfReporting = startReporting(cfg, logHandler, logger)
	logger = jobs.logger

	jobs.status = worker.NewStatus()
	startSpoolWorker(ctx, cfg, ws, eventPub, jobs, logger)

	digestCfg := digestConfig(cfg, mails)
	digestCfg.Marks = digestMarks{settings: store.Domains().Settings}
	digest.StartScheduler(ctx, digestCfg, store, logger, &jobs.wg)
	analytics.StartWorker(ctx, store, cfg.AnalyticsRetentionDays, logger, &jobs.wg)

	// Event retention. Writer-only: a reader, which holds the database
	// read-only, never gets here. Events were the last unbounded table; without
	// this sweep the file grows forever and every aggregate over it gets slower
	// forever.
	retention.StartWorker(ctx, store, retention.Config{
		RetentionDays: cfg.EventRetentionDays,
	}, logger, &jobs.wg)

	// Infrastructure telemetry files (security logs, host metrics). Writer-only
	// for the same reason as retention: readers open them read-only.
	jobs.telemetry, jobs.closeTelemetry = openTelemetry(ctx, cfg.Telemetry, &jobs.wg, logger)

	// The persist pipeline and held-events replayer are shared between the Redis
	// consumer (live ingest) and the project-approval path (backlog drain), so
	// build them once. The replayer works without Redis: approving a pending
	// project drains its backlog even if no consumer is running.
	eventProc := ingestproc.NewProcessor(store, eventPub, logger, cfg.AutoApproveProjects)
	logService := logsvc.New(store.LogStore, logger, logsvc.WithTransient(storage.IsTransient))
	jobs.heldReplayer = ingestproc.NewReplayer(store, eventProc, logService, logger)
	startDerivedJobs(ctx, cfg, ws, eventProc, mails, jobs, logger)
	startHeldMailReport(ctx, cfg, mails, &jobs.wg, logger)
	startWriteQueueConsumer(ctx, cfg, ws.store, eventProc, logService, jobs, logger)
	return jobs
}

// wireAlerting subscribes the alert evaluator to the domain event bus and
// builds the one mail budget every mail path shares (internal/mailbudget).
func wireAlerting(cfg config.Config, store *storage.Store, logger *slog.Logger) (*domainevents.IssuePublisher, *mailbudget.Budget) {
	bus := &domainevents.Bus{}
	alertRepo := alert.NewStoreRepository(store.Domains().Alerts)
	deliverer := alert.NewDeliverer(cfg.Digest.Mail)
	deliverer.SetEventVolumeSource(issueVolumeSource{store: store})
	deliverer.SetEnvironment(cfg.Environment)
	mails := newMailBudget(cfg, store, logger)
	deliverer.SetMailBudget(mails)
	evaluator := alert.NewEvaluator(alertRepo, deliverer, cfg.PublicURL, cfg.AdminAlertEmail, logger.With("component", "alert-evaluator"))
	bus.Subscribe(evaluator.HandleEvent)
	return domainevents.NewIssuePublisher(bus), mails
}

// startFunnelBarn turns on FunnelBarn product-event tracking. It is opt-in, with
// the same gate as the frontend's runtime-config block: only enabled when an API
// key is configured.
func startFunnelBarn(cfg config.Config, logger *slog.Logger) {
	if cfg.FunnelBarn.APIKey == "" {
		return
	}
	funnelbarn.Init(funnelbarn.Options{
		APIKey:      cfg.FunnelBarn.APIKey,
		Endpoint:    cfg.FunnelBarn.Endpoint,
		ProjectName: funnelbarnProjectName,
	})
	logger.Info("funnelbarn tracking enabled", "endpoint", cfg.FunnelBarn.Endpoint, "project", funnelbarnProjectName)
}

// startSelfReporting turns on BugBarn's reporting of its own errors when an
// endpoint and key are configured. It returns the logger to use from here on:
// a handler that also reports every error record.
func startSelfReporting(cfg config.Config, logHandler slog.Handler, logger *slog.Logger) (*slog.Logger, bool) {
	if cfg.Self.Endpoint == "" || cfg.Self.APIKey == "" {
		return logger, false
	}
	bb.Init(bb.Options{
		APIKey:      cfg.Self.APIKey,
		Endpoint:    cfg.Self.Endpoint,
		ProjectSlug: cfg.Self.Project,
		Release:     Version,
		Environment: cfg.Environment,
	})
	logger = slog.New(selflog.NewHandler(logHandler))
	slog.SetDefault(logger)
	logger.Info("self-reporting enabled", "endpoint", cfg.Self.Endpoint)
	return logger, true
}

// startSpoolWorker runs the on-disk spool worker. It persists through the same
// pipeline as the queue consumer, with a Processor of its own only to switch on
// the per-step spans.
func startSpoolWorker(ctx context.Context, cfg config.Config, ws *writerStorage, eventPub *domainevents.IssuePublisher, jobs *backgroundJobs, logger *slog.Logger) {
	spoolProc := ingestproc.NewProcessor(ws.store, eventPub, logger, cfg.AutoApproveProjects)
	spoolProc.SetTracer(tracing.Tracer())
	jobs.wg.Add(1)
	go func() {
		defer jobs.wg.Done()
		worker.RunSpoolWorker(ctx, worker.SpoolWorkerConfig{
			EventSpool:    ws.spool,
			SpoolDir:      cfg.SpoolDir,
			Store:         ws.store,
			Persister:     spoolPersister{proc: spoolProc},
			SelfReporting: jobs.selfReporting,
			Status:        jobs.status,
			Mutations:     ws.mutQueue,
		})
	}()
}

// startDerivedJobs starts the loops that persist their findings as issues
// through the event pipeline: the detection engine, the check-in monitors, the
// silence rules and the Cloudflare poller.
func startDerivedJobs(ctx context.Context, cfg config.Config, ws *writerStorage, eventProc *ingestproc.Processor, mails *mailbudget.Budget, jobs *backgroundJobs, logger *slog.Logger) {
	// Detections persist through the same pipeline as SDK events, so each one
	// becomes an issue in the telemetry project. Started before the consumer so
	// the first telemetry batch is already observed.
	ruleSvc := detectionrules.New(ws.store.DetectionRuleStore, logger)
	jobs.engine = startDetections(ctx, detectionSetup{
		Ingester:    jobs.telemetry,
		Proc:        eventProc,
		Rules:       detectionRules(ctx, ruleSvc),
		Project:     cfg.Telemetry.Project,
		Environment: cfg.Environment,
	}, &jobs.wg, logger)
	// Check-in monitors: the miss detector, and the reporter the API calls for
	// error and recovery check-ins.
	jobs.monitorReporter = startMonitors(ctx, ws.store, eventProc, &jobs.wg, logger)
	// Silence rules (bugbarn#252): dry run by default, and the stopped-sender mail.
	startSilenceRules(ctx, cfg, ws.store, eventProc, mails, &jobs.wg, logger)
	// Cloudflare firewall events. Writer-only like retention; started after
	// the detection engine is wired so it observes the first page.
	startCloudflarePoller(ctx, cfg.Cloudflare, jobs.telemetry, &jobs.wg, logger)
}

// startWriteQueueConsumer starts the single consumer that drains the Redis
// write queue into the database (spec 007), when a queue is configured. It
// decouples ingest producers (reader pods) from the writer, so a slow writer
// cannot trigger the HTTP-forward retry storm that wedged production. It
// connects in a goroutine so startup never blocks on Redis; the file-spool
// worker stays as the fallback path until producers are switched to Redis
// (phase 3) and it is retired (phase 5). The shared write mutex (nil for now)
// is wired when retention and the WAL checkpoint move under it in a later phase.
func startWriteQueueConsumer(ctx context.Context, cfg config.Config, store *storage.Store, eventProc *ingestproc.Processor, logService *logsvc.Service, jobs *backgroundJobs, logger *slog.Logger) {
	if cfg.RedisQueueURL == "" {
		return
	}
	jobs.wg.Add(1)
	go func() {
		defer jobs.wg.Done()
		writeQueue, qerr := queue.NewRedisQueueWithRetry(ctx, cfg.RedisQueueURL)
		if qerr != nil {
			logger.Warn("write-queue consumer not started", "error", qerr)
			return
		}
		defer writeQueue.Close()
		consumer := ingestproc.NewConsumer(writeQueue, eventProc, logService, nil, logger)
		consumer.SetTelemetry(jobs.telemetry)
		checkIns := monitorsvc.New(store.MonitorStore, logger)
		// A nil *Reporter in the interface would not read as "no reporter".
		if jobs.monitorReporter != nil {
			checkIns.SetReporter(jobs.monitorReporter)
		}
		consumer.SetCheckIns(checkIns)
		consumer.SetPageViews(store)
		logger.Info("redis write-queue consumer started", "url", cfg.RedisQueueURL)
		consumer.Run(ctx)
	}()
}

// buildAPIServer wires the HTTP server: the ingest handler, the API with every
// writer-side collaborator, the tracing and recovery middleware, and the
// metrics route. It starts the API's own loops but not the listener.
func buildAPIServer(ctx context.Context, cfg config.Config, ws *writerStorage, jobs *backgroundJobs) (*http.Server, error) {
	store, logger := ws.store, jobs.logger
	apiAuthorizer, err := newAPIAuthorizer(cfg, store, batchedKeyTouch(ctx, store, &jobs.wg, logger))
	if err != nil {
		return nil, err
	}
	userAuth, err := newUserAuthenticator(cfg)
	if err != nil {
		return nil, err
	}
	sessionManager := auth.NewSessionManager(cfg.SessionSecret, cfg.SessionTTL)
	handler := ingest.NewHandler(apiAuthorizer, ws.spool, cfg.MaxBodyBytes)
	handler.SetProjectSlugResolver(projectSlugResolver(store))
	shipForeignHeaderLines(handler, cfg, "writer")
	go handler.Start(ctx)

	apiServer := api.NewServerWithAuth(handler, store, userAuth, sessionManager, cfg.AllowedOrigins, logger)
	apiServer.Apply(apiOptions(cfg))
	apiServer.SetTelemetry(jobs.telemetry, cfg.Telemetry.Project)
	wireWriterTelemetryViews(apiServer, jobs.telemetry)
	// Rule changes through the API (forwarded here by readers) reload the engine.
	apiServer.DetectionRules().OnChange(jobs.engine.SetRules)
	// Writer-internal session endpoints for the CQRS readers. Registering them
	// in single-process mode too is harmless: they answer only to requests
	// HMAC-signed with the shared session secret.
	apiServer.SetInternalSessionSecret(cfg.SessionSecret)
	apiServer.SetKeyToucher(store)
	sessionstore.StartPruner(ctx, store, logger, &jobs.wg)
	apiServer.SetDigest(digestConfig(cfg, jobs.mails), store)
	apiServer.SetMutQueue(ws.mutQueue)
	apiServer.SetDBPath(cfg.DBPath)
	apiServer.SetWorkerStatus(jobs.status)
	apiServer.SetHeldReplayer(jobs.heldReplayer)
	apiServer.SetMonitorReporter(jobs.monitorReporter)
	shareSelfReportKey(context.Background(), apiServer, apiAuthorizer, cfg, logger)
	if oidcClient := buildOIDCClient(cfg, logger); oidcClient != nil {
		apiServer.SetOIDCClient(oidcClient)
	}
	startIngestHealthMonitor(ctx, cfg, store, apiServer, jobs.mails, logger, &jobs.wg)
	apiServer.Start(ctx)

	return newHTTPServer(cfg, apiServer, jobs.selfReporting), nil
}

// shutdownTimeout bounds each phase of a shutdown: closing the listener, and
// waiting for the background jobs. A var so a test can shrink it.
var shutdownTimeout = 15 * time.Second

// serveUntilDone runs the listener until the context ends or the listener stops
// on its own, then drains the background jobs before the deferred closes run on
// the store they write to. stop cancels the context for the second case.
func serveUntilDone(ctx context.Context, stop context.CancelFunc, server *http.Server, cfg config.Config, jobs *backgroundJobs) error {
	errCh := listen(server)

	select {
	case <-ctx.Done():
		shutdownErr := shutdownHTTP(server, shutdownTimeout, jobs.logger)
		// Wait for the worker to finish its current batch (and write its cursor)
		// before exiting, so a deploy doesn't strand in-flight records. It has its
		// own budget: a stream that held the server open must not use it up.
		waitCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		waitForBackground(waitCtx, &jobs.wg)
		flushReporting(jobs.selfReporting, cfg.FunnelBarn.APIKey != "", jobs.logger)
		return shutdownErr
	case err := <-errCh:
		// The listener stopped on its own. Stop the background loops and let
		// them finish before the deferred closes run on the store they write to.
		stop()
		drainCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		waitForBackground(drainCtx, &jobs.wg)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}
