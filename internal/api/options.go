package api

import (
	"net"
	"strings"
	"time"
)

// Options is the deployment configuration a Server reads at start, the same
// for the writer, the single-process monolith and every reader. cmd/bugbarn
// builds it from config.Config once (apiOptions) and passes it to Apply, so a
// new option is added in one struct and one mapping, not in two start paths.
//
// Wiring that is not configuration stays a setter: the log hub, session store,
// write forwarder, ingest spool, OIDC client, digest and the other collaborators
// differ between roles on purpose.
type Options struct {
	BuildVersion string
	BuildCommit  string
	BuildTime    string

	// SessionSecret and PublicURL feed the setup endpoints.
	SessionSecret string
	PublicURL     string
	Environment   string

	// OIDCRefreshGrace zero keeps the 1h default.
	OIDCRefreshGrace time.Duration
	// TrustedProxies empty leaves client IPs as the socket reports them.
	TrustedProxies []*net.IPNet

	AutoApproveProjects bool
	RetentionDays       int
	// MaxSourceMapBytes zero keeps the 32 MiB default.
	MaxSourceMapBytes int64

	FunnelBarnEndpoint string
	FunnelBarnAPIKey   string
	BrandTraceSiteKey  string

	FrontendTracesURL     string
	FrontendTracesKey     string
	FrontendTracesService string
	// SpanBarnUIURL is the public SpanBarn address the Logs view links a trace id
	// to (<url>/traces/<id>). Empty leaves the id as plain text.
	SpanBarnUIURL string
}

// Apply sets every option through the same setters the tests and the role
// specific wiring use, so the guards on zero values stay in one place.
func (s *Server) Apply(o Options) {
	s.SetBuildInfo(o.BuildVersion, o.BuildCommit, o.BuildTime)
	s.SetSetupConfig(o.SessionSecret, o.PublicURL)
	s.SetAuthEnvironment(o.Environment)
	s.SetOIDCRefreshGrace(o.OIDCRefreshGrace)
	if len(o.TrustedProxies) > 0 {
		s.SetTrustedProxies(o.TrustedProxies)
	}
	s.SetAutoApproveProjects(o.AutoApproveProjects)
	s.SetRetentionDays(o.RetentionDays)
	s.SetMaxSourceMapBytes(o.MaxSourceMapBytes)
	s.SetFunnelBarnConfig(o.FunnelBarnEndpoint, o.FunnelBarnAPIKey)
	s.SetBrandTraceSiteKey(o.BrandTraceSiteKey)
	s.SetFrontendTraces(o.FrontendTracesURL, o.FrontendTracesKey, o.FrontendTracesService)
	s.spanBarnUIURL = strings.TrimRight(strings.TrimSpace(o.SpanBarnUIURL), "/")
}
