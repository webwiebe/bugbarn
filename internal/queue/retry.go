package queue

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// retryPolicy is how often a non-blocking queue command is repeated after a
// transient failure before it reports an error (spec 007 FR-721). The default
// makes four attempts and waits 2 s, 4 s and 8 s between them, so a command
// that keeps failing reports after at least 14 s, longer than the 5 s stalls a
// slow disk causes.
type retryPolicy struct {
	attempts int
	backoff  []time.Duration // wait after attempt n, last value repeats
	sleep    func(ctx context.Context, d time.Duration) error
}

func defaultRetryPolicy() retryPolicy {
	return retryPolicy{
		attempts: 4,
		backoff:  []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second},
		sleep:    sleepContext,
	}
}

// SetRetry replaces the retry policy: attempts is the total number of attempts
// per command (1 turns retrying off) and backoff the waits between them. A
// caller that wraps the queue in its own retry loop, or a test that needs a
// failure at once, uses it. Call it before the queue is shared.
func (q *RedisQueue) SetRetry(attempts int, backoff ...time.Duration) {
	q.retry.attempts = attempts
	q.retry.backoff = backoff
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func (p retryPolicy) wait(attempt int) time.Duration {
	if len(p.backoff) == 0 {
		return 0
	}
	if attempt > len(p.backoff) {
		attempt = len(p.backoff)
	}
	return p.backoff[attempt-1]
}

// do runs fn, repeating it per the retry policy while it fails with a transient
// error and ctx is alive. Every attempt feeds the stall tracker. It returns the
// last error.
func (q *RedisQueue) do(ctx context.Context, op string, fn func(context.Context) error) error {
	var err error
	for attempt := 1; ; attempt++ {
		began := q.stalls.now()
		err = fn(ctx)
		q.stalls.observe(ctx, op, q.stalls.now().Sub(began), err, false)
		if err == nil || ctx.Err() != nil || !transient(err) {
			return err
		}
		if attempt >= q.retry.attempts {
			if q.retry.attempts > 1 {
				q.stalls.gaveUp(ctx, op, q.stalls.now().Sub(began), err)
			}
			return err
		}
		opRetries.Add(ctx, 1, metric.WithAttributes(attribute.String("op", op)))
		if q.retry.sleep(ctx, q.retry.wait(attempt)) != nil {
			return err
		}
	}
}

// transient reports whether repeating the command can help: a timeout, a
// dropped connection or a server that is loading or busy. A server error such
// as WRONGTYPE comes back the same every time.
func transient(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var re redis.Error
	if errors.As(err, &re) {
		msg := re.Error()
		for _, p := range []string{"LOADING", "BUSY", "TRYAGAIN", "MASTERDOWN", "CLUSTERDOWN"} {
			if strings.HasPrefix(msg, p) {
				return true
			}
		}
		return false
	}
	// A network error, a timeout, EOF or an unexpected connection reset.
	return isTimeout(err) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || isNetwork(err)
}

func isNetwork(err error) bool {
	var ne net.Error
	return errors.As(err, &ne)
}
