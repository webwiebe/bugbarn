package alert

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/domainevents"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
)

// notifier delivers alert notifications. *Deliverer is the production
// implementation; tests substitute a fake.
type notifier interface {
	Fire(ctx context.Context, rule Rule, issue domain.Issue, publicURL string) error
	EmailConfigured() bool
}

// Evaluator subscribes to the domain event bus and fires alert webhooks when
// configured conditions are met.
type Evaluator struct {
	repo       Repository
	deliverer  notifier
	publicURL  string
	adminEmail string
	log        *slog.Logger
}

// urgent reports whether an issue is mailed: a production issue at level error
// or fatal. An issue that names no environment counts as production. Everything
// else stays an open issue and gets no mail.
func urgent(issue domain.Issue) bool {
	switch strings.ToLower(environmentOf(issue)) {
	case "", "production", "prod":
	default:
		return false
	}
	switch severityFromIssue(issue) {
	case "error", "fatal", "critical", "panic":
		return true
	}
	return false
}

// NewEvaluator creates an Evaluator wired to the given repository and deliverer.
// When adminEmail is set and SMTP is configured, every urgent new issue and
// regression is emailed to that address regardless of per-project alert rules.
func NewEvaluator(repo Repository, deliverer notifier, publicURL, adminEmail string, log *slog.Logger) *Evaluator {
	return &Evaluator{
		repo: repo, deliverer: deliverer, publicURL: publicURL, adminEmail: adminEmail, log: log,
	}
}

// HandleEvent receives a domain event and dispatches to condition evaluation.
// This method is safe to pass to Bus.Subscribe directly.
func (e *Evaluator) HandleEvent(evt any) {
	ctx := context.Background()
	switch v := evt.(type) {
	case domainevents.IssueCreated:
		e.evaluate(ctx, v.ProjectID, v.Issue, "new_issue")
		e.evaluate(ctx, v.ProjectID, v.Issue, "message_contains")
		e.notifyAdmin(v.Issue, "new_issue")
	case domainevents.IssueRegressed:
		e.evaluate(ctx, v.ProjectID, v.Issue, "regression")
		e.evaluate(ctx, v.ProjectID, v.Issue, "message_contains")
		e.notifyAdmin(v.Issue, "regression")
	case domainevents.IssueEventRecorded:
		e.evaluate(ctx, v.ProjectID, v.Issue, "event_count_exceeds")
	}
}

// notifyAdmin emails the configured admin address for every urgent new issue
// and regression, across all projects. It is independent of per-project alert
// rules so newly created projects are covered automatically. No-op when no
// admin address is configured or SMTP is not set up.
func (e *Evaluator) notifyAdmin(issue domain.Issue, conditionType string) {
	if e.adminEmail == "" || !e.deliverer.EmailConfigured() || !urgent(issue) {
		return
	}

	rule := Rule{
		ID:        "admin-" + conditionType,
		Name:      "Admin notifications",
		Enabled:   true,
		EmailTo:   e.adminEmail,
		Condition: conditionType,
	}
	iss := issue

	go func() {
		defer func() {
			if p := recover(); p != nil {
				e.log.Error("admin alert delivery panic", "issue_id", iss.ID, "condition", conditionType, "panic", p)
			}
		}()

		fireCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		if err := e.deliverer.Fire(fireCtx, rule, iss, e.publicURL); err != nil {
			if errors.Is(err, mailbudget.ErrOverBudget) {
				e.log.Info("admin alert over the daily mail budget", "issue_id", iss.ID, "condition", conditionType)
				return
			}
			e.log.Error("failed to fire admin alert", "issue_id", iss.ID, "condition", conditionType, "error", err)
			return
		}
		e.log.Info("admin alert sent", "issue_id", iss.ID, "project", iss.ProjectSlug, "condition", conditionType)
	}()
}

// ruleMatches reports whether rule applies to issue for conditionType, before
// the cooldown check. A rule that sends email matches only a new or regressed
// urgent issue.
func ruleMatches(rule Rule, issue domain.Issue, conditionType string) bool {
	if !rule.Enabled || rule.Condition != conditionType {
		return false
	}
	if rule.EmailTo != "" && (conditionType == "event_count_exceeds" || !urgent(issue)) {
		return false
	}
	switch conditionType {
	case "event_count_exceeds":
		return rule.Threshold > 0 && issue.EventCount > rule.Threshold
	case "message_contains":
		return rule.Param != "" && strings.Contains(strings.ToLower(issue.Title), strings.ToLower(rule.Param))
	}
	return true
}

// evaluate fires the matching project rules.
func (e *Evaluator) evaluate(ctx context.Context, projectID int64, issue domain.Issue, conditionType string) {
	rules, err := e.repo.ListForProject(ctx, projectID)
	if err != nil {
		e.log.Error("failed to list rules for project", "project_id", projectID, "error", err)
		return
	}

	for _, rule := range rules {
		if !ruleMatches(rule, issue, conditionType) {
			continue
		}
		if !e.cooldownPassed(ctx, rule, issue.ID) {
			continue
		}

		go e.fireRule(ctx, rule, issue)
	}
}

// fireRule delivers one rule's alert and records the firing. It runs in its own
// goroutine, so a panic is recovered and logged here.
func (e *Evaluator) fireRule(ctx context.Context, r Rule, iss domain.Issue) {
	defer func() {
		if p := recover(); p != nil {
			e.log.Error("alert delivery panic", "alert_id", r.ID, "issue_id", iss.ID, "panic", p)
		}
	}()

	fireCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// A mail over the budget counts as fired for the cooldown.
	switch err := e.deliverer.Fire(fireCtx, r, iss, e.publicURL); {
	case errors.Is(err, mailbudget.ErrOverBudget):
		e.log.Info("alert over the daily mail budget", "alert_id", r.ID, "issue_id", iss.ID)
	case err != nil:
		e.log.Error("failed to fire alert", "alert_id", r.ID, "issue_id", iss.ID, "error", err)
		return
	default:
		e.log.Info("alert sent", "alert_id", r.ID, "issue_id", iss.ID, "project", iss.ProjectSlug, "condition", r.Condition)
	}

	if err := e.repo.RecordFiring(ctx, r.ID, iss.ID); err != nil {
		e.log.Error("failed to record firing", "alert_id", r.ID, "issue_id", iss.ID, "error", err)
	}
	if err := e.repo.UpdateLastFired(ctx, r.ID, time.Now().UTC()); err != nil {
		e.log.Error("failed to update last_fired", "alert_id", r.ID, "error", err)
	}
}

// cooldownPassed returns true when enough time has elapsed since the last firing
// for this alert/issue pair to fire again.
func (e *Evaluator) cooldownPassed(ctx context.Context, rule Rule, issueID string) bool {
	if rule.CooldownMinutes <= 0 {
		return true
	}
	last, err := e.repo.LastFiring(ctx, rule.ID, issueID)
	if err != nil {
		e.log.Error("failed to check last firing", "alert_id", rule.ID, "issue_id", issueID, "error", err)
		return false
	}
	if last.IsZero() {
		return true
	}
	return time.Since(last) >= time.Duration(rule.CooldownMinutes)*time.Minute
}
