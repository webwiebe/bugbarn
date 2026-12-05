// Package mailbudget caps how many mails BugBarn sends per Amsterdam day across
// every path. A mail over the budget is recorded and listed in the next daily
// summary (see summary.go).
package mailbudget

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
	_ "time/tzdata" // the budget's day is the Amsterdam day on any image

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tracing"
)

// DefaultDailyLimit is the number of mails per day when none is configured.
const DefaultDailyLimit = 10

// storeTimeout bounds one budget read or write, so a wedged database never
// holds back the mail that reports it.
const storeTimeout = 3 * time.Second

// ErrOverBudget is returned by Send for a mail that was folded into the daily
// summary instead of being sent.
var ErrOverBudget = errors.New("daily mail budget reached; folded into the daily summary")

var mailCounter metric.Int64Counter

func init() {
	mailCounter, _ = tracing.Meter().Int64Counter(
		"bugbarn.mail.messages",
		metric.WithDescription("Mails by path and outcome (sent, folded, summary_only)."),
		metric.WithUnit("{email}"),
	)
}

// Store persists mail records.
type Store interface {
	RecordMail(ctx context.Context, m domain.MailRecord) error
	SentMailSince(ctx context.Context, since time.Time) (map[domain.MailPath]int, error)
	UnreportedMail(ctx context.Context, limit int) ([]domain.MailRecord, int, int64, error)
	MarkMailReported(ctx context.Context, maxID int64, now time.Time) error
	PruneMailLog(ctx context.Context, before time.Time) error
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
	return &Budget{store: store, opts: opts, loc: loc, log: log, now: time.Now, sent: map[domain.MailPath]int{}}
}

// Send runs send when the day's budget allows a mail on rec.Path. Otherwise it
// records rec for the daily summary and returns ErrOverBudget.
func (b *Budget) Send(ctx context.Context, rec domain.MailRecord, send func(context.Context) error) error {
	if !b.reserve(ctx, rec.Path) {
		b.record(ctx, rec, domain.MailFolded)
		return ErrOverBudget
	}
	if err := send(ctx); err != nil {
		b.release(rec.Path)
		return err
	}
	b.record(ctx, rec, domain.MailSent)
	return nil
}

// Queue records a mail that only ever appears in the daily summary.
func (b *Budget) Queue(ctx context.Context, rec domain.MailRecord) {
	b.record(ctx, rec, domain.MailSummaryOnly)
}

// reservedPaths are the mails one slot a day is kept for until each has gone
// out: the summary that lists what was folded, and the ingest-stall alarm.
func (b *Budget) reservedPaths() []domain.MailPath {
	paths := []domain.MailPath{domain.MailDailySummary, domain.MailIngestHealth}
	if b.opts.WeeklyDigest && b.now().UTC().Weekday() == b.opts.WeeklyDay {
		paths = append(paths, domain.MailWeeklyDigest)
	}
	return paths
}

func (b *Budget) reserve(ctx context.Context, path domain.MailPath) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked(ctx)

	used := 0
	for _, n := range b.sent {
		used += n
	}
	for _, p := range b.reservedPaths() {
		if p != path && b.sent[p] == 0 {
			used++
		}
	}
	if used >= b.opts.Limit {
		return false
	}
	b.sent[path]++
	return true
}

func (b *Budget) release(path domain.MailPath) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sent[path] > 0 {
		b.sent[path]--
	}
}

// loadLocked starts a new count when the Amsterdam day changes and reads what
// was already sent that day. A failed read is tried again on the next call.
func (b *Budget) loadLocked(ctx context.Context) {
	y, m, d := b.now().In(b.loc).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, b.loc)
	if !day.Equal(b.day) {
		b.day, b.loaded, b.sent = day, false, map[domain.MailPath]int{}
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
	for p, n := range stored {
		b.sent[p] = max(b.sent[p], n)
	}
	b.loaded = true
}

// sentToday reports how many mails of path went out today.
func (b *Budget) sentToday(ctx context.Context, path domain.MailPath) (int, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loadLocked(ctx)
	return b.sent[path], b.loaded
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
