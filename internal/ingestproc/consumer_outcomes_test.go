package ingestproc

import (
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"

	"github.com/wiebe-xyz/bugbarn/internal/queue"
)

// cancelOnWarn cancels a context when the consumer logs a warning, which lets
// a test land a shutdown in the middle of one item without a timing race.
type cancelOnWarn struct {
	slog.Handler
	cancel context.CancelFunc
}

// NewConsumer derives its logger with With, which would otherwise return the
// inner handler and drop the cancel hook.
func (h cancelOnWarn) WithAttrs(a []slog.Attr) slog.Handler {
	return cancelOnWarn{Handler: h.Handler.WithAttrs(a), cancel: h.cancel}
}

func (h cancelOnWarn) WithGroup(n string) slog.Handler {
	return cancelOnWarn{Handler: h.Handler.WithGroup(n), cancel: h.cancel}
}

func (h cancelOnWarn) Handle(ctx context.Context, r slog.Record) error {
	if r.Level == slog.LevelWarn {
		h.cancel()
	}
	return h.Handler.Handle(ctx, r)
}

// A shutdown that lands during an item whose outcome is final must requeue
// only the items after it: the finished one is acked, not replayed.
func TestShutdownAfterAFinalOutcomeRequeuesOnlyTheTail(t *testing.T) {
	t.Parallel()
	mr, err := miniredis.Run()
	if err != nil {
		t.Fatalf("miniredis: %v", err)
	}
	t.Cleanup(mr.Close)
	q := newTestQueue(t, mr.Addr())
	t.Cleanup(func() { q.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	logger := slog.New(cancelOnWarn{Handler: slog.NewTextHandler(io.Discard, nil), cancel: cancel})
	c := NewConsumer(q, nil, nil, nil, logger)

	items := []queue.Item{
		{Kind: "mystery", IngestID: "first", ReceivedAt: time.Now().UTC()},
		{Kind: "mystery", IngestID: "second", ReceivedAt: time.Now().UTC()},
	}
	if !c.processBatch(ctx, items) {
		t.Fatal("processBatch = false, want the entry acked once the tail is requeued")
	}
	got, err := q.Consume(context.Background())
	if err != nil {
		t.Fatalf("consume: %v", err)
	}
	if len(got) != 1 || got[0].IngestID != "second" {
		t.Fatalf("requeued %+v; want exactly the unfinished tail (second)", got)
	}
}

func TestPersistLogLabelsTheRemainingOutcomes(t *testing.T) {
	t.Parallel()
	logs := &scriptedLogs{}

	t.Run("no log inserter configured is a drop", func(t *testing.T) {
		c := NewConsumer(nil, nil, nil, nil, nil)
		if got := c.persistLog(context.Background(), queue.Item{ProjectSlug: "p"}); got != outcomeDropped {
			t.Errorf("outcome = %q, want %q", got, outcomeDropped)
		}
	})
	t.Run("a body that is not base64 is a decode error", func(t *testing.T) {
		c := NewConsumer(nil, nil, logs, nil, nil)
		if got := c.persistLog(context.Background(), queue.Item{ProjectSlug: "p", BodyBase64: "!!not base64!!"}); got != outcomeDecodeError {
			t.Errorf("outcome = %q, want %q", got, outcomeDecodeError)
		}
	})
	t.Run("a body with no entries is empty", func(t *testing.T) {
		proc, _ := newProcessor(t)
		c := NewConsumer(nil, proc, logs, nil, nil)
		item := queue.Item{
			Kind: queue.KindLog, ProjectSlug: "outcomes", ContentType: "application/json",
			BodyBase64: base64.StdEncoding.EncodeToString([]byte("[]")),
		}
		if got := c.persistLog(context.Background(), item); got != outcomeEmpty {
			t.Errorf("outcome = %q, want %q", got, outcomeEmpty)
		}
		if logs.calls != 0 {
			t.Errorf("insert called %d times for an empty body", logs.calls)
		}
	})
}
