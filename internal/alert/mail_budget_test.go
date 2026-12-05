package alert

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/mail"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
)

func issueWith(level, env string) domain.Issue {
	i := domain.Issue{ID: "issue-000001", Title: "boom", ProjectSlug: "demo"}
	i.RepresentativeEvent.Severity = level
	if env != "" {
		i.RepresentativeEvent.Attributes = map[string]any{"environment": env}
	}
	return i
}

func TestUrgent(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		level, env, condition string
		want                  bool
	}{
		{"error", "production", "new_issue", true},
		{"FATAL", "Production", "regression", true},
		{"error", "", "new_issue", true},
		{"warning", "production", "new_issue", false},
		{"info", "production", "event_spike", false},
		{"error", "staging", "new_issue", false},
		{"fatal", "testing", "regression", false},
		{"error", "production", "new_issue_flood", false},
	} {
		if got := urgent(issueWith(tc.level, tc.env), tc.condition); got != tc.want {
			t.Errorf("urgent(%q, %q, %q) = %v, want %v", tc.level, tc.env, tc.condition, got, tc.want)
		}
	}
}

func TestEvaluator_OnlyUrgentAdminNoticesAreMailedAtOnce(t *testing.T) {
	t.Parallel()
	notif := &fakeNotifier{configured: true}
	budget := &captureBudget{}
	e := NewEvaluator(newFakeRepo(nil), notif, "http://example.com", "admin@example.com", slog.Default())
	e.SetMailSummary(budget)

	e.notifyAdmin(issueWith("warning", "production"), "new_issue")
	e.notifyAdmin(issueWith("error", "staging"), "new_issue")
	if len(budget.queued) != 2 || budget.queued[0].Path != domain.MailAdminIssue || budget.queued[1].Project != "demo" {
		t.Fatalf("queued = %+v", budget.queued)
	}
	e.notifyAdmin(issueWith("error", "production"), "new_issue")
	if calls := waitForCalls(notif, 1); len(calls) != 1 {
		t.Fatalf("mailed = %+v", calls)
	}
}

func TestDeliverer_EmailGoesThroughTheBudget(t *testing.T) {
	t.Parallel()
	budget := &captureBudget{sendErr: mailbudget.ErrOverBudget}
	d := NewDeliverer(mail.Config{Enabled: true, Host: "smtp.invalid", Port: 25, From: "a@example.com"})
	d.SetMailBudget(budget)

	rule := Rule{ID: "r1", Name: "mine", EmailTo: "b@example.com", Condition: "new_issue"}
	err := d.Fire(context.Background(), rule, issueWith("error", "production"), "http://example.com")
	if !errors.Is(err, mailbudget.ErrOverBudget) {
		t.Fatalf("err = %v, want ErrOverBudget", err)
	}
}

func TestMailRecord(t *testing.T) {
	t.Parallel()
	rec := mailRecord(domain.MailRule, "regression", issueWith("error", "production"), "http://example.com")
	if rec.Path != domain.MailRule || rec.Project != "demo" || rec.Severity != "error" || rec.URL == "" || rec.Title == "" {
		t.Fatalf("record = %+v", rec)
	}
}
