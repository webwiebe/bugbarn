package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/wiebe-xyz/bugbarn/internal/writeforward"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"

	funnelbarn "github.com/webwiebe/funnelbarn/sdks/go"
	bb "github.com/wiebe-xyz/bugbarn-go"
	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/keytouch"
	"github.com/wiebe-xyz/bugbarn/internal/logstream"
	"github.com/wiebe-xyz/bugbarn/internal/queue"
	"github.com/wiebe-xyz/bugbarn/internal/selflog"
	"github.com/wiebe-xyz/bugbarn/internal/sessionstore"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

func runReader(cfg config.Config, logHandler slog.Handler) error {
	logger, selfReporting := startReaderReporting(cfg, logHandler)

	store, err := storage.OpenReadOnly(cfg.DBPath)
	if err != nil {
		return fmt.Errorf("open read-only storage: %w", err)
	}
	defer store.Close()

	ctx, stop := notifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	forwarder := writeforward.NewProxy(cfg.WriterURL)
	ingestSpool, closeSpool, err := openReaderSpool(cfg, logger)
	if err != nil {
		return err
	}
	defer closeSpool()

	// The read-only store cannot record an API key's last use, so readers batch
	// the touches and send them to the writer. Without the shared session secret
	// the writer rejects the batch, so that setup keeps the store's own touch.
	touch := store.TouchAPIKey
	if cfg.SessionSecret != "" {
		touches := keytouch.NewBatcher(keytouch.NewRemoteSender(cfg.WriterURL, cfg.SessionSecret), logger)
		touch = touches.Touch
		go touches.Run(ctx)
	}
	apiAuthorizer, err := newAPIAuthorizer(cfg, store, touch)
	if err != nil {
		return err
	}
	if ingestSpool != nil {
		ingestSpool.SetProjectResolver(resolveProjectFn(apiAuthorizer, store, logger))
		ingestSpool.SetEnvironmentResolver(func(ctx context.Context, apiKey string) (string, error) {
			key, _, err := apiAuthorizer.IdentityForKeyErr(ctx, apiKey)
			return key.Environment, err
		})
	}
	logins, err := newReaderLogins(cfg, logger)
	if err != nil {
		return err
	}

	apiServer, closeViews := newReaderServer(cfg, readerParts{
		store: store, authorizer: apiAuthorizer, logins: logins,
		forwarder: forwarder, spool: ingestSpool, logger: logger,
	})
	defer closeViews()
	startIngestHealthMonitor(ctx, cfg, store, apiServer, logger, nil)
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

	logger.Info("starting in reader mode", "addr", cfg.Addr, "writer_url", cfg.WriterURL, "spool_dir", cfg.SpoolDir)

	// Background drain loop: continuously pumps spooled ingest payloads to the
	// writer. Stops when drainCtx is canceled at shutdown.
	drainCtx, drainCancel := context.WithCancel(context.Background())
	defer drainCancel()
	drainDone := make(chan struct{})
	if ingestSpool != nil {
		go func() {
			defer close(drainDone)
			ingestSpool.Drain(drainCtx)
		}()
	} else {
		close(drainDone)
	}

	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()

	select {
	case <-ctx.Done():
		return shutdownReader(readerShutdown{
			server: server, forwarder: forwarder, spool: ingestSpool,
			drainCancel: drainCancel, drainDone: drainDone,
			selfReporting: selfReporting, funnelbarn: cfg.FunnelBarnAPIKey != "", logger: logger,
		})
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	}
}

// startReaderReporting turns on the opt-in self-report and FunnelBarn
// clients, the same gates as the writer, and returns the logger to use.
func startReaderReporting(cfg config.Config, logHandler slog.Handler) (*slog.Logger, bool) {
	logger := slog.New(logHandler)
	slog.SetDefault(logger)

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

	if cfg.FunnelBarnAPIKey != "" {
		funnelbarn.Init(funnelbarn.Options{
			APIKey:      cfg.FunnelBarnAPIKey,
			Endpoint:    cfg.FunnelBarnEndpoint,
			ProjectName: funnelbarnProjectName,
		})
		logger.Info("funnelbarn tracking enabled", "endpoint", cfg.FunnelBarnEndpoint, "project", funnelbarnProjectName)
	}
	return logger, selfReporting
}

// openReaderSpool opens the reader's ingest spool, or returns nil when the
// reader forwards synchronously. The caller defers the returned close.
//
// The spool is opt-in for readers: only enabled when BUGBARN_SPOOL_DIR is set
// explicitly in the environment (config.SpoolDir has a default that points at
// a non-writable path inside the container).
//
// Spec 007: when BUGBARN_REDIS_QUEUE_URL is set, the spool drains to the Redis
// write queue instead of forwarding to the writer over HTTP. The spool remains
// the durability anchor (cursor advances only after a successful publish), so
// the lazy queue client is fine: ingest keeps spooling even if Redis is down.
func openReaderSpool(cfg config.Config, logger *slog.Logger) (*writeforward.Spool, func(), error) {
	if os.Getenv("BUGBARN_SPOOL_DIR") == "" {
		return nil, func() {}, nil
	}
	var (
		spool      *writeforward.Spool
		err        error
		closeQueue = func() {}
	)
	if cfg.RedisQueueURL != "" {
		writeQueue, qerr := queue.NewRedisQueueLazy(cfg.RedisQueueURL)
		if qerr != nil {
			return nil, nil, fmt.Errorf("open write queue: %w", qerr)
		}
		closeQueue = func() { writeQueue.Close() }
		spool, err = writeforward.NewRedisSpool(cfg.SpoolDir, writeQueue, cfg.MaxBodyBytes, logger)
		logger.Info("ingest spool draining to redis write queue", "url", cfg.RedisQueueURL)
	} else {
		spool, err = writeforward.NewSpool(cfg.SpoolDir, cfg.WriterURL, cfg.MaxBodyBytes, logger)
	}
	if err != nil {
		closeQueue()
		return nil, nil, fmt.Errorf("open ingest spool: %w", err)
	}
	return spool, func() {
		spool.Close()
		closeQueue()
	}, nil
}

// resolveProjectFn resolves a project-scoped ingest key to its project slug,
// so the key identifies its project without the caller sending
// X-BugBarn-Project. The spool only carries the header into the queue, so the
// key is resolved here at ingest time. Read-only SELECTs, safe on the
// reader's read-only store.
//
// A failed lookup returns an error so the request answers a retryable 503:
// spooling the event without a project would put it in the Default Project.
func resolveProjectFn(authorizer *auth.Authorizer, store *storage.Store, logger *slog.Logger) func(context.Context, string) (string, error) {
	return func(ctx context.Context, apiKey string) (string, error) {
		pid, _, ok, err := authorizer.ProjectForKeyErr(ctx, apiKey)
		if err != nil {
			return "", err
		}
		if !ok || pid == 0 {
			return "", nil
		}
		proj, perr := store.ProjectByID(ctx, pid)
		if perr != nil {
			logger.Error("resolve project for ingest api key", "project_id", pid, "error", perr)
			return "", perr
		}
		return proj.Slug, nil
	}
}

// readerLogins holds the ways a person signs in to a reader.
type readerLogins struct {
	users    *auth.UserAuthenticator
	oidc     *auth.OIDCClient
	sessions *auth.SessionManager
}

// newReaderLogins builds the login adapters. Readers only exist in a
// multi-process (CQRS) deployment: they validate sessions from the shared
// web_sessions table and delegate every session mutation (create/refresh/
// delete) to the writer's internal endpoints, which are authenticated with
// BUGBARN_SESSION_SECRET. Without the shared secret those calls are rejected
// and CSRF tokens diverge per process. Fail fast instead of shipping a login
// loop.
func newReaderLogins(cfg config.Config, logger *slog.Logger) (readerLogins, error) {
	users, err := newUserAuthenticator(cfg)
	if err != nil {
		return readerLogins{}, err
	}
	oidcClient := buildOIDCClient(cfg, logger)
	if (users.Enabled() || oidcClient != nil) && strings.TrimSpace(cfg.SessionSecret) == "" {
		return readerLogins{}, errors.New("reader mode requires BUGBARN_SESSION_SECRET (must match the writer) when authentication is enabled")
	}
	return readerLogins{users: users, oidc: oidcClient, sessions: auth.NewSessionManager(cfg.SessionSecret, cfg.SessionTTL)}, nil
}

// readerParts is what newReaderServer wires together.
type readerParts struct {
	store      *storage.Store
	authorizer *auth.Authorizer
	logins     readerLogins
	forwarder  *writeforward.Proxy
	spool      *writeforward.Spool
	logger     *slog.Logger
}

// newReaderServer builds the API server of a reader. The returned func
// releases the telemetry views and runs at shutdown.
func newReaderServer(cfg config.Config, p readerParts) (*api.Server, func()) {
	handler := ingest.NewHandler(p.authorizer, nil, cfg.MaxBodyBytes)
	handler.SetProjectSlugResolver(projectSlugResolver(p.store))
	shipForeignHeaderLines(handler, cfg, "reader")

	apiServer := api.NewServerWithAuth(handler, p.store, p.logins.users, p.logins.sessions, cfg.AllowedOrigins, p.logger)
	apiServer.SetLogHub(logstream.NewHub())
	apiServer.SetBuildInfo(Version, Commit, BuildTime)
	// Readers authorize telemetry and forward it; the writer stores it.
	apiServer.SetTelemetry(nil, cfg.Telemetry.Project)
	closeViews := wireReaderTelemetryViews(apiServer, cfg.Telemetry)
	apiServer.SetSetupConfig(cfg.SessionSecret, cfg.PublicURL)
	apiServer.SetAuthEnvironment(cfg.Environment)
	apiServer.SetOIDCRefreshGrace(cfg.OIDCRefreshGrace)
	// Sessions: validate against the local read-only SQLite mount, delegate
	// create/refresh/delete to the writer (single-writer refresh, no races).
	apiServer.SetSessionStore(sessionstore.NewRemote(p.store, cfg.WriterURL, cfg.SessionSecret))
	apiServer.SetWriteForwarder(p.forwarder)
	if p.spool != nil {
		apiServer.SetIngestSpool(p.spool)
	}
	if len(cfg.TrustedProxies) > 0 {
		apiServer.SetTrustedProxies(cfg.TrustedProxies)
	}
	apiServer.SetAutoApproveProjects(cfg.AutoApproveProjects)
	apiServer.SetRetentionDays(cfg.EventRetentionDays)
	apiServer.SetFunnelBarnConfig(cfg.FunnelBarnEndpoint, cfg.FunnelBarnAPIKey)
	apiServer.SetBrandTraceSiteKey(cfg.BrandTraceSiteKey)
	apiServer.SetFrontendTraces(cfg.FrontendTracesURL, cfg.FrontendTracesKey, "bugbarn-web")
	apiServer.SetSpanBarnUIURL(cfg.SpanBarnUIURL)
	shareSelfReportKey(context.Background(), apiServer, p.authorizer, cfg, p.logger)
	if p.logins.oidc != nil {
		apiServer.SetOIDCClient(p.logins.oidc)
	}
	if cfg.MaxSourceMapBytes > 0 {
		apiServer.SetMaxSourceMapBytes(cfg.MaxSourceMapBytes)
	}
	return apiServer, closeViews
}

// readerShutdown is what a reader stops, in order, when its context ends.
type readerShutdown struct {
	server        *http.Server
	forwarder     *writeforward.Proxy
	spool         *writeforward.Spool
	drainCancel   context.CancelFunc
	drainDone     <-chan struct{}
	selfReporting bool
	funnelbarn    bool
	logger        *slog.Logger
}

// shutdownReader stops HTTP, drains the spool, waits for held check-ins and
// flushes the reporting clients. Each step is bounded so a permanently down
// writer cannot block pod termination.
func shutdownReader(s readerShutdown) error {
	// Held check-ins outlast the HTTP shutdown, so their bound starts here.
	heldCtx, heldCancel := context.WithTimeout(context.Background(), heldForwardsTimeout)
	defer heldCancel()

	// 1. Stop accepting new HTTP traffic.
	shutdownErr := shutdownHTTP(s.server, 10*time.Second, s.logger)

	// 2. Drain whatever is left in the spool before exiting, so the next
	//    reader version doesn't take over with our backlog still on disk.
	if s.spool != nil {
		s.drainCancel() // stop the background loop so DrainOnce has the spool to itself
		<-s.drainDone
		s.spool.FlushBeforeExit(45*time.Second, 2*time.Second)
	}

	// 3. Let the check-ins still waiting for a restarting writer land.
	if err := s.forwarder.WaitDetached(heldCtx); err != nil {
		s.logger.Warn("exiting with check-ins still waiting for the writer")
	}

	if s.selfReporting {
		bb.Shutdown(2 * time.Second)
	}
	if s.funnelbarn {
		if err := funnelbarn.Shutdown(5 * time.Second); err != nil {
			s.logger.Warn("funnelbarn shutdown", "error", err)
		}
	}
	return shutdownErr
}

// buildOIDCClient returns an OIDC adapter when all four BUGBARN_OIDC_* vars
// are set, or nil otherwise (in which case the local single-user login is the
// only auth path). Discovery is lazy so an unreachable issuer at startup does
// not crash the process.
