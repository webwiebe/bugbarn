package api

import (
	"net/http"
)

type funnelBarnConfig struct {
	Enabled  bool   `json:"enabled"`
	Endpoint string `json:"endpoint,omitempty"`
	APIKey   string `json:"apiKey,omitempty"`
}

// brandTraceConfig carries the public BrandTrace site key. Site keys are
// allow-listed per origin, so serving one to the page leaks nothing.
type brandTraceConfig struct {
	Enabled bool   `json:"enabled"`
	SiteKey string `json:"siteKey,omitempty"`
}

type bugbarnSelfConfig struct {
	Enabled bool   `json:"enabled"`
	APIKey  string `json:"apiKey,omitempty"`
	Project string `json:"project,omitempty"`
	// Environment the dashboard puts on its own error reports.
	Environment string `json:"environment,omitempty"`
}

type oidcConfigOut struct {
	Enabled          bool   `json:"enabled"`
	LoginURL         string `json:"loginURL,omitempty"`
	SwitchAccountURL string `json:"switchAccountURL,omitempty"`
	EndSessionURL    string `json:"endSessionURL,omitempty"`
}

// iambarnConfig carries the non-secret values the hosted IAMBarn web
// components need to render the signed-in user's menu and profile editor.
// The SPA loads {serverURL}/widget/iambarn-widget.iife.js and mounts the
// <iambarn-user-menu>/<iambarn-profile> elements with these attributes.
type iambarnConfig struct {
	ServerURL             string `json:"serverURL,omitempty"`
	ClientID              string `json:"clientID,omitempty"`
	PostLogoutRedirectURI string `json:"postLogoutRedirectURI,omitempty"`
}

// spanBarnConfig tells the SPA whether to start the SpanBarn browser SDK and
// where to send spans. The key stays on the server (see frontend_traces.go).
type spanBarnConfig struct {
	Enabled  bool   `json:"enabled"`
	Endpoint string `json:"endpoint,omitempty"`
	Service  string `json:"service,omitempty"`
	// UIURL is the public SpanBarn address trace ids in the Logs view link to.
	UIURL string `json:"ui_url,omitempty"`
}

type runtimeConfigBody struct {
	SpanBarn   spanBarnConfig    `json:"spanbarn"`
	FunnelBarn funnelBarnConfig  `json:"funnelbarn"`
	BrandTrace brandTraceConfig  `json:"brandtrace"`
	BugBarn    bugbarnSelfConfig `json:"bugbarn"`
	OIDC       oidcConfigOut     `json:"oidc"`
	IAMBarn    iambarnConfig     `json:"iambarn"`
}

// serveRuntimeConfig returns public (non-secret) configuration that the web
// frontend needs at startup. This endpoint requires no authentication so the
// frontend can fetch it before the user logs in.
//
// FunnelBarn analytics tracking is opt-in: the funnelbarn block is only
// enabled when BUGBARN_FUNNELBARN_ENDPOINT is set in the server's environment.
func (s *Server) serveRuntimeConfig(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.buildRuntimeConfig())
}

// buildRuntimeConfig assembles the public configuration from what the server
// has switched on.
func (s *Server) buildRuntimeConfig() runtimeConfigBody {
	cfg := runtimeConfigBody{}
	if s.frontendTraces != nil {
		cfg.SpanBarn = spanBarnConfig{Enabled: true, Endpoint: frontendTracesBase, Service: s.frontendTraces.service}
	}
	s.addTelemetryConfig(&cfg)
	if s.oidc != nil {
		cfg.OIDC = oidcConfigOut{
			Enabled:          true,
			LoginURL:         "/api/v1/oidc/login",
			SwitchAccountURL: "/api/v1/oidc/login?prompt=login",
			EndSessionURL:    s.oidc.LogoutURL(),
		}
		cfg.IAMBarn = iambarnConfig{
			ServerURL:             s.oidc.Issuer(),
			ClientID:              s.oidc.Config().ClientID,
			PostLogoutRedirectURI: s.oidc.PostLogoutRedirectURI(),
		}
	}
	cfg.SpanBarn.UIURL = s.spanBarnUIURL
	return cfg
}

// addTelemetryConfig fills the analytics and self-reporting blocks the server
// has switched on.
func (s *Server) addTelemetryConfig(cfg *runtimeConfigBody) {
	if s.funnelBarnEndpoint != "" {
		cfg.FunnelBarn = funnelBarnConfig{
			Enabled:  true,
			Endpoint: s.funnelBarnEndpoint,
			APIKey:   s.funnelBarnAPIKey,
		}
	}
	if s.brandTraceSiteKey != "" {
		cfg.BrandTrace = brandTraceConfig{Enabled: true, SiteKey: s.brandTraceSiteKey}
	}
	if s.selfAPIKey != "" {
		cfg.BugBarn = bugbarnSelfConfig{
			Enabled:     true,
			APIKey:      s.selfAPIKey,
			Project:     s.selfProject,
			Environment: s.selfEnvironment,
		}
	}
}
