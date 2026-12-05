package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	funnelbarn "github.com/webwiebe/funnelbarn/sdks/go"
	bb "github.com/wiebe-xyz/bugbarn-go"
	"github.com/wiebe-xyz/bugbarn/internal/alert"
	"github.com/wiebe-xyz/bugbarn/internal/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/cli"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/digest"
	"github.com/wiebe-xyz/bugbarn/internal/domainevents"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/ingestproc"
	"github.com/wiebe-xyz/bugbarn/internal/logstream"
	"github.com/wiebe-xyz/bugbarn/internal/mutqueue"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/retention"
	"github.com/wiebe-xyz/bugbarn/internal/selflog"
	"github.com/wiebe-xyz/bugbarn/internal/service/detectionrules"
	logsvc "github.com/wiebe-xyz/bugbarn/internal/service/logs"
	"github.com/wiebe-xyz/bugbarn/internal/sessionstore"
	"github.com/wiebe-xyz/bugbarn/internal/silence"
	"github.com/wiebe-xyz/bugbarn/internal/spool"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
	"github.com/wiebe-xyz/bugbarn/internal/worker"
)

// Version, Commit and BuildTime are injected at build time via -ldflags.
// Version is overridden at run time by BUGBARN_VERSION (see resolveVersion).
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
)

// funnelbarnProjectName identifies this backend's own product events in
// FunnelBarn. There is no other established per-service project-name
// convention for this dogfood integration (only the frontend has one today,
// via runtime-config), so this is a fixed constant rather than a config
// value — every bugbarn deployment reports under the same project.
const funnelbarnProjectName = "bugbarn"

// notifyContext returns the context a role runs under until the process is
// told to stop. Tests replace it to drive the shutdown path without a signal.
var notifyContext = signal.NotifyContext

func main() {
	if err := run(); err != nil {
		slog.Error("bugbarn stopped", "error", err)
		os.Exit(1)
	}
}

// run owns process wiring: it opens storage, starts the worker, and serves the API.
func run() error {
	Version = resolveVersion(Version, os.Getenv("BUGBARN_VERSION"))
	cfg := config.Load()

	logHandler := slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	})
	logger := slog.New(logHandler)
	slog.SetDefault(logger)

	shutdownTracing, err := tracing.Init(context.Background(), Version)
	if err != nil {
		logger.Warn("tracing init failed", "error", err)
	} else {
		defer shutdownTracing(context.Background())
	}

	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Printf("bugbarn %s (built %s)\n", Version, BuildTime)
			return nil
		case "worker-once":
			return runWorkerOnce(cfg)
		case "user":
			return cli.RunUser(cfg, os.Args[2:])
		case "project":
			return cli.RunProject(cfg, os.Args[2:])
		case "apikey":
			return cli.RunAPIKey(cfg, os.Args[2:])
		case "db":
			return cli.RunDB(cfg, os.Args[2:])
		case "oomwatch":
			return runOOMWatch(logger)
		}
	}

	if cfg.Mode == "reader" {
		return runReader(cfg, logHandler)
	}

	if cfg.SessionSecret == "" {
		logger.Warn("BUGBARN_SESSION_SECRET is not set; a random per-process secret will be used — " +
			"sessions will not survive a restart and will be rejected by any reader/replica. Set it in any multi-process deployment.")
	}

	store, err := storage.Open(cfg.DBPath)
	if err != nil {
		return err
	}
	defer store.Close()
	// Event sampling bounds what a single runaway fingerprint can cost. The
	// writer is the only process that persists events, so this is the only place
	// it needs setting.
	store.SetSampleAfter(int64(cfg.EventSampleAfter))
	// Runs before the deferred Close above (LIFO), so a clean shutdown folds the
	// WAL back into the main database file.
	defer store.FinalCheckpoint(logger)
	if cfg.Compact.OnStart {
		compactStorage(context.Background(), store, cfg, logger)
	}

	eventSpool, err := spool.NewWithLimit(cfg.SpoolDir, cfg.MaxSpoolBytes)
	if err != nil {
		return err
	}
	defer eventSpool.Close()

	mutQueue, err := mutqueue.New(cfg.SpoolDir)
	if err != nil {
		return err
	}
	defer mutQueue.Close()

	ctx, stop := notifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Nothing else checkpoints the WAL: sqliteDSN sets wal_autocheckpoint(0),
	// and Litestream — which used to own checkpointing — is gone. Without this
	// loop the WAL grows without bound and every write slows down as it walks
	// an ever-larger WAL index.
	go store.RunPeriodicCheckpoint(ctx, cfg.WALCheckpointInterval, storage.CheckpointPolicy{
		TruncateEvery:       cfg.WALTruncateEvery,
		TruncateBusyTimeout: cfg.WALTruncateBusyTimeout,
		WALSize:             storage.WALFileSize(cfg.DBPath),
		WarnBytes:           cfg.WALWarnBytes,
	}, logger)

	// Wire the domain event bus and alert evaluator.
	bus := &domainevents.Bus{}
	alertRepo := alert.NewStoreRepository(store.Domains().Alerts)
	deliverer := alert.NewDeliverer(cfg.Digest.Mail)
	deliverer.SetEventVolumeSource(issueVolumeSource{store: store})
	deliverer.SetEnvironment(cfg.Environment)
	// One budget for every mail path (internal/mailbudget).
	mails := newMailBudget(cfg, store, logger)
	deliverer.SetMailBudget(mails)
	cfg.Digest.MailBudget = mails
	evaluator := alert.NewEvaluator(alertRepo, deliverer, cfg.PublicURL, cfg.AdminAlertEmail, logger.With("component", "alert-evaluator"))
	evaluator.SetMailSummary(mails)
	bus.Subscribe(evaluator.HandleEvent)

	eventPub := domainevents.NewIssuePublisher(bus)

	// FunnelBarn product-event tracking is opt-in, same gate as the frontend's
	// runtime-config block: only enabled when an API key is configured.
	if cfg.FunnelBarnAPIKey != "" {
		funnelbarn.Init(funnelbarn.Options{
			APIKey:      cfg.FunnelBarnAPIKey,
			Endpoint:    cfg.FunnelBarnEndpoint,
			ProjectName: funnelbarnProjectName,
		})
		logger.Info("funnelbarn tracking enabled", "endpoint", cfg.FunnelBarnEndpoint, "project", funnelbarnProjectName)
	}

	selfReporting := cfg.SelfEndpoint != "" && cfg.SelfAPIKey != ""
	if selfReporting {
		bb.Init(bb.Options{
			APIKey:      cfg.SelfAPIKey,
			Endpoint:    cfg.SelfEndpoint,
			ProjectSlug: cfg.SelfProject,
			Release:     Version,
			Environment: cfg.Environment,
		})
		logger = slog.New(selflog.NewHandler(logHandler))
		slog.SetDefault(logger)
		logger.Info("self-reporting enabled", "endpoint", cfg.SelfEndpoint)
	}

	workerStatus := worker.NewStatus()
	var bgWg sync.WaitGroup
	bgWg.Add(1)
	// The spool worker persists through the same pipeline as the queue consumer
	// below. It gets its own Processor only to switch on the per-step spans.
	spoolProc := ingestproc.NewProcessor(store, eventPub, logger, cfg.AutoApproveProjects)
	spoolProc.SetTracer(tracing.Tracer())
	go func() {
		defer bgWg.Done()
		runBackgroundWorker(ctx, eventSpool, cfg.SpoolDir, store, spoolProc, selfReporting, workerStatus, mutQueue)
	}()

	digest.StartScheduler(ctx, cfg.Digest, store, logger, &bgWg)
	startMailSummary(ctx, cfg, mails, &bgWg)
	analytics.StartWorker(ctx, store, cfg.AnalyticsRetentionDays, logger, &bgWg)

	// Event retention. Writer-only: this is past the cfg.Mode=="reader" early
	// return, so a reader — which holds the database read-only — never gets
	// here. Events were the last unbounded table; without this sweep the file
	// grows forever and every aggregate over it gets slower forever.
	retention.StartWorker(ctx, store, retention.Config{
		RetentionDays: cfg.EventRetentionDays,
	}, logger, &bgWg)

	// Silent-project alert. Production only: staging and testing projects go
	// quiet all the time and their mail would bury the real signal.
	if cfg.Environment == "production" && cfg.AdminAlertEmail != "" && deliverer.EmailConfigured() {
		silence.New(silence.DefaultConfig(), store.Domains().Projects,
			alert.NewSilenceNotifier(mails), store.Domains().Projects,
			logger.With("component", "silence-monitor")).Start(ctx, &bgWg)
	}

	// Infrastructure telemetry files (security logs, host metrics). Writer-only
	// for the same reason as retention: readers open them read-only.
	telemetryIngester, closeTelemetry := openTelemetry(ctx, cfg.Telemetry, &bgWg, logger)
	defer closeTelemetry()

	// Spec 007: when a Redis write queue is configured, a single consumer drains
	// it into the DB. This decouples ingest producers (reader pods) from the
	// writer so a slow writer can't trigger the HTTP-forward retry storm that
	// wedged production. Connect in a goroutine so startup never blocks on Redis;
	// the legacy file-spool worker above stays as the fallback path until
	// producers are switched to Redis (phase 3) and it is retired (phase 5).
	// The shared write mutex (nil for now) is wired when retention and the WAL
	// checkpoint move under it in a later phase.
	// The persist pipeline and held-events replayer are shared between the Redis
	// consumer (live ingest) and the project-approval path (backlog drain), so
	// build them once. The replayer works without Redis — approving a pending
	// project drains its backlog even if no consumer is running.
	eventProc := ingestproc.NewProcessor(store, eventPub, logger, cfg.AutoApproveProjects)
	logService := logsvc.New(store.LogStore, logger, logsvc.WithTransient(storage.IsTransient))
	heldReplayer := ingestproc.NewReplayer(store, eventProc, logService, logger)
	// Detections persist through the same pipeline as SDK events, so each one
	// becomes an issue in the telemetry project. Started before the consumer so
	// the first telemetry batch is already observed.
	ruleSvc := detectionrules.New(store.DetectionRuleStore, logger)
	engine := startDetections(ctx, telemetryIngester, eventProc, detectionRules(ctx, ruleSvc), cfg.Telemetry.Project, cfg.Environment, &bgWg, logger)
	// Check-in monitors: the miss detector, and the reporter the API calls for
	// error and recovery check-ins.
	monitorReporter := startMonitors(ctx, store, eventProc, &bgWg, logger)
	// Revised silence rules (bugbarn#252). Dry run by default.
	startSilenceRules(ctx, cfg, store, eventProc, &bgWg, logger)
	// Cloudflare firewall events. Writer-only like retention; started after
	// the detection engine is wired so it observes the first page.
	startCloudflarePoller(ctx, cfg.Cloudflare, telemetryIngester, &bgWg, logger)

	if cfg.RedisQueueURL != "" {
		bgWg.Add(1)
		go func() {
			defer bgWg.Done()
			writeQueue, qerr := queue.NewRedisQueueWithRetry(ctx, cfg.RedisQueueURL)
			if qerr != nil {
				logger.Warn("write-queue consumer not started", "error", qerr)
				return
			}
			defer writeQueue.Close()
			consumer := ingestproc.NewConsumer(writeQueue, eventProc, logService, nil, logger)
			consumer.SetTelemetry(telemetryIngester)
			logger.Info("redis write-queue consumer started", "url", cfg.RedisQueueURL)
			consumer.Run(ctx)
		}()
	}

	apiAuthorizer, err := newAPIAuthorizer(cfg, store, store.TouchAPIKey)
	if err != nil {
		return err
	}
	userAuth, err := newUserAuthenticator(cfg)
	if err != nil {
		return err
	}
	sessionManager := auth.NewSessionManager(cfg.SessionSecret, cfg.SessionTTL)
	handler := ingest.NewHandler(apiAuthorizer, eventSpool, cfg.MaxBodyBytes)
	handler.SetProjectSlugResolver(projectSlugResolver(store))
	shipForeignHeaderLines(handler, cfg, "writer")
	go handler.Start(ctx)

	logHub := logstream.NewHub()
	apiServer := api.NewServerWithAuth(handler, store, userAuth, sessionManager, cfg.AllowedOrigins, logger)
	apiServer.SetLogHub(logHub)
	apiServer.SetBuildInfo(Version, Commit, BuildTime)
	apiServer.SetTelemetry(telemetryIngester, cfg.Telemetry.Project)
	wireWriterTelemetryViews(apiServer, telemetryIngester)
	// Rule changes through the API (forwarded here by readers) reload the engine.
	apiServer.DetectionRules().OnChange(engine.SetRules)
	apiServer.SetSetupConfig(cfg.SessionSecret, cfg.PublicURL)
	apiServer.SetAuthEnvironment(cfg.Environment)
	apiServer.SetOIDCRefreshGrace(cfg.OIDCRefreshGrace)
	// Writer-internal session endpoints for the CQRS readers. Registering them
	// in single-process mode too is harmless — they answer only to requests
	// HMAC-signed with the shared session secret.
	apiServer.SetInternalSessionSecret(cfg.SessionSecret)
	apiServer.SetKeyToucher(store)
	sessionstore.StartPruner(ctx, store, logger, &bgWg)
	apiServer.SetDigest(cfg.Digest, store)
	apiServer.SetMutQueue(mutQueue)
	if len(cfg.TrustedProxies) > 0 {
		apiServer.SetTrustedProxies(cfg.TrustedProxies)
	}
	apiServer.SetDBPath(cfg.DBPath)
	apiServer.SetWorkerStatus(workerStatus)
	apiServer.SetAutoApproveProjects(cfg.AutoApproveProjects)
	apiServer.SetRetentionDays(cfg.EventRetentionDays)
	apiServer.SetHeldReplayer(heldReplayer)
	apiServer.SetMonitorReporter(monitorReporter)
	apiServer.SetFunnelBarnConfig(cfg.FunnelBarnEndpoint, cfg.FunnelBarnAPIKey)
	apiServer.SetBrandTraceSiteKey(cfg.BrandTraceSiteKey)
	apiServer.SetFrontendTraces(cfg.FrontendTracesURL, cfg.FrontendTracesKey, "bugbarn-web")
	apiServer.SetSpanBarnUIURL(cfg.SpanBarnUIURL)
	if selfReporting {
		apiServer.SetSelfReportingConfig(cfg.SelfAPIKey, cfg.SelfProject)
	}
	if oidcClient := buildOIDCClient(cfg, logger); oidcClient != nil {
		apiServer.SetOIDCClient(oidcClient)
	}
	if cfg.MaxSourceMapBytes > 0 {
		apiServer.SetMaxSourceMapBytes(cfg.MaxSourceMapBytes)
	}
	startIngestHealthMonitor(ctx, cfg, store, apiServer, logger, &bgWg)
	apiServer.Start(ctx)

	var httpHandler http.Handler = apiServer
	httpHandler = tracing.Middleware(httpHandler)
	if selfReporting {
		httpHandler = bb.RecoverMiddleware(httpHandler)
	}

	server := &http.Server{
		Addr:    cfg.Addr,
		Handler: withMetrics(httpHandler),
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		shutdownErr := server.Shutdown(shutdownCtx)
		// Wait for the worker to finish its current batch (and write its cursor)
		// before exiting, so a deploy doesn't strand in-flight records.
		waitForBackground(shutdownCtx, &bgWg)
		if selfReporting {
			bb.Shutdown(2 * time.Second)
		}
		if cfg.FunnelBarnAPIKey != "" {
			if err := funnelbarn.Shutdown(5 * time.Second); err != nil {
				logger.Warn("funnelbarn shutdown", "error", err)
			}
		}
		return shutdownErr
	case err := <-errCh:
		// The listener stopped on its own. Stop the background loops and let
		// them finish before the deferred closes run on the store they write to.
		stop()
		drainCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		waitForBackground(drainCtx, &bgWg)
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// waitForBackground blocks until every goroutine on wg has returned or ctx is
// done, whichever comes first.
func waitForBackground(ctx context.Context, wg *sync.WaitGroup) {
	drained := make(chan struct{})
	go func() { wg.Wait(); close(drained) }()
	select {
	case <-drained:
	case <-ctx.Done():
		slog.Warn("background workers did not stop before the deadline")
	}
}

// withMetrics routes GET /metrics to the Prometheus exposition handler (when
// telemetry is enabled) and everything else to next. /metrics is mounted here,
// outside the tracing middleware, so scrapes are not themselves traced.
func withMetrics(next http.Handler) http.Handler {
	mh := tracing.MetricsHandler()
	if mh == nil {
		return next
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", mh)
	mux.Handle("/", next)
	return mux
}

// runReader starts the server in read-only mode. It opens the writer's SQLite
// database directly (WAL mode allows concurrent readers) and forwards all
// writes to the writer pod via HTTP.
// startIngestHealthMonitor wires the ingest-liveness monitor and publishes its
// snapshot into the health endpoint. It runs in both reader and writer pods: the
// writer additionally sees the WAL, but the reader is what the external health
// probe hits, so it must independently detect a stall (no event persisted for
// too long, or a growing write-queue backlog) even when the writer is wedged —
// the gap that hid the 2026-06-21 outage for five days.

// issueVolumeSource adapts the storage layer to alert.EventVolumeSource. It
// resolves a Jira-style issue ID to its row ID and returns the 24h hourly
// event-count array used to render the regression email's sparkline.
type issueVolumeSource struct {
	store *storage.Store
}

func (s issueVolumeSource) HourlyEventCounts(ctx context.Context, issueID string) ([24]int, error) {
	rowID, err := s.store.IssueStore.IssueRowIDByDisplayID(ctx, issueID)
	if err != nil {
		return [24]int{}, err
	}
	counts, err := s.store.HourlyEventCounts(ctx, []int64{rowID})
	if err != nil {
		return [24]int{}, err
	}
	return counts[rowID], nil
}
