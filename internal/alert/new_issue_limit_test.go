package alert

import (
	"log/slog"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domainevents"
)

func TestNewIssueLimiter_CapsPerProjectPerWindow(t *testing.T) {
	t.Parallel()

	clock := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	l := newNewIssueLimiter()
	l.now = func() time.Time { return clock }

	for i := 0; i < newIssueMailMax; i++ {
		if send, _ := l.admit("a"); !send {
			t.Fatalf("mail %d of project a should go out", i+1)
		}
	}
	if send, first := l.admit("a"); send || !first {
		t.Fatalf("first mail past the cap: send %v, first %v", send, first)
	}
	if send, first := l.admit("a"); send || first {
		t.Fatalf("later suppression: send %v, first %v", send, first)
	}
	if send, _ := l.admit("b"); !send {
		t.Fatal("another project has its own budget")
	}
	clock = clock.Add(newIssueMailWindow)
	if send, _ := l.admit("a"); !send {
		t.Fatal("a fresh window sends again")
	}
}

func TestEvaluator_NewIssueFloodMailsFivePerWindow(t *testing.T) {
	t.Parallel()

	notif := &fakeNotifier{configured: true}
	evaluator := NewEvaluator(newFakeRepo(nil), notif, "http://example.com", "admin@example.com", slog.Default())
	clock := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
	evaluator.newIssues.now = func() time.Time { return clock }
	issue := issueWith("error", "production")

	var bus domainevents.Bus
	bus.Subscribe(evaluator.HandleEvent)
	for i := 0; i < 100; i++ {
		bus.Publish(domainevents.IssueCreated{Issue: issue, ProjectID: 3})
	}
	if calls := waitForCalls(notif, newIssueMailMax); len(calls) != newIssueMailMax {
		t.Fatalf("expected %d new-issue mails, got %d", newIssueMailMax, len(calls))
	}

	clock = clock.Add(newIssueMailWindow)
	bus.Publish(domainevents.IssueCreated{Issue: issue, ProjectID: 3})
	for _, c := range waitForCalls(notif, newIssueMailMax+1) {
		if c.Condition != "new_issue" {
			t.Fatalf("unexpected mail %+v", c)
		}
	}
}

func TestEvaluator_RuleMailsShareTheNewIssueCap(t *testing.T) {
	t.Parallel()

	rules := []Rule{
		{ID: "alert-mail", Name: "Mail", Enabled: true, Condition: "new_issue", EmailTo: "owner@example.com"},
		{ID: "alert-hook", Name: "Hook", Enabled: true, Condition: "new_issue", WebhookURL: "http://hook.test"},
	}
	notif := &fakeNotifier{configured: true}
	evaluator := NewEvaluator(newFakeRepo(rules), notif, "http://example.com", "", slog.Default())
	clock := time.Date(2026, 10, 25, 12, 0, 0, 0, time.UTC)
	evaluator.newIssues.now = func() time.Time { return clock }

	var bus domainevents.Bus
	bus.Subscribe(evaluator.HandleEvent)
	const burst = 40
	for i := 0; i < burst; i++ {
		bus.Publish(domainevents.IssueCreated{Issue: issueWith("error", "production"), ProjectID: 9})
	}

	// Every webhook fires; the email rule stops at the cap.
	calls := waitForCalls(notif, burst+newIssueMailMax)
	var mails, hooks int
	for _, c := range calls {
		switch c.ID {
		case "alert-mail":
			mails++
		case "alert-hook":
			hooks++
		}
	}
	if mails != newIssueMailMax {
		t.Errorf("rule mails = %d, want the cap of %d", mails, newIssueMailMax)
	}
	if hooks != burst {
		t.Errorf("webhook rule fired %d times, want %d", hooks, burst)
	}
}
