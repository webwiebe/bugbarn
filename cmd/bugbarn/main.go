package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/wiebe-xyz/bugbarn/internal/cli"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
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

// run owns process wiring. It loads the config and logging, hands a subcommand
// or a reader its own path, and runs the writer through its phases: open
// storage, start the background jobs, build the API server and serve.
func run() error {
	Version = resolveVersion(Version, os.Getenv("BUGBARN_VERSION"))
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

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

	if handled, err := runSubcommand(cfg, os.Args[1:]); handled {
		return err
	}

	if err := refuseSecondServer(cfg.Addr, os.Stderr); err != nil {
		return err
	}

	if cfg.Mode == "reader" {
		return runReader(cfg, logHandler)
	}

	if cfg.SessionSecret == "" {
		logger.Warn("BUGBARN_SESSION_SECRET is not set; a random per-process secret will be used — " +
			"sessions will not survive a restart and will be rejected by any reader/replica. Set it in any multi-process deployment.")
	}

	ws, err := openWriterStorage(cfg, logger)
	if err != nil {
		return err
	}
	defer ws.Close()

	ctx, stop := notifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	jobs := startBackgroundJobs(ctx, cfg, ws, logHandler, logger)
	defer jobs.closeTelemetry()

	server, err := buildAPIServer(ctx, cfg, ws, jobs)
	if err != nil {
		return err
	}
	return serveUntilDone(ctx, stop, server, cfg, jobs)
}

// runSubcommand runs the admin subcommand named by args[0], if there is one.
// handled is false when args name none and the process should serve.
func runSubcommand(cfg config.Config, args []string) (handled bool, err error) {
	if len(args) == 0 {
		return false, nil
	}
	switch args[0] {
	case "version", "--version", "-v":
		fmt.Printf("bugbarn %s (built %s)\n", Version, BuildTime)
		return true, nil
	case "worker-once":
		return true, runWorkerOnce(cfg)
	case "user":
		return true, cli.RunUser(cfg, args[1:])
	case "project":
		if len(args) > 1 && args[1] == "approve" {
			return true, runProjectApprove(cfg, args[2:])
		}
		return true, cli.RunProject(cfg, args[1:])
	case "key-request":
		return true, runKeyRequest(cfg, args[1:])
	case "help", "--help", "-h":
		fmt.Print(usageText)
		return true, nil
	case "apikey":
		return true, cli.RunAPIKey(cfg, args[1:])
	case "db":
		return true, cli.RunDB(cfg, args[1:])
	}
	// A mistyped command must not start a server. Flags fall through: the test
	// binary passes its own to run().
	if args[0] != "serve" && !strings.HasPrefix(args[0], "-") {
		fmt.Fprint(os.Stderr, usageText)
		return true, fmt.Errorf("unknown command %q", args[0])
	}
	return false, nil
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
