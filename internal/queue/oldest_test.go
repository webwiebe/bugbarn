package queue

import (
	"testing"
	"time"
)

func TestOldestNamesTheNextEntryWithoutTakingIt(t *testing.T) {
	t.Parallel()
	q, _ := newTestQueue(t)
	ctx := opCtx(t)

	if id, received, err := q.Oldest(ctx); err != nil || id != "" || !received.IsZero() {
		t.Fatalf("Oldest on an empty queue = %q, %v, %v", id, received, err)
	}

	first := time.Date(2026, 12, 11, 7, 33, 0, 0, time.UTC)
	for _, at := range []time.Time{first, first.Add(time.Minute)} {
		if err := q.Publish(ctx, []Item{{Kind: KindLog, ReceivedAt: at}}); err != nil {
			t.Fatal(err)
		}
	}
	id, received, err := q.Oldest(ctx)
	if err != nil || id == "" || !received.Equal(first) {
		t.Fatalf("Oldest = %q, %v, %v; want the first entry", id, received, err)
	}
	if again, _, _ := q.Oldest(ctx); again != id {
		t.Fatalf("the id of a waiting entry changed: %q then %q", id, again)
	}
	if n, _ := q.Len(ctx); n != 2 {
		t.Fatalf("Oldest must not take the entry, depth = %d", n)
	}

	if _, err := q.Reserve(ctx, ProcessingKey(DefaultWriter)); err != nil {
		t.Fatal(err)
	}
	next, received, err := q.Oldest(ctx)
	if err != nil || next == id || !received.Equal(first.Add(time.Minute)) {
		t.Fatalf("Oldest after Reserve = %q, %v, %v; want the second entry", next, received, err)
	}
}

func TestOldestOfAnUndecodableEntryHasNoTime(t *testing.T) {
	t.Parallel()
	q, mr := newTestQueue(t)
	if _, err := mr.Lpush(WriteQueueKey, "not json"); err != nil {
		t.Fatal(err)
	}
	id, received, err := q.Oldest(opCtx(t))
	if err != nil || id == "" || !received.IsZero() {
		t.Fatalf("Oldest = %q, %v, %v; want an id and no time", id, received, err)
	}
}

func TestOldestReportsAQueueKeyOfTheWrongType(t *testing.T) {
	t.Parallel()
	q, mr := newTestQueue(t)
	if err := mr.Set(WriteQueueKey, "a string, not a list"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := q.Oldest(opCtx(t)); err == nil {
		t.Fatal("want a wrong-type error")
	}
}
