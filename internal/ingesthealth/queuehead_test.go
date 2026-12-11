package ingesthealth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

var quietStart = time.Date(2026, 12, 11, 7, 33, 0, 0, time.UTC)

// headSample is what one sample finds on the queue.
type headSample struct {
	id     string
	waited time.Duration
	err    error
}

// runHeadSamples samples once a minute against an instance whose last error
// event is 90 minutes old and whose queue holds one entry, and returns the
// snapshot after each sample.
func runHeadSamples(t *testing.T, samples []headSample) ([]Snapshot, *fakeNotifier, *bytes.Buffer) {
	t.Helper()
	cur := quietStart
	var at headSample
	var logs bytes.Buffer
	notifier := &fakeNotifier{name: "fake"}
	m := New(Config{StaleAfter: 30 * time.Minute, Environment: "production"}, Deps{
		LastEventAt: func(context.Context) (time.Time, error) { return quietStart.Add(-90 * time.Minute), nil },
		QueueDepth:  func(context.Context) (int64, error) { return 1, nil },
		QueueHead: func(context.Context) (QueueHead, error) {
			return QueueHead{ID: at.id, ReceivedAt: cur.Add(-at.waited)}, at.err
		},
	}, slog.New(slog.NewJSONHandler(&logs, nil)))
	m.now = func() time.Time { return cur }
	m.AddNotifier(notifier)

	var out []Snapshot
	for i, s := range samples {
		at = s
		cur = quietStart.Add(time.Duration(i) * time.Minute)
		m.sample(context.Background())
		out = append(out, m.Snapshot())
	}
	return out, notifier, &logs
}

// TestQuietInstanceWithADifferentBatchAtEachSampleStaysHealthy reproduces
// bugbarn#301: no error event for 90 minutes, and each sample finds another log
// or metrics batch on its way through the queue.
func TestQuietInstanceWithADifferentBatchAtEachSampleStaysHealthy(t *testing.T) {
	snaps, notifier, logs := runHeadSamples(t, []headSample{
		{id: "a", waited: time.Second},
		{id: "b", waited: time.Second},
		{id: "c", waited: 2 * time.Second},
		{id: "d", waited: time.Second},
		{id: "e", waited: time.Second},
	})
	for i, s := range snaps {
		if !s.Healthy || s.UnhealthySamples != 0 {
			t.Fatalf("sample %d: the consumer took the previous entry, want healthy: %+v", i, s)
		}
	}
	if notifier.count() != 0 {
		t.Fatalf("expected no alert, got %d", notifier.count())
	}
	if strings.Contains(logs.String(), `"level":"ERROR"`) {
		t.Fatalf("expected no ERROR log, got:\n%s", logs.String())
	}
}

// TestUndrainedQueueAlerts: the same entry stays the oldest. The first sample
// has nothing to compare with, the next three confirm the stall.
func TestUndrainedQueueAlerts(t *testing.T) {
	snaps, notifier, logs := runHeadSamples(t, []headSample{
		{id: "a", waited: time.Second},
		{id: "a", waited: time.Minute},
		{id: "a", waited: 2 * time.Minute},
		{id: "a", waited: 3 * time.Minute},
	})
	for i, s := range snaps[:3] {
		if !s.Healthy {
			t.Fatalf("sample %d: must not flip before confirmation: %+v", i, s)
		}
	}
	last := snaps[3]
	if last.Healthy || !last.QueueHeadUnchanged || last.UnhealthySamples != 3 {
		t.Fatalf("expected a confirmed stall on the fourth sample: %+v", last)
	}
	if notifier.count() != 1 {
		t.Fatalf("expected one alert, got %d", notifier.count())
	}
	if !strings.Contains(logs.String(), `"queue_head_unchanged":true`) {
		t.Fatalf("expected the alert log to say the queue head did not move:\n%s", logs.String())
	}
}

// TestQueueThatMovesButFallsBehindAlerts: entries are taken, but the oldest one
// has waited longer than the stale threshold and still no event is stored.
func TestQueueThatMovesButFallsBehindAlerts(t *testing.T) {
	snaps, notifier, _ := runHeadSamples(t, []headSample{
		{id: "a", waited: 45 * time.Minute},
		{id: "b", waited: 45 * time.Minute},
		{id: "c", waited: 45 * time.Minute},
	})
	if last := snaps[2]; last.Healthy || last.QueueHeadUnchanged {
		t.Fatalf("expected an alert for a backlog older than the threshold: %+v", last)
	}
	if notifier.count() != 1 {
		t.Fatalf("expected one alert, got %d", notifier.count())
	}
}

// TestConsumerProgressResetsTheStreak: one taken entry ends the suspicion.
func TestConsumerProgressResetsTheStreak(t *testing.T) {
	snaps, notifier, _ := runHeadSamples(t, []headSample{
		{id: "a"}, {id: "a"}, {id: "a"}, {id: "b"}, {id: "b"}, {id: "b"},
	})
	for i, s := range snaps {
		if !s.Healthy {
			t.Fatalf("sample %d: no three unhealthy samples in a row: %+v", i, s)
		}
	}
	if snaps[3].UnhealthySamples != 0 || notifier.count() != 0 {
		t.Fatalf("progress must reset the streak: %+v", snaps[3])
	}
}

// TestUnreadableQueueHeadCountsOnDepth keeps the older protection: when the
// oldest entry cannot be read, a non-empty queue behind a stale event alerts.
func TestUnreadableQueueHeadCountsOnDepth(t *testing.T) {
	broken := headSample{err: errors.New("lindex failed")}
	snaps, notifier, _ := runHeadSamples(t, []headSample{broken, broken, broken})
	if last := snaps[2]; last.Healthy || last.QueueHeadKnown {
		t.Fatalf("expected a stall judged on depth alone: %+v", last)
	}
	if notifier.count() != 1 {
		t.Fatalf("expected one alert, got %d", notifier.count())
	}
}

// TestQueueDrainedBetweenTheTwoReadsIsHealthy: the depth said one, the head
// read found nothing, so the consumer took it in between.
func TestQueueDrainedBetweenTheTwoReadsIsHealthy(t *testing.T) {
	snaps, _, _ := runHeadSamples(t, []headSample{{}, {}, {}, {}})
	for i, s := range snaps {
		if !s.Healthy || s.QueueHeadUnchanged {
			t.Fatalf("sample %d: an empty head is not a stuck entry: %+v", i, s)
		}
	}
}
