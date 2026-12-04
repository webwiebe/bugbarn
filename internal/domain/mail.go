package domain

import "time"

// MailPath names what a mail is about, for the daily budget and its metric.
type MailPath string

const (
	MailAdminIssue   MailPath = "admin_issue"
	MailRule         MailPath = "rule"
	MailSilence      MailPath = "silence"
	MailWeeklyDigest MailPath = "weekly_digest"
	MailDailySummary MailPath = "daily_summary"
	MailIngestHealth MailPath = "ingest_health"
)

// MailOutcome says what happened to a mail.
type MailOutcome string

const (
	// MailSent went to the relay on its own.
	MailSent MailOutcome = "sent"
	// MailFolded was over the daily budget and waits for the daily summary.
	MailFolded MailOutcome = "folded"
	// MailSummaryOnly never gets its own mail and waits for the daily summary.
	MailSummaryOnly MailOutcome = "summary_only"
)

// MailRecord is one mail, sent or held back.
type MailRecord struct {
	ID       int64
	At       time.Time
	Path     MailPath
	Outcome  MailOutcome
	Severity string
	Project  string
	Title    string
	URL      string
}
