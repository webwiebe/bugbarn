package mailbudget

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// noon is a Saturday in Amsterdam winter time (UTC+1).
var noon = time.Date(2026, 12, 5, 11, 0, 0, 0, time.UTC)

func testStore(t *testing.T) Store {
	t.Helper()
	store, err := storage.Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store.Domains().Settings
}

func testBudget(store Store, opts Options, at *time.Time) *Budget {
	b := New(store, opts, slog.New(slog.NewTextHandler(io.Discard, nil)))
	b.now = func() time.Time { return *at }
	return b
}

func ok(context.Context) error { return nil }

// sendMany tries n mails on path and returns how many went out.
func sendMany(t *testing.T, b *Budget, path domain.MailPath, n int) int {
	t.Helper()
	sent := 0
	for range n {
		err := b.Send(context.Background(), domain.MailRecord{Path: path, Title: "x"}, ok)
		switch {
		case err == nil:
			sent++
		case !errors.Is(err, ErrOverBudget):
			t.Fatal(err)
		}
	}
	return sent
}

func TestAtMostTheLimitADayWithASlotKeptForIngestHealth(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{}, &at)

	if got := sendMany(t, b, domain.MailAdminIssue, 20); got != 9 {
		t.Fatalf("ordinary mails = %d, want 9", got)
	}
	if got := sendMany(t, b, domain.MailIngestHealth, 3); got != 1 {
		t.Fatalf("ingest-health mails = %d, want 1", got)
	}
}

func TestTheWeeklyDigestKeepsASlotOnItsDay(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{Limit: 5, WeeklyDigest: true, WeeklyDay: time.Saturday}, &at)

	if got := sendMany(t, b, domain.MailRule, 10); got != 3 {
		t.Fatalf("ordinary mails = %d, want 3", got)
	}
	if got := sendMany(t, b, domain.MailWeeklyDigest, 1); got != 1 {
		t.Fatalf("weekly digest = %d, want 1", got)
	}
}

func TestTheCountSurvivesARestartAndEndsAtAmsterdamMidnight(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	at := noon
	sendMany(t, testBudget(store, Options{}, &at), domain.MailRule, 9)

	restarted := testBudget(store, Options{}, &at)
	if got := sendMany(t, restarted, domain.MailRule, 1); got != 0 {
		t.Fatal("a restart must not reset the day's count")
	}
	at = time.Date(2026, 12, 5, 22, 59, 0, 0, time.UTC) // 23:59 in Amsterdam
	if got := sendMany(t, restarted, domain.MailRule, 1); got != 0 {
		t.Fatal("still the same Amsterdam day")
	}
	at = time.Date(2026, 12, 5, 23, 1, 0, 0, time.UTC) // 00:01 in Amsterdam
	if got := sendMany(t, restarted, domain.MailRule, 1); got != 1 {
		t.Fatal("a new Amsterdam day must start a new count")
	}
}

func TestAFailedSendUsesNoSlot(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{Limit: 2}, &at)
	boom := errors.New("smtp down")

	err := b.Send(context.Background(), domain.MailRecord{Path: domain.MailRule}, func(context.Context) error { return boom })
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if got := sendMany(t, b, domain.MailRule, 3); got != 1 {
		t.Fatalf("ordinary mails = %d, want 1", got)
	}
}

type brokenStore struct{ Store }

func (brokenStore) RecordMail(context.Context, domain.MailRecord) error { return errors.New("locked") }

func (brokenStore) PruneMailLog(context.Context, time.Time) error { return errors.New("locked") }

func (brokenStore) SentIssueMailSince(context.Context, time.Time) (map[domain.ProjectMail]int, error) {
	return nil, errors.New("locked")
}

func (brokenStore) SentMailSince(context.Context, time.Time) (map[domain.MailPath]int, error) {
	return nil, errors.New("locked")
}

func TestAnUnreadableStoreStillCapsInMemory(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(brokenStore{}, Options{}, &at)
	if got := sendMany(t, b, domain.MailRule, 20); got != 9 {
		t.Fatalf("ordinary mails = %d, want 9", got)
	}
}

func TestOldRecordsArePrunedOncePerDay(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	store := testStore(t)
	old := noon.Add(-keepRecords - 24*time.Hour)
	if err := store.RecordMail(ctx, domain.MailRecord{At: old, Path: domain.MailRule, Outcome: domain.MailSent}); err != nil {
		t.Fatal(err)
	}
	at := noon
	sendMany(t, testBudget(store, Options{}, &at), domain.MailRule, 1)
	sent, err := store.SentMailSince(ctx, old.Add(-time.Hour))
	if err != nil || sent[domain.MailRule] != 1 {
		t.Fatalf("sent = %v, err = %v; the old record should be gone", sent, err)
	}
}
