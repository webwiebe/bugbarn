package main

import (
	"log/slog"
	"net/http"
	"time"

	funnelbarn "github.com/webwiebe/funnelbarn/sdks/go"
	bb "github.com/wiebe-xyz/bugbarn-go"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// What the reader and the writer share of starting, serving and stopping. Each
// role wires its own collaborators; the reporting clients, the HTTP stack and
// the listener are built here so the two cannot drift.

// startReporting turns on the opt-in self-report and FunnelBarn clients and
// returns the logger to use from here on, plus whether self-reporting is on.
func startReporting(cfg config.Config, logHandler slog.Handler, logger *slog.Logger) (*slog.Logger, bool) {
	logger, selfReporting := startSelfReporting(cfg, logHandler, logger)
	startFunnelBarn(cfg, logger)
	return logger, selfReporting
}

// newHTTPServer wraps the API in the tracing, panic-recovery (only when
// self-reporting) and metrics layers, and returns the server for cfg.Addr.
func newHTTPServer(cfg config.Config, apiServer http.Handler, selfReporting bool) *http.Server {
	handler := tracing.Middleware(apiServer)
	if selfReporting {
		handler = bb.RecoverMiddleware(handler)
	}
	return &http.Server{
		Addr:    cfg.Addr,
		Handler: withMetrics(handler),
	}
}

// listen runs the listener in the background and reports how it ended.
func listen(server *http.Server) <-chan error {
	errCh := make(chan error, 1)
	go func() {
		errCh <- server.ListenAndServe()
	}()
	return errCh
}

// flushReporting sends what the reporting clients still hold. Each wait is
// bounded so a down endpoint cannot block pod termination.
func flushReporting(selfReporting, funnelbarnOn bool, logger *slog.Logger) {
	if selfReporting {
		bb.Shutdown(2 * time.Second)
	}
	if funnelbarnOn {
		if err := funnelbarn.Shutdown(5 * time.Second); err != nil {
			logger.Warn("funnelbarn shutdown", "error", err)
		}
	}
}
