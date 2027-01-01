package domain

import "time"

// MailPath names what a mail is about, for the daily budget and its metric.
type MailPath string

const (
	MailAdminIssue   MailPath = "admin_issue"
	MailRule         MailPath = "rule"
	MailSilence      MailPath = "silence"
	MailWeeklyDigest MailPath = "weekly_digest"
	MailIngestHealth MailPath = "ingest_health"
	// MailHeldSummary is the morning line with what the budget held back.
	MailHeldSummary MailPath = "held_summary"
)

// MailKind says why an issue is mailed; empty for a mail about no issue.
type MailKind string

const (
	MailKindNew      MailKind = "new"
	MailKindReturned MailKind = "returned"
)

// ProjectMail keys the per-project daily count of issue mails.
type ProjectMail struct {
	Project string
	Kind    MailKind
}

// MailOutcome says what happened to a mail.
type MailOutcome string

const (
	// MailSent went to the relay.
	MailSent MailOutcome = "sent"
	// MailOverBudget was over the daily budget and was not sent.
	MailOverBudget MailOutcome = "over_budget"
)

// MailRecord is one mail, sent or dropped over the budget.
type MailRecord struct {
	ID       int64
	At       time.Time
	Path     MailPath
	Kind     MailKind
	Outcome  MailOutcome
	Severity string
	Project  string
	Title    string
	URL      string
}
