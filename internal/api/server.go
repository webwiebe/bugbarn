package api

import (
	"context"
	"github.com/wiebe-xyz/bugbarn/internal/writeforward"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/digest"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/ingesthealth"
	"github.com/wiebe-xyz/bugbarn/internal/mutqueue"
	alertsvc "github.com/wiebe-xyz/bugbarn/internal/service/alerts"
	analyticssvc "github.com/wiebe-xyz/bugbarn/internal/service/analytics"
	"github.com/wiebe-xyz/bugbarn/internal/service/detectionrules"
	issuesvc "github.com/wiebe-xyz/bugbarn/internal/service/issues"
	keyrequestsvc "github.com/wiebe-xyz/bugbarn/internal/service/keyrequests"
	logsvc "github.com/wiebe-xyz/bugbarn/internal/service/logs"
	monitorsvc "github.com/wiebe-xyz/bugbarn/internal/service/monitors"
	projectsvc "github.com/wiebe-xyz/bugbarn/internal/service/projects"
	releasesvc "github.com/wiebe-xyz/bugbarn/internal/service/releases"
	"github.com/wiebe-xyz/bugbarn/internal/service/telemetryview"
	timelinesvc "github.com/wiebe-xyz/bugbarn/internal/service/timeline"
	"github.com/wiebe-xyz/bugbarn/internal/sessionstore"
	"github.com/wiebe-xyz/bugbarn/internal/worker"
)

const defaultMaxSourceMapBytes = 32 << 20 // 32 MiB

// Server serves the HTTP API. Its fields sit in one struct per concern, embedded
// so a handler reads s.issues or s.environment as before; the setters that fill
// each group live in the file named after it (server_auth.go, server_site.go,
// server_wiring.go).
type Server struct {
	services
	authState
	limiters
	siteIntegrations
	writePath
	healthSources

	logger *slog.Logger
	// logTailEvery is how often the live log tail reads the store; zero means
	// logTailInterval.
	logTailEvery time.Duration

	// globalRetentionDays is the deployment-wide event retention window. The API
	// clamps per-project overrides to it and reports it so the UI can show what
	// "inherit" resolves to. 0 means unknown (a server built without it).
	globalRetentionDays int

	routes     *router // built on first use: see router()
	routesOnce sync.Once

	telemetryView *telemetryview.Service

	digestConfig *digest.Config
	digestStore  digest.Store
}

// services are the domain services the handlers call.
type services struct {
	issues         *issuesvc.Service
	projects       *projectsvc.Service
	releases       *releasesvc.Service
	alerts         *alertsvc.Service
	logs           *logsvc.Service
	timeline       *timelinesvc.Service
	analytics      *analyticssvc.Service
	detectionRules *detectionrules.Service
	keyRequests    *keyrequestsvc.Service
	monitors       *monitorsvc.Service
	// checkInQueue keeps check-ins a reader cannot hand to the writer.
	checkInQueue CheckInQueue
}

// authState is who may call the API and how a caller proves it: local login,
// sessions, the OIDC adapter and the proxies whose forwarded headers count.
type authState struct {
	users          *auth.UserAuthenticator
	sessions       *auth.SessionManager
	allowedOrigins []string // parsed from BUGBARN_ALLOWED_ORIGINS
	trustedProxies []*net.IPNet
	oidc           *auth.OIDCClient

	// sessionStore owns the server-side web sessions behind the opaque cookie.
	// Direct (SQLite) in single-process/writer mode, Remote (writer-internal
	// HTTP) on the CQRS readers.
	sessionStore sessionstore.Store
	// oidcRefreshGrace bounds how long a session survives on stale tokens
	// while the IdP is unreachable (never applies to invalid_grant).
	oidcRefreshGrace time.Duration
	// environment ("production", "staging", ..., or "" for local dev) drives
	// fail-closed defaults such as Secure cookies.
	environment string
	// internalSessionSecret enables the writer-internal /internal/v1/sessions/*
	// endpoints (HMAC over the request body with the shared session secret).
	internalSessionSecret []byte
}

// limiters are the per-IP attempt counters of the unauthenticated endpoints.
type limiters struct {
	loginLimiter       sync.Map // map[string]*loginAttempt
	setupLimiter       sync.Map // map[string]*loginAttempt, per-IP limiter for the setup endpoint
	backchannelLimiter sync.Map // map[string]*loginAttempt, per-IP limiter for back-channel logout
}

// siteIntegrations is what the runtime-config and setup endpoints hand to the
// dashboard: the public URL, the optional analytics, tracing and self-reporting
// blocks, and the build.
type siteIntegrations struct {
	sessionSecret     string
	publicURL         string
	funnelBarn        funnelBarnConfig // runtime-config block, Enabled when set
	brandTraceSiteKey string
	frontendTraces    *frontendTracesProxy
	spanBarnUIURL     string
	bugbarnSelf       bugbarnSelfConfig // runtime-config block, Enabled when set
	build             buildInfo         // GET /api/v1/version
}

// writePath is how a request that changes data reaches storage: the ingest
// handler and spool, the writer proxy a reader uses, the queued admin mutations
// and the telemetry ingester.
type writePath struct {
	ingestHandler       *ingest.Handler
	writeForwarder      *writeforward.Proxy
	ingestSpool         *writeforward.Spool
	mutQueue            *mutqueue.Queue
	keyToucher          KeyToucher // applies API key last-use batches sent by the readers
	autoApproveProjects bool
	maxSourceMapBytes   int64
	dbPath              string
	telemetryIngester   TelemetryIngester
	telemetryProject    string
}

// healthSources are the liveness signals the health endpoint reports.
type healthSources struct {
	workerStatus *worker.Status
	ingestHealth func() ingesthealth.Snapshot
}

// Start launches background goroutines that require a context for clean
// shutdown (e.g. login-limiter cleanup). It must be called once after the
// server is fully configured and before it begins serving requests.
func (s *Server) Start(ctx context.Context) {
	go s.cleanupLoginLimiter(ctx)
}

// ServeHTTP serves every request through the route table (routes.go). The mux
// sets the matched pattern on the request it hands to a handler; it is copied
// back onto the caller's request so the tracing middleware can label metrics
// with the pattern instead of the raw path.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Services name the caller in their log lines from this.
	routed := r.WithContext(domain.WithRequestInfo(r.Context(), domain.RequestInfo{
		Route: r.Method + " " + r.URL.Path, UserAgent: r.UserAgent(),
	}))
	s.router().mux.ServeHTTP(w, routed)
	r.Pattern = routed.Pattern
}
