package api

import (
	"context"
	"github.com/wiebe-xyz/bugbarn/internal/writeforward"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/digest"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/ingest"
	"github.com/wiebe-xyz/bugbarn/internal/ingesthealth"
	"github.com/wiebe-xyz/bugbarn/internal/logstream"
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

type Server struct {
	ingestHandler  *ingest.Handler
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
	logger         *slog.Logger

	users               *auth.UserAuthenticator
	sessions            *auth.SessionManager
	allowedOrigins      []string // parsed from BUGBARN_ALLOWED_ORIGINS
	trustedProxies      []*net.IPNet
	logHub              *logstream.Hub
	sessionSecret       string
	publicURL           string
	maxSourceMapBytes   int64
	funnelBarn          funnelBarnConfig // runtime-config block, Enabled when set
	brandTraceSiteKey   string
	frontendTraces      *frontendTracesProxy
	spanBarnUIURL       string
	bugbarnSelf         bugbarnSelfConfig // runtime-config block, Enabled when set
	workerStatus        *worker.Status
	ingestHealth        func() ingesthealth.Snapshot
	autoApproveProjects bool
	build               buildInfo // GET /api/v1/version

	// globalRetentionDays is the deployment-wide event retention window. The API
	// clamps per-project overrides to it and reports it so the UI can show what
	// "inherit" resolves to. 0 means unknown (a server built without it).
	globalRetentionDays int

	loginLimiter       sync.Map // map[string]*loginAttempt
	setupLimiter       sync.Map // map[string]*loginAttempt — per-IP limiter for the setup endpoint
	routes             *router  // built on first use: see router()
	routesOnce         sync.Once
	backchannelLimiter sync.Map // map[string]*loginAttempt — per-IP limiter for back-channel logout
	telemetryIngester  TelemetryIngester
	telemetryProject   string
	telemetryView      *telemetryview.Service
	writeForwarder     *writeforward.Proxy
	ingestSpool        *writeforward.Spool
	mutQueue           *mutqueue.Queue
	dbPath             string

	digestConfig *digest.Config
	digestStore  digest.Store

	oidc *auth.OIDCClient

	// sessionStore owns the server-side web sessions behind the opaque cookie.
	// Direct (SQLite) in single-process/writer mode, Remote (writer-internal
	// HTTP) on the CQRS readers.
	sessionStore sessionstore.Store
	// oidcRefreshGrace bounds how long a session survives on stale tokens
	// while the IdP is unreachable (never applies to invalid_grant).
	oidcRefreshGrace time.Duration
	// environment ("production", "staging", …, or "" for local dev) drives
	// fail-closed defaults such as Secure cookies.
	environment string
	// internalSessionSecret enables the writer-internal /internal/v1/sessions/*
	// endpoints (HMAC over the request body with the shared session secret).
	internalSessionSecret []byte
	// keyToucher applies API key last-use batches sent by the readers.
	keyToucher KeyToucher
}

// SetMutQueue wires the mutation queue so that resolve/reopen/mute/unmute
// handlers enqueue writes instead of hitting SQLite synchronously.
func (s *Server) SetMutQueue(q *mutqueue.Queue) {
	s.mutQueue = q
}

// SetOIDCClient wires the optional iambarn OIDC login adapter. When set, the
// frontend's runtime-config reports oidc.enabled=true and the SPA redirects to
// /api/v1/oidc/login on the login screen. Local single-user login still works.
func (s *Server) SetOIDCClient(c *auth.OIDCClient) {
	s.oidc = c
	s.wireSessionRefresher()
}

// SetSessionStore overrides the session store (reader mode wires the Remote
// implementation pointing at the writer's internal endpoints).
func (s *Server) SetSessionStore(store sessionstore.Store) {
	s.sessionStore = store
	s.wireSessionRefresher()
}

// wireSessionRefresher points a Direct session store at the OIDC client, so it
// refreshes tokens through the same client the login flow uses. Both setters end
// here, which makes the wiring independent of the order they run in: whichever
// of the two comes last finds the other already set. A Remote store refreshes
// on the writer and needs nothing. Safe to call any number of times.
func (s *Server) wireSessionRefresher() {
	if s.oidc == nil {
		return
	}
	if direct, ok := s.sessionStore.(*sessionstore.Direct); ok && direct != nil {
		direct.SetRefresher(s.oidc)
	}
}

// SetAuthEnvironment records the deployment environment ("production",
// "staging", "testing", or "" for local dev) so cookie/security defaults can
// fail closed outside dev.
func (s *Server) SetAuthEnvironment(env string) {
	s.environment = strings.TrimSpace(env)
}

// SetOIDCRefreshGrace bounds how long sessions are served on stale tokens
// during an IdP outage. Zero keeps the 1h default.
func (s *Server) SetOIDCRefreshGrace(d time.Duration) {
	if d > 0 {
		s.oidcRefreshGrace = d
	}
}

// SetInternalSessionSecret enables the writer-internal session endpoints,
// authenticated by an HMAC over the request body with this shared secret.
// Writer/single-process only.
func (s *Server) SetInternalSessionSecret(secret string) {
	secret = strings.TrimSpace(secret)
	if secret != "" {
		s.internalSessionSecret = []byte(secret)
	}
}

// SetTrustedProxies sets the CIDRs from which X-Forwarded-For, -Host and -Proto are trusted.
func (s *Server) SetTrustedProxies(cidrs []*net.IPNet) {
	s.trustedProxies = cidrs
	s.ingestHandler.SetClientIP(s.clientIP)
}

// SetMaxSourceMapBytes sets the maximum source map upload size. Defaults to 32 MiB.
func (s *Server) SetMaxSourceMapBytes(n int64) {
	if n > 0 {
		s.maxSourceMapBytes = n
	}
}

// SetDigest wires digest configuration for the manual trigger endpoint.
func (s *Server) SetDigest(cfg digest.Config, store digest.Store) {
	s.digestConfig = &cfg
	s.digestStore = store
}

// SetLogHub wires the in-memory log streaming hub into the server.
func (s *Server) SetLogHub(h *logstream.Hub) {
	s.logHub = h
}

// SetSetupConfig wires the session secret and public URL for the setup page.
func (s *Server) SetSetupConfig(sessionSecret, publicURL string) {
	s.sessionSecret = sessionSecret
	s.publicURL = publicURL
}

// SetFunnelBarnConfig wires optional FunnelBarn analytics tracking config.
// If endpoint is empty, the runtime-config endpoint returns enabled=false.
func (s *Server) SetFunnelBarnConfig(endpoint, apiKey string) {
	s.funnelBarn = funnelBarnConfig{}
	if endpoint != "" {
		s.funnelBarn = funnelBarnConfig{Enabled: true, Endpoint: endpoint, APIKey: apiKey}
	}
}

// SetBrandTraceSiteKey wires the public BrandTrace site key. The runtime-config
// endpoint hands it to the dashboard, which loads the BrandTrace SDK only when
// the key is set.
func (s *Server) SetBrandTraceSiteKey(key string) {
	s.brandTraceSiteKey = key
}

// SetSelfReportingConfig exposes the ingest API key to the web frontend so it
// can report its own errors back into BugBarn, under environment. The
// runtime-config endpoint is public, so pass an ingest-scope key only.
func (s *Server) SetSelfReportingConfig(apiKey, project, environment string) {
	s.bugbarnSelf = bugbarnSelfConfig{}
	if apiKey != "" {
		s.bugbarnSelf = bugbarnSelfConfig{Enabled: true, APIKey: apiKey, Project: project, Environment: environment}
	}
}

// SetWorkerStatus wires the background worker's health status into the server
// so the health endpoint can report worker health.
func (s *Server) SetWorkerStatus(ws *worker.Status) {
	s.workerStatus = ws
}

// SetIngestHealth wires the ingest-liveness monitor's snapshot into the health
// endpoint so a stalled write pipeline surfaces as a 503 — the signal that was
// missing during the 2026-06-21 outage. Provided as a function so the API layer
// stays decoupled from the monitor's lifecycle.
func (s *Server) SetIngestHealth(snapshot func() ingesthealth.Snapshot) {
	s.ingestHealth = snapshot
}

// SetAutoApproveProjects controls whether the setup endpoint auto-approves
// new projects instead of creating them with status=pending.
func (s *Server) SetAutoApproveProjects(auto bool) {
	s.autoApproveProjects = auto
}

// SetRetentionDays records the deployment-wide event retention window, which
// bounds what a per-project override may be set to.
func (s *Server) SetRetentionDays(days int) {
	s.globalRetentionDays = days
}

// SetWriteForwarder configures the server to forward non-GET requests to
// an upstream writer instance. Used in reader mode (CQRS split).
func (s *Server) SetWriteForwarder(f *writeforward.Proxy) {
	s.writeForwarder = f
}

// SetHeldReplayer wires the held-events replayer into the projects service so
// approving a pending project drains its backlog. Writer-only.
func (s *Server) SetHeldReplayer(r projectsvc.HeldReplayer) {
	if s.projects != nil {
		s.projects.SetHeldReplayer(r)
	}
}

// SetMonitorReporter wires the reporter that opens issues for error check-ins
// and resolves them on recovery. Writer-only: readers forward check-ins.
func (s *Server) SetMonitorReporter(r monitorsvc.Reporter) {
	if s.monitors != nil {
		s.monitors.SetReporter(r)
	}
}

// SetIngestSpool wires a spool-backed forwarder for fire-and-forget ingest
// endpoints (events, logs, analytics). When set, those endpoints append to
// the on-disk spool and return 202 instead of forwarding synchronously, so
// writer downtime during deploys does not surface as 502s to SDKs.
func (s *Server) SetIngestSpool(sp *writeforward.Spool) {
	s.ingestSpool = sp
}

// SetDBPath sets the path to the SQLite database file for the backup endpoint.
func (s *Server) SetDBPath(path string) {
	s.dbPath = path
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
