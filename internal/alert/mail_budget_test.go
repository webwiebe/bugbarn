package alert

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/domainevents"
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
		level, env string
		want       bool
	}{
		{"error", "production", true},
		{"FATAL", "Production", true},
		{"error", "", true},
		{"warning", "production", false},
		{"info", "production", false},
		{"error", "staging", false},
		{"fatal", "testing", false},
	} {
		if got := urgent(issueWith(tc.level, tc.env)); got != tc.want {
			t.Errorf("urgent(%q, %q) = %v, want %v", tc.level, tc.env, got, tc.want)
		}
	}
}

func TestEvaluator_OnlyUrgentIssuesAreMailed(t *testing.T) {
	t.Parallel()
	rules := []Rule{
		{ID: "mail-new", Name: "Mail", Enabled: true, Condition: "new_issue", EmailTo: "owner@example.com"},
		{ID: "mail-count", Name: "Count", Enabled: true, Condition: "event_count_exceeds", Threshold: 1, EmailTo: "o@example.com"},
		{ID: "hook-count", Name: "Hook", Enabled: true, Condition: "event_count_exceeds", Threshold: 1, WebhookURL: "http://hook.test"},
	}
	notif := &fakeNotifier{configured: true}
	e := NewEvaluator(newFakeRepo(rules), notif, "http://example.com", "admin@example.com", slog.Default())

	quiet := issueWith("warning", "production")
	quiet.EventCount = 100
	e.HandleEvent(domainevents.IssueCreated{Issue: quiet, ProjectID: 1})
	e.HandleEvent(domainevents.IssueRegressed{Issue: issueWith("error", "staging"), ProjectID: 1})
	e.HandleEvent(domainevents.IssueEventRecorded{Issue: quiet, ProjectID: 1})
	loud := issueWith("error", "production")
	loud.EventCount = 100
	e.HandleEvent(domainevents.IssueEventRecorded{Issue: loud, ProjectID: 1})
	// Only the webhook rule fires, once for each recorded event.
	for _, c := range waitForCalls(notif, 3) {
		if c.ID != "hook-count" {
			t.Fatalf("unexpected delivery %+v", c)
		}
	}

	e.HandleEvent(domainevents.IssueCreated{Issue: loud, ProjectID: 1})
	ids := map[string]bool{}
	for _, c := range waitForCalls(notif, 4) {
		ids[c.ID] = true
	}
	if !ids["mail-new"] || !ids["admin-new_issue"] || ids["mail-count"] {
		t.Fatalf("deliveries = %v", ids)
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
