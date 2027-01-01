// Package mailbudget caps how many mails BugBarn sends per Amsterdam day across
// every path, and per project for issue mails. A mail over the budget is recorded and not sent. It is a safety
// net: only mails the owner must act on reach it.
package mailbudget

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
	_ "time/tzdata" // the budget's day is the Amsterdam day on any image

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// DefaultDailyLimit is the number of mails per day when none is configured.
const DefaultDailyLimit = 10

const (
	// projectIssueMailMax is how many mails about new issues, and separately
	// about returned ones, one project gets per day.
	projectIssueMailMax = 2
	// returnedReserve is how many of the day's mails new issues leave for
	// returned ones, so a regression goes before a new issue.
	returnedReserve = 2
)

// keepRecords is how long mail records are kept.
const keepRecords = 30 * 24 * time.Hour

// storeTimeout bounds one budget read or write, so a wedged database never
// holds back the mail that reports it.
const storeTimeout = 3 * time.Second

// ErrOverBudget is returned by Send for a mail the day's budget has no room for.
var ErrOverBudget = errors.New("daily mail budget reached; not mailed")

var mailCounter metric.Int64Counter

func init() {
	mailCounter, _ = tracing.Meter().Int64Counter(
		"bugbarn.mail.messages",
		metric.WithDescription("Mails by path and outcome (sent, over_budget)."),
		metric.WithUnit("{email}"),
	)
}

// Store persists mail records.
type Store interface {
	RecordMail(ctx context.Context, m domain.MailRecord) error
	SentMailSince(ctx context.Context, since time.Time) (map[domain.MailPath]int, error)
	PruneMailLog(ctx context.Context, before time.Time) error
	SentIssueMailSince(ctx context.Context, since time.Time) (map[domain.ProjectMail]int, error)
	UnreportedHeldMail(ctx context.Context, from, to time.Time) (map[string]int, error)
	MarkHeldMailReported(ctx context.Context, from, to, at time.Time) error
}

// Options configure a Budget.
type Options struct {
	// Limit is the number of mails per day; 0 means DefaultDailyLimit.
	Limit int
	// WeeklyDigest keeps a slot free on WeeklyDay (UTC weekday) for that mail.
	WeeklyDigest bool
	WeeklyDay    time.Weekday
}

// Budget counts the day's mails. The count is held in memory and loaded from
// the store, so it survives a restart.
type Budget struct {
	store Store
	opts  Options
	loc   *time.Location
	log   *slog.Logger
	now   func() time.Time

	mu     sync.Mutex
	day    time.Time // start of the day sent counts
	loaded bool
	sent   map[domain.MailPath]int // includes sends in flight
	issues map[domain.ProjectMail]int

	// reported is the morning whose held-mail summary has gone out.
	reported atomic.Int64
}

// New builds a Budget.
func New(store Store, opts Options, log *slog.Logger) *Budget {
	if opts.Limit <= 0 {
		opts.Limit = DefaultDailyLimit
	}
	loc, err := time.LoadLocation("Europe/Amsterdam")
	if err != nil {
		loc = time.UTC
	}
	return &Budget{store: store, opts: opts, loc: loc, log: log, now: time.Now, sent: map[domain.MailPath]int{},
		issues: map[domain.ProjectMail]int{}}
}

// Send runs send when the day's budget allows a mail on rec.Path. Otherwise it
// records rec and returns ErrOverBudget.
func (b *Budget) Send(ctx context.Context, rec domain.MailRecord, send func(context.Context) error) error {
	if !b.reserve(ctx, rec) {
		b.record(ctx, rec, domain.MailOverBudget)
		return ErrOverBudget
	}
	if err := send(ctx); err != nil {
		b.release(rec)
		return err
	}
	b.record(ctx, rec, domain.MailSent)
	return nil
}

// reservedPaths are the mails one slot a day is kept for until each has gone
// out: the ingest-stall alarm, and the weekly digest on its day.
func (b *Budget) reservedPaths() []domain.MailPath {
	paths := []domain.MailPath{domain.MailIngestHealth}
	if b.opts.WeeklyDigest && b.now().UTC().Weekday() == b.opts.WeeklyDay {
		paths = append(paths, domain.MailWeeklyDigest)
	}
	return paths
}

func (b *Budget) reserve(ctx context.Context, rec domain.MailRecord) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked(ctx)

	used := 0
	for _, n := range b.sent {
		used += n
	}
	for _, p := range b.reservedPaths() {
		if p != rec.Path && b.sent[p] == 0 {
			used++
		}
	}
	limit := b.opts.Limit
	if rec.Kind == domain.MailKindNew {
		limit -= min(returnedReserve, b.opts.Limit/4)
	}
	if used >= limit {
		return false
	}
	if rec.Kind != "" {
		key := domain.ProjectMail{Project: rec.Project, Kind: rec.Kind}
		if b.issues[key] >= projectIssueMailMax {
			return false
		}
		b.issues[key]++
	}
	b.sent[rec.Path]++
	return true
}

func (b *Budget) release(rec domain.MailRecord) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sent[rec.Path] > 0 {
		b.sent[rec.Path]--
	}
	key := domain.ProjectMail{Project: rec.Project, Kind: rec.Kind}
	if b.issues[key] > 0 {
		b.issues[key]--
	}
}

// count adds a mail that went out without a reservation.
func (b *Budget) count(ctx context.Context, path domain.MailPath) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked(ctx)
	b.sent[path]++
}

// loadLocked starts a new count when the Amsterdam day changes and reads what
// was already sent that day. A failed read is tried again on the next call.
func (b *Budget) loadLocked(ctx context.Context) {
	y, m, d := b.now().In(b.loc).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, b.loc)
	if !day.Equal(b.day) {
		b.day, b.loaded, b.sent = day, false, map[domain.MailPath]int{}
		b.issues = map[domain.ProjectMail]int{}
		b.prune(ctx)
	}
	if b.loaded {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	stored, err := b.store.SentMailSince(ctx, day)
	if err != nil {
		b.log.Warn("mail budget: could not read today's count", "error", err)
		return
	}
	issues, err := b.store.SentIssueMailSince(ctx, day)
	if err != nil {
		b.log.Warn("mail budget: could not read today's count per project", "error", err)
		return
	}
	for p, n := range stored {
		b.sent[p] = max(b.sent[p], n)
	}
	for k, n := range issues {
		b.issues[k] = max(b.issues[k], n)
	}
	b.loaded = true
}

// prune drops old mail records, once per day.
func (b *Budget) prune(ctx context.Context) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if err := b.store.PruneMailLog(ctx, b.now().Add(-keepRecords)); err != nil {
		b.log.Warn("mail budget: prune mail log", "error", err)
	}
}

func (b *Budget) record(ctx context.Context, rec domain.MailRecord, outcome domain.MailOutcome) {
	rec.Outcome, rec.At = outcome, b.now().UTC()
	mailCounter.Add(ctx, 1, metric.WithAttributes(
		attribute.String("path", string(rec.Path)), attribute.String("outcome", string(outcome))))
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), storeTimeout)
	defer cancel()
	if err := b.store.RecordMail(ctx, rec); err != nil {
		b.log.Error("mail budget: could not record a mail", "path", rec.Path, "outcome", outcome,
			"project", rec.Project, "title", rec.Title, "error", err)
	}
}
