package storage

import (
	"context"
	"testing"
	"time"
)

func TestSchedulerMarkSurvivesAReopen(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + "/bugbarn.db"
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	settings := s.Domains().Settings

	if at, err := settings.SchedulerMark(ctx, "weekly_digest"); err != nil || !at.IsZero() {
		t.Fatalf("unset mark = %v, %v; want the zero time", at, err)
	}
	first := time.Date(2026, 12, 13, 8, 24, 0, 0, time.UTC)
	if err := settings.SetSchedulerMark(ctx, "weekly_digest", first); err != nil {
		t.Fatal(err)
	}
	later := first.Add(7 * 24 * time.Hour)
	if err := settings.SetSchedulerMark(ctx, "weekly_digest", later); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	got, err := reopened.Domains().Settings.SchedulerMark(ctx, "weekly_digest")
	if err != nil || !got.Equal(later) {
		t.Fatalf("mark after reopen = %v, %v; want %v", got, err, later)
	}
	if other, _ := reopened.Domains().Settings.SchedulerMark(ctx, "other"); !other.IsZero() {
		t.Errorf("another schedule's mark = %v, want zero", other)
	}
}
