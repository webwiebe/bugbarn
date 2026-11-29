package storage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/event"
)

func persistSevere(t *testing.T, store *Store, ctx context.Context, msg, severity string) domain.Issue {
	t.Helper()
	at := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	pe := processedEventFrom(event.Event{
		ObservedAt: at,
		ReceivedAt: at.Add(time.Second),
		Severity:   severity,
		Message:    msg,
		Exception:  event.Exception{Type: "LeanError", Message: msg},
	})
	issue, _, _, _, err := store.PersistProcessedEvent(ctx, pe)
	if err != nil {
		t.Fatalf("persist %q: %v", msg, err)
	}
	return issue
}

// The lean list leaves out the wide columns and still shows the severity, from
// the stored column and, for a row the backfill has not reached, from the event.
func TestLeanIssueListKeepsSeverityWithoutTheEvent(t *testing.T) {
	t.Parallel()

	store, err := open(filepath.Join(t.TempDir(), "bugbarn.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	persistSevere(t, store, ctx, "stored severity", "ERROR")
	old := persistSevere(t, store, ctx, "legacy severity", "WARN")
	// A row from before migration 00029 has no severity yet.
	if _, err := store.db.ExecContext(ctx, `UPDATE issues SET severity = NULL WHERE title = ?`, old.Title); err != nil {
		t.Fatal(err)
	}

	full, err := store.ListIssuesFiltered(ctx, domain.IssueFilter{})
	if err != nil {
		t.Fatal(err)
	}
	lean, err := store.ListIssuesFiltered(ctx, domain.IssueFilter{Lean: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(lean) != 2 || len(full) != 2 {
		t.Fatalf("lean=%d full=%d issues, want 2 each", len(lean), len(full))
	}
	for i := range lean {
		if lean[i].RepresentativeEvent.Severity != full[i].RepresentativeEvent.Severity {
			t.Errorf("%s: lean severity %q, full %q", lean[i].Title, lean[i].RepresentativeEvent.Severity, full[i].RepresentativeEvent.Severity)
		}
		if lean[i].RepresentativeEvent.Message != "" || lean[i].FingerprintMaterial != "" || len(lean[i].FingerprintExplanation) != 0 {
			t.Errorf("%s: lean row still carries wide fields: %+v", lean[i].Title, lean[i])
		}
		if lean[i].Title != full[i].Title || lean[i].EventCount != full[i].EventCount {
			t.Errorf("lean row differs in a shown field: %+v vs %+v", lean[i], full[i])
		}
	}
}

func TestSeverityBackfillFillsOnlyUnvisitedRows(t *testing.T) {
	t.Parallel()

	store, err := open(filepath.Join(t.TempDir(), "bugbarn.db"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := context.Background()

	persistSevere(t, store, ctx, "has severity", "ERROR")
	persistSevere(t, store, ctx, "no severity", "")
	persistSevere(t, store, ctx, "legacy", "WARN")
	if _, err := store.db.ExecContext(ctx, `UPDATE issues SET severity = NULL`); err != nil {
		t.Fatal(err)
	}
	if err := store.backfillIssueSeverity(ctx); err != nil {
		t.Fatal(err)
	}
	rows, err := store.db.QueryContext(ctx, `SELECT title, severity FROM issues`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]string{}
	for rows.Next() {
		var title string
		var sev *string
		if err := rows.Scan(&title, &sev); err != nil {
			t.Fatal(err)
		}
		if sev == nil {
			t.Fatalf("%s still NULL after the backfill", title)
		}
		got[title] = *sev
	}
	if got["LeanError: has severity"] != "ERROR" || got["LeanError: legacy"] != "WARN" || got["LeanError: no severity"] != "" {
		t.Fatalf("backfilled severities = %v", got)
	}
}
