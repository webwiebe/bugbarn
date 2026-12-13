package main

import (
	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/config"
)

// frontendTracesService names the dashboard in the spans it relays to SpanBarn.
const frontendTracesService = "bugbarn-web"

// apiOptions maps the process configuration to what an API server reads at
// start. The writer, the single-process monolith and every reader call it, so
// the three start paths cannot drift on a setting.
func apiOptions(cfg config.Config) api.Options {
	return api.Options{
		BuildVersion:          Version,
		BuildCommit:           Commit,
		BuildTime:             BuildTime,
		SessionSecret:         cfg.SessionSecret,
		PublicURL:             cfg.PublicURL,
		Environment:           cfg.Environment,
		OIDCRefreshGrace:      cfg.OIDCRefreshGrace,
		TrustedProxies:        cfg.TrustedProxies,
		AutoApproveProjects:   cfg.AutoApproveProjects,
		RetentionDays:         cfg.EventRetentionDays,
		MaxSourceMapBytes:     cfg.MaxSourceMapBytes,
		FunnelBarnEndpoint:    cfg.FunnelBarnEndpoint,
		FunnelBarnAPIKey:      cfg.FunnelBarnAPIKey,
		BrandTraceSiteKey:     cfg.BrandTraceSiteKey,
		FrontendTracesURL:     cfg.FrontendTracesURL,
		FrontendTracesKey:     cfg.FrontendTracesKey,
		FrontendTracesService: frontendTracesService,
		SpanBarnUIURL:         cfg.SpanBarnUIURL,
	}
}
