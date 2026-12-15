package tracing

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/logtest"
)

func attr(r slog.Record, key string) (slog.Value, bool) {
	var found slog.Value
	var ok bool
	r.Attrs(func(a slog.Attr) bool {
		if a.Key == key {
			found, ok = a.Value, true
			return false
		}
		return true
	})
	return found, ok
}

func TestExportErrorsLogOncePerMinuteWithTheCountHeldBack(t *testing.T) {
	logger, rec := logtest.New()
	prev := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(prev) })

	clock := time.Date(2026, 12, 15, 5, 0, 0, 0, time.UTC)
	h := newExportErrors()
	h.now = func() time.Time { return clock }

	h.Handle(nil)
	h.Handle(errors.New("traces export: context deadline exceeded"))
	h.Handle(errors.New("traces export: 503"))
	h.Handle(errors.New("traces export: 503"))
	if got := len(rec.Warnings()); got != 1 {
		t.Fatalf("warnings inside the first minute = %d, want 1", got)
	}
	if got := len(rec.Errors()); got != 0 {
		t.Fatalf("a lost span batch logged %d errors, want none", got)
	}

	clock = clock.Add(exportErrorEvery)
	h.Handle(errors.New("traces export: 503"))
	warnings := rec.Warnings()
	if len(warnings) != 2 {
		t.Fatalf("warnings after a minute = %d, want 2", len(warnings))
	}
	if held, ok := attr(warnings[1], "held_back"); !ok || held.Int64() != 2 {
		t.Errorf("held_back = %v (found %v), want 2", held, ok)
	}
}
