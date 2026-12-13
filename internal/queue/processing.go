package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
)

// DefaultWriter names the processing list of the one writer. The name must
// stay the same across restarts of that writer: the next start replays what
// the previous process left in the list (bugbarn#257).
const DefaultWriter = "writer"

// ProcessingKey is the Redis list that holds the entries a writer has taken
// off the write queue and not yet acked.
func ProcessingKey(writer string) string {
	return WriteQueueKey + ":processing:" + writer
}

// Delivery is one write-queue entry that a writer holds in its processing
// list until Ack removes it.
type Delivery struct {
	Items         []Item
	payload       string
	processingKey string
}

// Reserve blocks for up to brpopTimeout and moves the oldest write-queue entry
// into the processing list in one step (BLMOVE), then returns it. Returns
// (nil, nil) when the timeout expires with no entry.
//
// A reply that never reaches the writer leaves the entry in the processing
// list, where RecoverProcessing finds it; with BRPOP that entry was gone.
// Like Consume, it does not log a failure; the caller logs it once.
func (q *RedisQueue) Reserve(ctx context.Context, processingKey string) (*Delivery, error) {
	// The span starts after the blocking call returns. An idle wait runs to
	// brpopTimeout (5 s) and a span around it made the service p90 measure how
	// long the worker waits for work. The consumeCounter idle-timeout outcome
	// counts the idle waits; the wait that preceded a delivery is an attribute.
	began := time.Now()
	payload, err := q.client.BLMove(ctx, WriteQueueKey, processingKey, "RIGHT", "LEFT", brpopTimeout).Result()
	q.stalls.observe(ctx, "blmove", time.Since(began), err, true)
	if errors.Is(err, redis.Nil) {
		consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "idle-timeout")))
		return nil, nil
	}
	ctx, span := startDeliverySpan(ctx, "queue.Reserve", time.Since(began))
	defer span.End()
	if err != nil {
		err = fmt.Errorf("queue: blmove: %w", err)
		span.SetStatus(codes.Error, err.Error())
		consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "error")))
		return nil, err
	}
	d := &Delivery{payload: payload, processingKey: processingKey}
	if err := json.Unmarshal([]byte(payload), &d.Items); err != nil {
		// An entry that does not decode never will. Remove it so it is not
		// replayed on every start.
		err = fmt.Errorf("queue: unmarshal: %w", err)
		if ackErr := q.Ack(ctx, d); ackErr != nil {
			err = errors.Join(err, ackErr)
		}
		span.SetStatus(codes.Error, err.Error())
		consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "error")))
		return nil, err
	}
	span.SetAttributes(attribute.Int("queue.item_count", len(d.Items)))
	consumeCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("outcome", "success")))
	return d, nil
}

// Ack removes a delivered entry from the processing list. Call it once the
// entry's items have a final disposition (stored, parked or dropped), or once
// an unfinished tail is back on the write queue.
func (q *RedisQueue) Ack(ctx context.Context, d *Delivery) error {
	err := q.do(ctx, "lrem", func(ctx context.Context) error {
		return q.client.LRem(ctx, d.processingKey, 1, d.payload).Err()
	})
	if err != nil {
		return fmt.Errorf("queue: lrem: %w", err)
	}
	return nil
}

// RecoverProcessing moves every entry left in the processing list back to the
// consuming end of the write queue, oldest first, and returns how many moved.
// The writer calls it on start, before Reserve: anything still in its list
// belongs to a previous process that stopped before acking.
func (q *RedisQueue) RecoverProcessing(ctx context.Context, processingKey string) (int, error) {
	moved := 0
	for {
		// The processing list holds the newest entry on the left. Taking from
		// the left and pushing on the consuming (right) end leaves the oldest
		// entry rightmost, so it is the next one Reserve takes.
		done := false
		err := q.do(ctx, "lmove", func(ctx context.Context) error {
			err := q.client.LMove(ctx, processingKey, WriteQueueKey, "LEFT", "RIGHT").Err()
			if errors.Is(err, redis.Nil) {
				done = true
				return nil
			}
			return err
		})
		if err == nil && done {
			return moved, nil
		}
		if err != nil {
			return moved, fmt.Errorf("queue: lmove: %w", err)
		}
		moved++
	}
}

// ProcessingLen returns the number of entries in a processing list.
func (q *RedisQueue) ProcessingLen(ctx context.Context, processingKey string) (int64, error) {
	var n int64
	err := q.do(ctx, "llen", func(ctx context.Context) (err error) {
		n, err = q.client.LLen(ctx, processingKey).Result()
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("queue: llen: %w", err)
	}
	return n, nil
}
