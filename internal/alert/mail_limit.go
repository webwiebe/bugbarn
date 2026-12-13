package alert

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

const (
	// defaultMailConcurrency is how many alert emails may hold an SMTP
	// connection at once.
	defaultMailConcurrency = 4
	// defaultMailQueue is how many more may wait for a free slot. Beyond that a
	// send is dropped: a relay that is down or throttling would otherwise
	// collect one goroutine and one connection per alert.
	defaultMailQueue = 64
)

// ErrEmailDropped is returned when an alert email was not sent because the
// send queue was full or the send gave up waiting for a slot.
var ErrEmailDropped = errors.New("alert email dropped")

// emailDroppedCounter counts alert emails that were never handed to the relay.
var emailDroppedCounter metric.Int64Counter

func init() {
	emailDroppedCounter, _ = tracing.Meter().Int64Counter(
		"bugbarn.alert.email_dropped",
		metric.WithDescription("Alert emails dropped before sending, by reason (queue_full, wait_aborted)."),
		metric.WithUnit("{email}"),
	)
}

// mailLimiter bounds the SMTP sends of one Deliverer: slots caps the sends in
// flight, queue caps how many more may wait for a slot, and a send beyond both
// is dropped.
type mailLimiter struct {
	slots   chan struct{}
	queue   int64
	waiting atomic.Int64
	dropped atomic.Int64
}

// newMailLimiter allows concurrent sends at once and queued more waiting.
func newMailLimiter(concurrent, queued int) *mailLimiter {
	return &mailLimiter{slots: make(chan struct{}, concurrent), queue: int64(queued)}
}

// Dropped reports how many sends were dropped since start.
func (l *mailLimiter) Dropped() int64 { return l.dropped.Load() }

// Acquire waits for a send slot. It returns a release func, or an error
// wrapping ErrEmailDropped when the queue is full or ctx ends first.
func (l *mailLimiter) Acquire(ctx context.Context) (func(), error) {
	release := func() { <-l.slots }
	select {
	case l.slots <- struct{}{}:
		return release, nil
	default:
	}

	if l.waiting.Add(1) > l.queue {
		l.waiting.Add(-1)
		l.countDropped(ctx, "queue_full")
		return nil, fmt.Errorf("%w: queue full", ErrEmailDropped)
	}
	defer l.waiting.Add(-1)

	select {
	case l.slots <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		l.countDropped(ctx, "wait_aborted")
		return nil, fmt.Errorf("%w: %w", ErrEmailDropped, ctx.Err())
	}
}

func (l *mailLimiter) countDropped(ctx context.Context, reason string) {
	l.dropped.Add(1)
	emailDroppedCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("reason", reason)))
}

// EmailDropped reports how many alert emails were dropped since start.
func (d *Deliverer) EmailDropped() int64 { return d.limiter.Dropped() }
