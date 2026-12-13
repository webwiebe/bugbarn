package queue

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"sync"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// Stall thresholds (spec 007 FR-720 to FR-723). A node with a slow disk stalls
// Redis now and then. A stall the retries absorb is normal, however long one
// attempt took: it only feeds the metrics. The alert fires when a command still
// fails after its last retry (the queue was unreachable for the whole backoff),
// or when more than timeoutLimit attempts time out within timeoutWindow. The
// client timeout is longer than stallLimit, so an alert on every attempt over
// stallLimit would file an issue for each single absorbed timeout (BUG-173).
// The values start from the owner's decision of 2026-12-12 and are meant to be
// adjusted from a week of the metrics below.
const (
	stallLimit    = 5 * time.Second
	timeoutLimit  = 10
	timeoutWindow = time.Hour
	// stallAlertEvery is the least time between two out-of-hand reports from
	// one process, so an ongoing stall files one issue and not one per command.
	stallAlertEvery = time.Hour
)

var (
	opDuration   metric.Float64Histogram
	opTimeouts   metric.Int64Counter
	opStalls     metric.Int64Counter
	opRetries    metric.Int64Counter
	opDurationBk = []float64{0.001, 0.005, 0.01, 0.05, 0.1, 0.25, 0.5, 1, 2, 3, 5, 8, 12}
)

func init() {
	m := tracing.Meter()
	opDuration, _ = m.Float64Histogram(
		"bugbarn.queue.op.duration",
		metric.WithDescription("Duration of one non-blocking write-queue command attempt, by command."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(opDurationBk...),
	)
	opTimeouts, _ = m.Int64Counter(
		"bugbarn.queue.timeouts",
		metric.WithDescription("Write-queue command attempts that timed out, by command."),
		metric.WithUnit("{attempt}"),
	)
	opStalls, _ = m.Int64Counter(
		"bugbarn.queue.stalls",
		metric.WithDescription("Write-queue command attempts that took longer than 5 s, by command."),
		metric.WithUnit("{attempt}"),
	)
	opRetries, _ = m.Int64Counter(
		"bugbarn.queue.retries",
		metric.WithDescription("Write-queue command attempts repeated after a transient failure, by command."),
		metric.WithUnit("{attempt}"),
	)
}

// stallTracker records every queue command attempt and reports once an hour
// when stalls are out of hand. Below the thresholds it only counts.
type stallTracker struct {
	mu        sync.Mutex
	now       func() time.Time
	timeouts  []time.Time // timeouts inside timeoutWindow, oldest first
	lastAlert time.Time
}

func newStallTracker() *stallTracker {
	return &stallTracker{now: time.Now}
}

// observe records one attempt of command op that took d and ended with err.
// blocking marks commands that wait on purpose (BLMOVE, BRPOP): their duration
// says nothing about the disk, so only their timeouts count.
func (s *stallTracker) observe(ctx context.Context, op string, d time.Duration, err error, blocking bool) {
	attrs := metric.WithAttributes(attribute.String("op", op))
	stalled := !blocking && d > stallLimit
	if !blocking {
		opDuration.Record(ctx, d.Seconds(), attrs)
	}
	timedOut := isTimeout(err)
	if timedOut {
		opTimeouts.Add(ctx, 1, attrs)
	}
	if stalled {
		opStalls.Add(ctx, 1, attrs)
	}
	if !timedOut {
		return
	}
	reason, recent, report := s.assess(true, false)
	if report {
		s.report(ctx, reason, op, d, recent, err)
	}
}

// gaveUp reports a command that failed with a transient error on its last
// attempt: the queue stayed unreachable for the whole retry backoff.
func (s *stallTracker) gaveUp(ctx context.Context, op string, d time.Duration, err error) {
	reason, recent, report := s.assess(false, true)
	if report {
		s.report(ctx, reason, op, d, recent, err)
	}
}

func (s *stallTracker) report(ctx context.Context, reason, op string, d time.Duration, recent int, err error) {
	// One ERROR per hour per process is the out-of-hand alert; selflog files it
	// as an issue. Everything below the thresholds stays a counter.
	slog.ErrorContext(ctx, "write queue stalls are out of hand",
		"reason", reason,
		"op", op,
		"attempt_seconds", d.Seconds(),
		"timeouts_last_hour", recent,
		"error", err,
	)
}

// assess adds a timeout to the rolling window and decides whether this attempt
// makes stalls out of hand and no report went out in the last stallAlertEvery.
// exhausted marks a command that failed after its last retry.
func (s *stallTracker) assess(timedOut, exhausted bool) (reason string, recent int, report bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if timedOut {
		s.timeouts = append(s.timeouts, now)
	}
	cut := 0
	for cut < len(s.timeouts) && now.Sub(s.timeouts[cut]) > timeoutWindow {
		cut++
	}
	s.timeouts = s.timeouts[cut:]
	recent = len(s.timeouts)
	switch {
	case exhausted:
		reason = "a command failed after all its retries"
	case recent > timeoutLimit:
		reason = "more than 10 command timeouts in an hour"
	default:
		return "", recent, false
	}
	if !s.lastAlert.IsZero() && now.Sub(s.lastAlert) < stallAlertEvery {
		return reason, recent, false
	}
	s.lastAlert = now
	return reason, recent, true
}

// isTimeout reports whether err is a timeout: a network timeout from the Redis
// client or an expired deadline. A canceled context is a shutdown and no timeout.
func isTimeout(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
