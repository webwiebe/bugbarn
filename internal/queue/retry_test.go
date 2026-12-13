package queue

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"strings"
	"testing"
	"time"
)

// failFast makes q report a stopped Redis at once: no waiting between this
// package's attempts and none inside the Redis client.
func failFast(q *RedisQueue) {
	q.retry = instantRetry()
	q.client.Options().MaxRetries = 0
}

// instantRetry keeps the production attempt count and skips the waiting, so a
// test that fails every attempt does not sleep through the backoff.
func instantRetry() retryPolicy {
	p := defaultRetryPolicy()
	p.sleep = func(context.Context, time.Duration) error { return nil }
	return p
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

var _ net.Error = timeoutErr{}

func TestPublishSurvivesARedisThatComesBackWithinTheBackoff(t *testing.T) {
	q, mr := newTestQueue(t)
	q.client.Options().MaxRetries = 0
	var waits []time.Duration
	q.retry.sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(waits) == 2 {
			if err := mr.Restart(); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	}
	mr.Close()

	if err := q.Publish(opCtx(t), []Item{{Kind: KindEvent, BodyBase64: "YQ=="}}); err != nil {
		t.Fatalf("Publish after a stall: %v", err)
	}
	if want := []time.Duration{2 * time.Second, 4 * time.Second}; len(waits) != 2 || waits[0] != want[0] || waits[1] != want[1] {
		t.Fatalf("backoff = %v, want %v", waits, want)
	}
	if n, _ := q.Len(opCtx(t)); n != 1 {
		t.Fatalf("queue depth = %d, want the one published entry", n)
	}
}

func TestRetryGivesUpAfterFourAttemptsOverAtLeastTenSeconds(t *testing.T) {
	t.Parallel()
	q, _ := newTestQueue(t)
	var waited time.Duration
	q.retry.sleep = func(_ context.Context, d time.Duration) error { waited += d; return nil }
	calls := 0
	err := q.do(context.Background(), "test", func(context.Context) error {
		calls++
		return timeoutErr{}
	})
	if !errors.Is(err, timeoutErr{}) {
		t.Fatalf("err = %v, want the last timeout", err)
	}
	if calls != 4 {
		t.Fatalf("attempts = %d, want 4", calls)
	}
	if waited < 10*time.Second {
		t.Fatalf("waited %v between attempts, want at least 10s", waited)
	}
}

func TestRetrySkipsErrorsThatRepeat(t *testing.T) {
	t.Parallel()
	q, _ := newTestQueue(t)
	q.retry = instantRetry()
	calls := 0
	_ = q.do(context.Background(), "test", func(context.Context) error {
		calls++
		return errors.New("WRONGTYPE Operation against a key holding the wrong kind of value")
	})
	if calls != 1 {
		t.Fatalf("a plain error ran %d attempts, want 1", calls)
	}
}

func TestRetryStopsWhenTheContextEnds(t *testing.T) {
	t.Parallel()
	q, _ := newTestQueue(t)
	ctx, cancel := context.WithCancel(context.Background())
	q.retry.sleep = func(ctx context.Context, _ time.Duration) error { cancel(); return ctx.Err() }
	calls := 0
	err := q.do(ctx, "test", func(context.Context) error { calls++; return timeoutErr{} })
	if err == nil || calls != 1 {
		t.Fatalf("err = %v after %d attempts, want the first error and one attempt", err, calls)
	}
}

func TestReserveFailureIsNotRetriedInsideTheQueue(t *testing.T) {
	t.Parallel()
	q := downQueue(t)
	q.retry.sleep = func(context.Context, time.Duration) error {
		t.Error("Reserve must report its error at once: the consumer replays the processing list before it reserves again")
		return nil
	}
	if _, err := q.Reserve(opCtx(t), ProcessingKey(DefaultWriter)); err == nil {
		t.Fatal("Reserve must fail")
	}
}

// fakeClock returns a tracker whose clock the test moves.
func fakeClock(s *stallTracker) *time.Time {
	now := time.Date(2026, 12, 12, 3, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return now }
	return &now
}

func captureErrors(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestStallBelowTheLimitOnlyCounts(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	fakeClock(s)
	s.observe(context.Background(), "lpush", 4900*time.Millisecond, nil, false)
	for i := 0; i < timeoutLimit; i++ {
		s.observe(context.Background(), "lpush", time.Second, timeoutErr{}, false)
	}
	if buf.Len() != 0 {
		t.Fatalf("below the thresholds nothing is logged, got:\n%s", buf)
	}
}

func TestASlowCommandThatSucceededOnlyCounts(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	fakeClock(s)
	s.observe(context.Background(), "lpush", 5100*time.Millisecond, nil, false)
	s.observe(context.Background(), "lpush", 9*time.Second, nil, false)
	if buf.Len() != 0 {
		t.Fatalf("a slow command that succeeded is no alert:\n%s", buf)
	}
}

func TestAStallTheRetryAbsorbedFilesNoIssue(t *testing.T) {
	buf := captureErrors(t)
	q, _ := newTestQueue(t)
	q.retry = instantRetry()
	calls := 0
	err := q.do(context.Background(), "llen", func(context.Context) error {
		calls++
		if calls == 1 {
			return timeoutErr{}
		}
		return nil
	})
	if err != nil || calls != 2 {
		t.Fatalf("err = %v after %d attempts, want success on the second", err, calls)
	}
	if buf.Len() != 0 {
		t.Fatalf("one timeout that the retry absorbed must stay a counter:\n%s", buf)
	}
}

func TestACommandThatFailsAfterAllRetriesReportsOncePerHour(t *testing.T) {
	buf := captureErrors(t)
	q, _ := newTestQueue(t)
	q.retry = instantRetry()
	now := fakeClock(q.stalls)
	fail := func(context.Context) error { return timeoutErr{} }
	_ = q.do(context.Background(), "lpush", fail)
	_ = q.do(context.Background(), "lpush", fail)
	if got := strings.Count(buf.String(), "level=ERROR"); got != 1 {
		t.Fatalf("%d ERROR records for two failed commands in the same hour, want 1:\n%s", got, buf)
	}
	if !strings.Contains(buf.String(), "failed after all its retries") || !strings.Contains(buf.String(), "error=") {
		t.Fatalf("the report names the reason and the error:\n%s", buf)
	}
	*now = now.Add(61 * time.Minute)
	_ = q.do(context.Background(), "lpush", fail)
	if got := strings.Count(buf.String(), "level=ERROR"); got != 2 {
		t.Fatalf("%d ERROR records an hour later, want 2", got)
	}
}

func TestAFailureWithRetriesOffReportsNothing(t *testing.T) {
	buf := captureErrors(t)
	q, _ := newTestQueue(t)
	q.SetRetry(1)
	_ = q.do(context.Background(), "lpush", func(context.Context) error { return timeoutErr{} })
	if buf.Len() != 0 {
		t.Fatalf("a caller that retries by itself owns the report:\n%s", buf)
	}
}

func TestMoreThanTenTimeoutsInAnHourReport(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	now := fakeClock(s)
	for i := 0; i < timeoutLimit; i++ {
		*now = now.Add(time.Minute)
		s.observe(context.Background(), "lpush", time.Second, timeoutErr{}, false)
	}
	if strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("10 timeouts must not report:\n%s", buf)
	}
	s.observe(context.Background(), "lpush", time.Second, timeoutErr{}, false)
	if !strings.Contains(buf.String(), "more than 10 command timeouts") {
		t.Fatalf("the 11th timeout must report:\n%s", buf)
	}
}

func TestTimeoutsOlderThanAnHourDoNotCount(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	now := fakeClock(s)
	for i := 0; i < 2*timeoutLimit; i++ {
		*now = now.Add(7 * time.Minute) // never more than 9 inside one hour
		s.observe(context.Background(), "lpush", time.Second, timeoutErr{}, false)
	}
	if strings.Contains(buf.String(), "level=ERROR") {
		t.Fatalf("spread-out timeouts must not report:\n%s", buf)
	}
}

func TestABlockingWaitIsNoStall(t *testing.T) {
	buf := captureErrors(t)
	s := newStallTracker()
	fakeClock(s)
	s.observe(context.Background(), "blmove", 5*time.Second+time.Millisecond, nil, true)
	s.observe(context.Background(), "blmove", 30*time.Second, nil, true)
	if buf.Len() != 0 {
		t.Fatalf("a blocking command that waits is no stall:\n%s", buf)
	}
}

func TestACanceledContextIsNoTimeout(t *testing.T) {
	t.Parallel()
	if isTimeout(context.Canceled) || isTimeout(nil) {
		t.Fatal("cancellation is a shutdown")
	}
	if !isTimeout(context.DeadlineExceeded) || !isTimeout(timeoutErr{}) {
		t.Fatal("deadline and network timeouts are timeouts")
	}
}
