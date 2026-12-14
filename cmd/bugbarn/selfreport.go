package main

import (
	"context"
	"log/slog"

	"github.com/wiebe-xyz/bugbarn/internal/api"
	"github.com/wiebe-xyz/bugbarn/internal/auth"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// shareSelfReportKey hands the self-report key to the dashboard so the browser
// reports its own errors. The writer and the readers both serve the dashboard.
// The runtime-config endpoint is public, so only a key the authorizer knows as
// ingest-scope is shared; any other key stays in the process.
func shareSelfReportKey(
	ctx context.Context, server *api.Server, authorizer *auth.Authorizer, cfg config.Config, logger *slog.Logger,
) {
	if cfg.Self.Endpoint == "" || cfg.Self.APIKey == "" {
		return
	}
	key, ok, err := authorizer.CheckIdentity(ctx, cfg.Self.APIKey, cfg.Self.Project)
	if err != nil || !ok || !authorizer.Enabled() || key.Scope != domain.APIKeyScopeIngest {
		logger.Warn("dashboard error reporting is off: the self-report key is not a known ingest key",
			"known", ok, "scope", key.Scope, "error", err)
		return
	}
	server.SetSelfReportingConfig(cfg.Self.APIKey, cfg.Self.Project, cfg.Environment)
}
