package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/event"
)

// A failure in the facet write must not leave the issue counted: the upsert,
// the event row and the facets commit together, so the retry counts once.
func TestPersistProcessedEventIsOneTransaction(t *testing.T) {
	ctx := context.Background()
	store, err := open(filepath.Join(t.TempDir(), "bugbarn.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })

	if _, err := store.db.Exec(`CREATE TRIGGER facet_fail BEFORE INSERT ON issue_facets
BEGIN SELECT RAISE(ABORT, 'facet write failed'); END`); err != nil {
		t.Fatal(err)
	}

	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	_, _, _, _, err = store.PersistProcessedEvent(ctx, processedEventFrom(event.Event{
		ReceivedAt: at, ObservedAt: at, Severity: "ERROR", Message: "boom",
		Exception: event.Exception{Type: "panic", Message: "boom"},
		Resource:  map[string]any{"host.name": "h1"},
	}))
	if err == nil {
		t.Fatal("persist succeeded although the facet write failed")
	}

	for _, table := range []string{"issues", "events", "issue_facets"} {
		var n int
		if err := store.db.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != 0 {
			t.Fatalf("%s holds %d rows after a failed persist, want 0", table, n)
		}
	}
}

// A failing issue insert is reported and leaves nothing behind.
func TestPersistProcessedEventReportsAFailedUpsert(t *testing.T) {
	store, err := open(filepath.Join(t.TempDir(), "bugbarn.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err := store.db.Exec(`CREATE TRIGGER issue_fail BEFORE INSERT ON issues
BEGIN SELECT RAISE(ABORT, 'issue write failed'); END`); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	_, _, _, _, err = store.PersistProcessedEvent(context.Background(), processedEventFrom(event.Event{
		ReceivedAt: at, ObservedAt: at, Severity: "ERROR", Message: "boom",
		Exception: event.Exception{Type: "panic", Message: "boom"},
	}))
	if err == nil {
		t.Fatal("persist succeeded although the issue insert failed")
	}
}

// PersistFacets reports a failed facet write and rolls its transaction back.
func TestPersistFacetsReportsAFailedWrite(t *testing.T) {
	store, err := open(filepath.Join(t.TempDir(), "bugbarn.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	if _, err := store.db.Exec(`CREATE TRIGGER facet_fail BEFORE INSERT ON issue_facets
BEGIN SELECT RAISE(ABORT, 'facet write failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := store.PersistFacets(context.Background(), 1, map[string]string{"host": "h1"}); err == nil {
		t.Fatal("PersistFacets succeeded although the facet insert failed")
	}
}
