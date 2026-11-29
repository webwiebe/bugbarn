package queue

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestReserveHoldsTheEntryUntilAck(t *testing.T) {
	t.Parallel()
	q, _ := newTestQueue(t)
	ctx := context.Background()
	key := ProcessingKey(DefaultWriter)

	if err := q.Publish(ctx, []Item{{Kind: KindEvent, ProjectSlug: "svc", BodyBase64: "ZQ=="}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	d, err := q.Reserve(ctx, key)
	if err != nil || d == nil {
		t.Fatalf("Reserve: %v, %v", d, err)
	}
	if len(d.Items) != 1 || d.Items[0].BodyBase64 != "ZQ==" {
		t.Fatalf("Reserve items = %+v", d.Items)
	}
	if n, _ := q.Len(ctx); n != 0 {
		t.Fatalf("write queue len = %d, want 0", n)
	}
	if n, _ := q.ProcessingLen(ctx, key); n != 1 {
		t.Fatalf("processing len = %d before ack, want 1", n)
	}
	if err := q.Ack(ctx, d); err != nil {
		t.Fatalf("Ack: %v", err)
	}
	if n, _ := q.ProcessingLen(ctx, key); n != 0 {
		t.Fatalf("processing len = %d after ack, want 0", n)
	}
}

func TestReserveIdleReturnsNil(t *testing.T) {
	t.Parallel()
	q, _ := newTestQueue(t)
	// Blocks for brpopTimeout on an empty queue.
	d, err := q.Reserve(context.Background(), ProcessingKey(DefaultWriter))
	if err != nil || d != nil {
		t.Fatalf("idle Reserve = %v, %v; want nil, nil", d, err)
	}
}

// Entries left in the processing list go back to the consuming end of the
// write queue, oldest first, ahead of entries that were never taken.
func TestRecoverProcessingReplaysOldestFirst(t *testing.T) {
	t.Parallel()
	q, _ := newTestQueue(t)
	ctx := context.Background()
	key := ProcessingKey(DefaultWriter)

	for _, body := range []string{"a", "b", "c"} {
		if err := q.Publish(ctx, []Item{{Kind: KindEvent, BodyBase64: body}}); err != nil {
			t.Fatalf("Publish %s: %v", body, err)
		}
	}
	// A writer took a and b and acked neither; c was never taken.
	for range 2 {
		if d, err := q.Reserve(ctx, key); err != nil || d == nil {
			t.Fatalf("Reserve: %v, %v", d, err)
		}
	}

	moved, err := q.RecoverProcessing(ctx, key)
	if err != nil {
		t.Fatalf("RecoverProcessing: %v", err)
	}
	if moved != 2 {
		t.Fatalf("moved = %d, want 2", moved)
	}
	if n, _ := q.ProcessingLen(ctx, key); n != 0 {
		t.Fatalf("processing len = %d after replay, want 0", n)
	}
	for _, want := range []string{"a", "b", "c"} {
		d, err := q.Reserve(ctx, key)
		if err != nil || d == nil {
			t.Fatalf("Reserve: %v, %v", d, err)
		}
		if got := d.Items[0].BodyBase64; got != want {
			t.Fatalf("next entry = %q, want %q", got, want)
		}
		if err := q.Ack(ctx, d); err != nil {
			t.Fatalf("Ack: %v", err)
		}
	}
}

// An entry that does not decode is removed from the processing list, so a
// restart does not replay it forever.
func TestReserveDropsAnUndecodableEntry(t *testing.T) {
	t.Parallel()
	q, mr := newTestQueue(t)
	ctx := context.Background()
	key := ProcessingKey(DefaultWriter)

	if _, err := mr.Lpush(WriteQueueKey, "not json"); err != nil {
		t.Fatalf("lpush: %v", err)
	}
	if _, err := q.Reserve(ctx, key); err == nil {
		t.Fatal("Reserve of an undecodable entry returned no error")
	}
	if n, _ := q.ProcessingLen(ctx, key); n != 0 {
		t.Fatalf("processing len = %d, want 0", n)
	}
}

// An idle wait runs to brpopTimeout and would show as a 5 s root trace, so the
// span exists only once the read returned an entry. The wait goes on the span
// as an attribute. Not parallel: it swaps the global tracer provider.
func TestReserveSpansOnlyDeliveries(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	q, _ := newTestQueue(t)
	ctx := context.Background()
	key := ProcessingKey(DefaultWriter)

	if d, err := q.Reserve(ctx, key); err != nil || d != nil {
		t.Fatalf("idle Reserve = %v, %v; want nil, nil", d, err)
	}
	if n := len(spansNamed(exporter, "queue.Reserve")); n != 0 {
		t.Fatalf("idle Reserve exported %d spans; want 0", n)
	}

	if err := q.Publish(ctx, []Item{{Kind: KindEvent, BodyBase64: "a"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if d, err := q.Reserve(ctx, key); err != nil || d == nil {
		t.Fatalf("Reserve: %v, %v", d, err)
	}
	spans := spansNamed(exporter, "queue.Reserve")
	if len(spans) != 1 {
		t.Fatalf("queue.Reserve spans after a delivery = %d; want 1", len(spans))
	}
	var items, waited bool
	for _, a := range spans[0].Attributes {
		switch a.Key {
		case "queue.item_count":
			items = a.Value.AsInt64() == 1
		case "queue.wait_ms":
			waited = true
		}
	}
	if !items || !waited {
		t.Fatalf("attributes = %v; want queue.item_count=1 and queue.wait_ms", spans[0].Attributes)
	}
}

func TestConsumeSpansOnlyDeliveries(t *testing.T) {
	exporter := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(exporter))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() { otel.SetTracerProvider(prev) })

	q, _ := newTestQueue(t)
	ctx := context.Background()

	if items, err := q.Consume(ctx); err != nil || items != nil {
		t.Fatalf("idle Consume = %v, %v; want nil, nil", items, err)
	}
	if n := len(spansNamed(exporter, "queue.Consume")); n != 0 {
		t.Fatalf("idle Consume exported %d spans; want 0", n)
	}
	if err := q.Publish(ctx, []Item{{Kind: KindEvent, BodyBase64: "a"}}); err != nil {
		t.Fatalf("Publish: %v", err)
	}
	if items, err := q.Consume(ctx); err != nil || len(items) != 1 {
		t.Fatalf("Consume = %v, %v", items, err)
	}
	if n := len(spansNamed(exporter, "queue.Consume")); n != 1 {
		t.Fatalf("queue.Consume spans after a delivery = %d; want 1", n)
	}
}

func spansNamed(e *tracetest.InMemoryExporter, name string) tracetest.SpanStubs {
	var out tracetest.SpanStubs
	for _, s := range e.GetSpans() {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}
