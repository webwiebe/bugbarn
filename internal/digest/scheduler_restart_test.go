package digest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// memoryMarks stands in for the database: it outlives one runTicks loop, the
// way the stored marker outlives a writer process.
type memoryMarks struct {
	mu       sync.Mutex
	at       time.Time
	readErr  error
	writeErr error
}

func (m *memoryMarks) LastRun(context.Context) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.at, m.readErr
}

func (m *memoryMarks) RecordRun(_ context.Context, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.writeErr != nil {
		return m.writeErr
	}
	m.at = at
	return nil
}

// A writer restarted inside the digest hour used to start with no memory of the
// run it had just made and sent the digest a second time (#307).
func TestRestartInsideTheDigestHourDoesNotSendAgain(t *testing.T) {
	marks := &memoryMarks{}
	cfg := baseConfig()
	cfg.Marks = marks
	store := &fakeStore{projects: makeProjects(1)}
	notifier := &fakeNotifier{}

	driveTicks(t, cfg, store, []Notifier{notifier}, base)                     // first writer fires
	driveTicks(t, cfg, store, []Notifier{notifier}, base.Add(24*time.Minute)) // restarted writer, same hour

	if got := len(notifier.delivered()); got != 1 {
		t.Fatalf("delivered %d digests across the restart, want 1", got)
	}

	driveTicks(t, cfg, store, []Notifier{notifier}, base.AddDate(0, 0, 7)) // next week still fires
	if got := len(notifier.delivered()); got != 2 {
		t.Fatalf("delivered %d digests after the next weekly slot, want 2", got)
	}
}

// A marker that cannot be read or written costs at most a repeated digest, so
// the schedule keeps running without it.
func TestUnreadableMarkerDoesNotStopTheDigest(t *testing.T) {
	marks := &memoryMarks{readErr: errors.New("db busy"), writeErr: errors.New("db busy")}
	cfg := baseConfig()
	cfg.Marks = marks
	notifier := &fakeNotifier{}
	driveTicks(t, cfg, &fakeStore{projects: makeProjects(1)}, []Notifier{notifier}, base)
	if got := len(notifier.delivered()); got != 1 {
		t.Fatalf("delivered %d digests with a broken marker, want 1", got)
	}
}
