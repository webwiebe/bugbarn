package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"
)

// heldForwardsTimeout bounds how long after SIGTERM a reader waits for the
// check-ins it holds for a restarting writer. With the 5s preStop and the
// client flushes after it, it stays inside terminationGracePeriodSeconds.
const heldForwardsTimeout = 55 * time.Second

// shutdownHTTP stops the server. A request still running at the deadline, such
// as a live stream or a held check-in, is expected and is not a failed shutdown.
func shutdownHTTP(server *http.Server, timeout time.Duration, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := server.Shutdown(ctx)
	if errors.Is(err, context.DeadlineExceeded) {
		logger.Warn("requests still running at shutdown", "waited", timeout.String())
		return nil
	}
	return err
}
