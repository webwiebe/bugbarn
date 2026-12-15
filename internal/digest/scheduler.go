package digest

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// BuildNotifiers constructs the list of notifiers from configuration.
func BuildNotifiers(cfg Config) []Notifier {
	var notifiers []Notifier
	if cfg.WebhookURL != "" {
		notifiers = append(notifiers, &WebhookNotifier{URL: cfg.WebhookURL})
	}
	if cfg.Mail.Active() {
		notifiers = append(notifiers, &EmailNotifier{Cfg: cfg.Mail, Budget: cfg.MailBudget})
	}
	return notifiers
}

// StartScheduler launches a goroutine that fires the digest at the configured
// weekday and hour (UTC). It returns immediately; the goroutine runs until ctx
// is canceled. No-ops if cfg.Enabled() is false.
// If wg is non-nil, it increments the WaitGroup before starting and decrements
// it when the goroutine exits, so callers can wait for a clean shutdown.
func StartScheduler(ctx context.Context, cfg Config, store Store, log *slog.Logger, wg *sync.WaitGroup) {
	if log == nil {
		log = slog.Default()
	}
	log = log.With("component", "digest")
	if !cfg.Enabled() {
		return
	}
	notifiers := BuildNotifiers(cfg)
	if len(notifiers) == 0 {
		return
	}
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		defer func() {
			if p := recover(); p != nil {
				log.Error("digest scheduler panic", "panic", p)
			}
		}()
		run(ctx, log, cfg, store, notifiers)
	}()
}

func run(ctx context.Context, log *slog.Logger, cfg Config, store Store, notifiers []Notifier) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	runTicks(ctx, log, cfg, store, notifiers, ticker.C)
}

// due reports whether the digest should fire at now: the weekday and hour match
// the configuration (UTC) and the last run was at least 23 hours ago.
func due(cfg Config, now, lastFired time.Time) bool {
	now = now.UTC()
	if int(now.Weekday()) != cfg.Day || now.Hour() != cfg.Hour {
		return false
	}
	return lastFired.IsZero() || now.Sub(lastFired) >= 23*time.Hour
}

// retryDue reports whether a digest held back by the daily mail budget should
// be offered again at now: the configured hour on a later day, at least 23
// hours after the last attempt. The weekly slot itself is due's business.
func retryDue(cfg Config, now, lastFired time.Time) bool {
	now = now.UTC()
	return now.Hour() == cfg.Hour && now.Sub(lastFired) >= 23*time.Hour
}

// runTicks fires the digest on each tick that is due, until ctx is canceled.
// A channel the daily mail budget held back is tried again on each following
// day, at the same hour, until it is delivered or the next weekly digest
// replaces it.
func runTicks(ctx context.Context, log *slog.Logger, cfg Config, store Store, notifiers []Notifier, ticks <-chan time.Time) {
	lastFired := loadLastRun(ctx, log, cfg.Marks)
	var held []Notifier
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticks:
			now = now.UTC()
			switch {
			case due(cfg, now, lastFired):
				held = fire(ctx, log, cfg, store, notifiers)
			case len(held) > 0 && retryDue(cfg, now, lastFired):
				held = fire(ctx, log, cfg, store, held)
			default:
				continue
			}
			lastFired = now
			recordRun(ctx, log, cfg.Marks, now)
		}
	}
}

// loadLastRun reads the stored time of the last run. A marker that cannot be
// read costs at most one repeated digest, so the schedule starts without it.
func loadLastRun(ctx context.Context, log *slog.Logger, marks RunMarks) time.Time {
	if marks == nil {
		return time.Time{}
	}
	at, err := marks.LastRun(ctx)
	if err != nil {
		log.WarnContext(ctx, "digest last run unreadable; starting without it", "error", err)
		return time.Time{}
	}
	return at.UTC()
}

func recordRun(ctx context.Context, log *slog.Logger, marks RunMarks, at time.Time) {
	if marks == nil {
		return
	}
	if err := marks.RecordRun(ctx, at); err != nil {
		log.WarnContext(ctx, "digest last run not stored; a restart in this hour sends again", "error", err)
	}
}

// fire sends the digest through notifiers and returns those the daily mail
// budget held back.
func fire(ctx context.Context, log *slog.Logger, cfg Config, store Store, notifiers []Notifier) []Notifier {
	log.InfoContext(ctx, "sending weekly digest")
	// Send owns its own gather/delivery budgets; ctx here only carries
	// shutdown cancellation.
	errs := Send(ctx, log, cfg, store, notifiers)
	// Send already logged each failure; this line only closes the run.
	if len(errs) == 0 {
		log.InfoContext(ctx, "digest sent")
	} else {
		log.InfoContext(ctx, "digest finished with failures", "failures", len(errs))
	}
	return overBudget(notifiers, errs)
}
