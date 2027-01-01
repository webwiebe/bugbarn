package mailbudget

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// sendIssues tries n issue mails of kind for project and returns how many went out.
func sendIssues(t *testing.T, b *Budget, project string, kind domain.MailKind, n int) int {
	t.Helper()
	sent := 0
	for range n {
		rec := domain.MailRecord{Path: domain.MailAdminIssue, Project: project, Kind: kind, Title: "x"}
		err := b.Send(context.Background(), rec, ok)
		switch {
		case err == nil:
			sent++
		case !errors.Is(err, ErrOverBudget):
			t.Fatal(err)
		}
	}
	return sent
}

func TestANoisyProjectAtNightLeavesRoomForAnotherInTheMorning(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	at := time.Date(2026, 12, 4, 23, 21, 0, 0, time.UTC) // 00:21 in Amsterdam
	b := testBudget(store, Options{}, &at)

	if got := sendIssues(t, b, "noisy", domain.MailKindNew, 30); got != 2 {
		t.Fatalf("noisy project sent %d, want 2", got)
	}
	at = at.Add(7 * time.Hour)
	// A restart keeps the count per project.
	b = testBudget(store, Options{}, &at)
	if got := sendIssues(t, b, "noisy", domain.MailKindNew, 1); got != 0 {
		t.Fatal("the project's cap must survive a restart")
	}
	if got := sendIssues(t, b, "quiet", domain.MailKindNew, 1); got != 1 {
		t.Fatal("another project still gets its mail")
	}
	if got := sendIssues(t, b, "noisy", domain.MailKindReturned, 5); got != 2 {
		t.Fatalf("returned mails = %d, want 2", got)
	}
}

func TestReturnedIssuesGoBeforeNewOnes(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{}, &at)

	sent := 0
	for _, p := range []string{"a", "b", "c", "d", "e", "f"} {
		sent += sendIssues(t, b, p, domain.MailKindNew, 2)
	}
	// 10 a day, one kept for ingest health, two for returned issues.
	if sent != 7 {
		t.Fatalf("new-issue mails = %d, want 7", sent)
	}
	if got := sendIssues(t, b, "g", domain.MailKindReturned, 2); got != 2 {
		t.Fatalf("returned mails = %d, want 2", got)
	}
}

func TestAFailedIssueMailUsesNoProjectSlot(t *testing.T) {
	t.Parallel()
	at := noon
	b := testBudget(testStore(t), Options{}, &at)
	boom := errors.New("smtp down")
	rec := domain.MailRecord{Path: domain.MailAdminIssue, Project: "a", Kind: domain.MailKindNew}
	for range 3 {
		if err := b.Send(context.Background(), rec, func(context.Context) error { return boom }); !errors.Is(err, boom) {
			t.Fatalf("err = %v", err)
		}
	}
	if got := sendIssues(t, b, "a", domain.MailKindNew, 3); got != 2 {
		t.Fatalf("sent = %d, want 2", got)
	}
}

func TestHeldMailIsReportedOnceTheNextMorning(t *testing.T) {
	t.Parallel()
	store := testStore(t)
	at := time.Date(2026, 12, 4, 23, 30, 0, 0, time.UTC) // 00:30 in Amsterdam
	b := testBudget(store, Options{}, &at)
	sendIssues(t, b, "noisy", domain.MailKindNew, 7)
	sendIssues(t, b, "other", domain.MailKindNew, 3)

	var subjects, texts []string
	fail := true
	send := func(_ context.Context, subject, text string) error {
		if fail {
			return errors.New("smtp down")
		}
		subjects, texts = append(subjects, subject), append(texts, text)
		return nil
	}
	report := func() error { return b.ReportHeld(context.Background(), send) }

	at = time.Date(2026, 12, 5, 5, 59, 0, 0, time.UTC) // 06:59
	if err := report(); err != nil || len(texts) != 0 {
		t.Fatalf("before 07:00: %v, %v", texts, err)
	}
	at = at.Add(2 * time.Minute)
	if err := report(); err == nil {
		t.Fatal("a failed send must be reported")
	}
	fail = false
	for range 2 {
		if err := report(); err != nil {
			t.Fatal(err)
		}
	}
	// A restart does not send it again.
	if err := testBudget(store, Options{}, &at).ReportHeld(context.Background(), send); err != nil {
		t.Fatal(err)
	}
	want := "Held back in the 24 hours up to 07:00, per project: noisy 5, other 1."
	if len(texts) != 1 || texts[0] != want || subjects[0] != "BugBarn production: 6 alert mails held back" {
		t.Fatalf("subjects = %q, texts = %q", subjects, texts)
	}
}
