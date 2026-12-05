package mailbudget

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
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

func TestAtMostTheLimitADayWithSlotsKeptForSummaryAndIngestHealth(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{}, &at)

	if got := sendMany(t, b, domain.MailAdminIssue, 20); got != 8 {
		t.Fatalf("ordinary mails = %d, want 8", got)
	}
	if got := sendMany(t, b, domain.MailIngestHealth, 3); got != 1 {
		t.Fatalf("ingest-health mails = %d, want 1", got)
	}
	if got := sendMany(t, b, domain.MailDailySummary, 3); got != 1 {
		t.Fatalf("summary mails = %d, want 1", got)
	}
}

func TestTheWeeklyDigestKeepsASlotOnItsDay(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{Limit: 5, WeeklyDigest: true, WeeklyDay: time.Saturday}, &at)

	if got := sendMany(t, b, domain.MailRule, 10); got != 2 {
		t.Fatalf("ordinary mails = %d, want 2", got)
	}
	if got := sendMany(t, b, domain.MailWeeklyDigest, 1); got != 1 {
		t.Fatalf("weekly digest = %d, want 1", got)
	}
}

func TestTheCountSurvivesARestartAndEndsAtAmsterdamMidnight(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	at := noon
	sendMany(t, testBudget(store, Options{}, &at), domain.MailRule, 8)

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
	b := testBudget(testStore(t), Options{Limit: 3}, &at)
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

func (brokenStore) SentMailSince(context.Context, time.Time) (map[domain.MailPath]int, error) {
	return nil, errors.New("locked")
}

func TestAnUnreadableStoreStillCapsInMemory(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(brokenStore{}, Options{}, &at)
	if got := sendMany(t, b, domain.MailRule, 20); got != 8 {
		t.Fatalf("ordinary mails = %d, want 8", got)
	}
	var calls int
	at = time.Date(2026, 12, 6, 7, 5, 0, 0, time.UTC)
	b.summarize(context.Background(), "", func(context.Context, string, string, string) error { calls++; return nil })
	if calls != 0 {
		t.Fatal("no summary while today's count is unknown")
	}
}

func TestSummaryListsWhatWasHeldBackOnceInItsHour(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	at := noon
	b := testBudget(testStore(t), Options{Limit: 3}, &at)

	var subjects, plains, bodies []string
	var fail error
	send := func(_ context.Context, subject, plain, body string) error {
		if fail != nil {
			return fail
		}
		subjects, plains, bodies = append(subjects, subject), append(plains, plain), append(bodies, body)
		return nil
	}

	eight := time.Date(2026, 12, 6, 7, 5, 0, 0, time.UTC) // 08:05 in Amsterdam
	at = eight
	b.summarize(ctx, "production", send)
	if len(subjects) != 0 {
		t.Fatal("nothing held back, so no mail")
	}

	at = noon
	sendMany(t, b, domain.MailRule, 2)
	b.Queue(ctx, domain.MailRecord{Path: domain.MailAdminIssue, Project: "a", Severity: "warning", Title: "<slow>", URL: "http://x/1"})
	b.Queue(ctx, domain.MailRecord{Path: domain.MailSilence, Project: "b", Severity: "info", Title: "quiet"})
	b.summarize(ctx, "production", send)
	if len(subjects) != 0 {
		t.Fatal("summary sent outside its hour")
	}

	at = eight
	fail = errors.New("smtp down")
	b.summarize(ctx, "production", send)
	fail = nil
	b.summarize(ctx, "production", send)
	b.summarize(ctx, "production", send)
	if len(subjects) != 1 {
		t.Fatalf("summaries = %v", subjects)
	}
	if subjects[0] != "BugBarn [production] daily summary: 3 items" {
		t.Errorf("subject = %q", subjects[0])
	}
	for _, want := range []string{"Over the daily mail budget (1)", "get no mail of their own (1)", "Quiet projects (info) (1)", "<slow>", "http://x/1"} {
		if !strings.Contains(plains[0], want) {
			t.Errorf("plain text lacks %q:\n%s", want, plains[0])
		}
	}
	if !strings.Contains(bodies[0], "&lt;slow&gt;") {
		t.Error("titles must be escaped in HTML")
	}
}

func TestSummaryNamesWhatItDoesNotList(t *testing.T) {
	t.Parallel()
	b := New(nil, Options{}, slog.Default())
	subject, plain, body := b.render("", []domain.MailRecord{{Outcome: domain.MailFolded, Title: "x", At: noon}}, 3)
	if subject != "BugBarn daily summary: 3 items" || !strings.Contains(plain, "and 2 more") || !strings.Contains(body, "and 2 more") {
		t.Fatalf("%q\n%s\n%s", subject, plain, body)
	}
}

func TestStartSummaryStopsWithItsContext(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{}, &at)
	ctx, cancel := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	b.StartSummary(ctx, &wg, "", func(context.Context, string, string, string) error { return nil })
	cancel()
	wg.Wait()
}
