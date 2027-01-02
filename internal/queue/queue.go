// Package queue implements the BugBarn write queue: a durable Redis list that
// decouples ingest producers (reader pods) from the single SQLite writer.
//
// Producers LPUSH batches of Items and return immediately; the single consumer
// (the writer pod) moves each entry into its processing list with BLMOVE
// (Reserve), drains at its own pace and acks once the entry is stored. This replaces the
// reader→writer HTTP forwarding from spec 006, whose timeout-driven retries
// could overwhelm the writer under load. See specs/007-redis-write-queue.
package queue

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// publishCounter and consumeCounter are the write-queue producer/consumer
// instruments, built once from the global meter (see tracing.Meter) rather
// than recreated per call.
var (
	publishCounter metric.Int64Counter
	consumeCounter metric.Int64Counter
)

func init() {
	m := tracing.Meter()
	publishCounter, _ = m.Int64Counter(
		"bugbarn.queue.publish",
		metric.WithDescription("Write-queue Publish calls, by outcome."),
		metric.WithUnit("{call}"),
	)
	consumeCounter, _ = m.Int64Counter(
		"bugbarn.queue.consume",
		metric.WithDescription("Write-queue Consume calls, by outcome."),
		metric.WithUnit("{call}"),
	)
}

// WriteQueueKey is the Redis list backing the write queue.
const WriteQueueKey = "bugbarn:write-queue"

const (
	// maxItemsPerBatch caps how many Items are packed into a single list entry,
	// bounding the size of any one list entry.
	maxItemsPerBatch = 500
	// brpopTimeout is how long Consume and Reserve block waiting for an entry
	// before returning nil so the caller can re-check its context and loop.
	brpopTimeout = 5 * time.Second
)

// Kind discriminates the payload a queue Item carries.
const (
	KindEvent = "event"
	KindLog   = "log"
	// KindSecurity and KindMetrics carry Vector NDJSON batches for the
	// telemetry files (internal/telemetry). They are not project-scoped.
	KindSecurity = "security"
	KindMetrics  = "metrics"
	// KindCheckIn is a monitor check-in the reader could not hand to the
	// writer. Its body is a CheckIn and ReceivedAt is when the job sent it.
	KindCheckIn = "checkin"
	// KindPageView is a collect call body; ReceivedAt is the page view time.
	KindPageView = "pageview"
)

// CheckIn is the body of a KindCheckIn item. The reader has resolved the
// project and validated the fields.
type CheckIn struct {
	ProjectID int64  `json:"projectId"`
	Slug      string `json:"slug"`
	Status    string `json:"status"`
	Message   string `json:"message,omitempty"`
	Interval  string `json:"interval,omitempty"`
	Grace     string `json:"grace,omitempty"`
	Schedule  string `json:"schedule,omitempty"`
	Timezone  string `json:"timezone,omitempty"`
}

// Item is a single decoupled write. It mirrors the relevant fields of
// spool.Record plus a Kind discriminator so the consumer can dispatch the raw
// body to the right pipeline (event persistence vs log insert).
type Item struct {
	Kind        string    `json:"kind"`
	IngestID    string    `json:"ingestId,omitempty"`
	ReceivedAt  time.Time `json:"receivedAt"`
	ContentType string    `json:"contentType,omitempty"`
	ProjectSlug string    `json:"projectSlug,omitempty"`
	BodyBase64  string    `json:"bodyBase64"`
}

// RedisQueue is a durable write queue backed by a Redis list.
type RedisQueue struct {
	client *redis.Client
	retry  retryPolicy
	stalls *stallTracker
}

// clientTimeout is the read and write timeout of the Redis client unless the
// URL sets its own. The go-redis default of 3 s fails a command during a 5 s
// disk stall on the Redis node; 6 s lets such a stall finish inside one attempt.
const clientTimeout = 6 * time.Second

// newRedisQueue builds a queue around a client for opts, with the default
// timeouts, retry policy and stall tracker.
func newRedisQueue(opts *redis.Options) *RedisQueue {
	if opts.ReadTimeout == 0 {
		opts.ReadTimeout = clientTimeout
	}
	if opts.WriteTimeout == 0 {
		opts.WriteTimeout = clientTimeout
	}
	return &RedisQueue{client: redis.NewClient(opts), retry: defaultRetryPolicy(), stalls: newStallTracker()}
}

// NewRedisQueue connects to Redis at redisURL and verifies connectivity.
func NewRedisQueue(redisURL string) (*RedisQueue, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("queue: parse redis url: %w", err)
	}
	q := newRedisQueue(opts)

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := q.client.Ping(ctx).Err(); err != nil {
		_ = q.client.Close()
		return nil, fmt.Errorf("queue: redis ping: %w", err)
	}
	return q, nil
}

// NewRedisQueueLazy builds a queue client without verifying connectivity; the
// connection is established on first use. Use where startup must not block or
// fail on Redis being briefly unavailable — e.g. reader producers, whose local
// spool buffers ingest until the drain can reach Redis.
func NewRedisQueueLazy(redisURL string) (*RedisQueue, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("queue: parse redis url: %w", err)
	}
	return newRedisQueue(opts), nil
}

// NewRedisQueueWithRetry connects to Redis, retrying with capped exponential
// backoff until ctx is canceled or the connection succeeds. Used in writer
// mode, where the Redis queue pod may start after the writer during a rolling
// deploy.
func NewRedisQueueWithRetry(ctx context.Context, redisURL string) (*RedisQueue, error) {
	opts, err := redis.ParseURL(redisURL)
	if err != nil {
		return nil, fmt.Errorf("queue: parse redis url: %w", err)
	}

	backoff := time.Second
	for {
		q := newRedisQueue(opts)
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err := q.client.Ping(pingCtx).Err()
		cancel()
		if err == nil {
			return q, nil
		}
		_ = q.client.Close()

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("queue: context canceled waiting for redis: %w", ctx.Err())
		case <-time.After(backoff):
			if backoff < 30*time.Second {
				backoff *= 2
			}
		}
	}
}

// Publish serializes items as JSON and LPUSHes them to the queue in batches of
// up to maxItemsPerBatch. Producers call this after a record is durably in the
// local spool; the spool cursor advances only once Publish returns nil.
func (q *RedisQueue) Publish(ctx context.Context, items []Item) error {
	ctx, span := tracing.Tracer().Start(ctx, "queue.Publish",
		trace.WithAttributes(
			attribute.String("queue.name", WriteQueueKey),
			attribute.Int("queue.item_count", len(items)),
		),
	)
	defer span.End()

	batchCount := 0
	for i := 0; i < len(items); i += maxItemsPerBatch {
		end := i + maxItemsPerBatch
		if end > len(items) {
			end = len(items)
		}
		data, err := json.Marshal(items[i:end])
		if err != nil {
			err = fmt.Errorf("queue: marshal: %w", err)
			span.SetStatus(codes.Error, err.Error())
			slog.ErrorContext(ctx, "queue: publish marshal failed", "queue", WriteQueueKey, "error", err)
			publishCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "error")))
			return err
		}
		err = q.do(ctx, "lpush", func(ctx context.Context) error {
			return q.client.LPush(ctx, WriteQueueKey, data).Err()
		})
		if err != nil {
			err = fmt.Errorf("queue: lpush: %w", err)
			span.SetStatus(codes.Error, err.Error())
			// No log here: the spool keeps the record and the caller retries it, and
			// the caller logs the failure once (bugbarn#255, #269).
			publishCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "error")))
			return err
		}
		batchCount++
	}
	span.SetAttributes(attribute.Int("queue.batch_count", batchCount))
	publishCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "success")))
	return nil
}

// Consume blocks for up to brpopTimeout waiting for a batch, pops it and
// returns it. Returns (nil, nil) when the timeout expires with no items.
// Popping removes the entry before the caller has it, so the writer uses
// Reserve and Ack instead; Consume serves tests and tools that read the queue.
// It does not log a failure: the caller logs it once (ingestproc.Consumer.Run),
// since every ERROR record files an issue through selflog (bugbarn#255).
func (q *RedisQueue) Consume(ctx context.Context) ([]Item, error) {
	// The span starts after the blocking call returns, as in Reserve.
	began := time.Now()
	result, err := q.client.BRPop(ctx, brpopTimeout, WriteQueueKey).Result()
	q.stalls.observe(ctx, "brpop", time.Since(began), err, true)
	if err == redis.Nil {
		// Timeout with no items is the expected idle case, not a failure.
		consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "idle-timeout")))
		return nil, nil
	}
	ctx, span := startDeliverySpan(ctx, "queue.Consume", time.Since(began))
	defer span.End()
	if err != nil {
		err = fmt.Errorf("queue: brpop: %w", err)
		span.SetStatus(codes.Error, err.Error())
		consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "error")))
		return nil, err
	}
	// result[0] = key, result[1] = JSON payload.
	var items []Item
	if err := json.Unmarshal([]byte(result[1]), &items); err != nil {
		err = fmt.Errorf("queue: unmarshal: %w", err)
		span.SetStatus(codes.Error, err.Error())
		consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "error")))
		return nil, err
	}
	span.SetAttributes(attribute.Int("queue.item_count", len(items)))
	consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "success")))
	return items, nil
}

// startDeliverySpan starts the span for a queue read that returned an entry or
// an error. waited is how long the blocking call took.
func startDeliverySpan(ctx context.Context, name string, waited time.Duration) (context.Context, trace.Span) {
	return tracing.Tracer().Start(ctx, name, trace.WithAttributes(
		attribute.String("queue.name", WriteQueueKey),
		attribute.Int64("queue.wait_ms", waited.Milliseconds()),
	))
}

// Len returns the current depth of the write queue (number of list entries, not
// individual items). Used for health and backpressure metrics.
func (q *RedisQueue) Len(ctx context.Context) (int64, error) {
	var n int64
	err := q.do(ctx, "llen", func(ctx context.Context) (err error) {
		n, err = q.client.LLen(ctx, WriteQueueKey).Result()
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("queue: llen: %w", err)
	}
	return n, nil
}

// Oldest identifies the entry the consumer takes next, without taking it, and
// returns when its first item was received. The id is a hash of the entry, so it
// changes once the consumer has taken it. An empty queue returns an empty id; an
// entry that does not decode returns a zero time.
func (q *RedisQueue) Oldest(ctx context.Context) (string, time.Time, error) {
	var payload string
	empty := false
	err := q.do(ctx, "lindex", func(ctx context.Context) (err error) {
		payload, err = q.client.LIndex(ctx, WriteQueueKey, -1).Result()
		if errors.Is(err, redis.Nil) {
			empty = true
			return nil
		}
		return err
	})
	if err != nil {
		return "", time.Time{}, fmt.Errorf("queue: lindex: %w", err)
	}
	if empty {
		return "", time.Time{}, nil
	}
	var received time.Time
	var items []Item
	if json.Unmarshal([]byte(payload), &items) == nil && len(items) > 0 {
		received = items[0].ReceivedAt
	}
	sum := sha256.Sum256([]byte(payload))
	return hex.EncodeToString(sum[:]), received, nil
}

// Close releases the underlying Redis connection.
func (q *RedisQueue) Close() error {
	return q.client.Close()
}
