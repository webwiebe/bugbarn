package main

import (
	"context"
	"html"
	"log/slog"
	"sync"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/alert"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/mail"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
	"github.com/wiebe-xyz/bugbarn/internal/tick"
)

func newMailBudget(cfg config.Config, store *storage.Store, log *slog.Logger) *mailbudget.Budget {
	return mailbudget.New(store.Domains().Settings, mailbudget.Options{
		Limit:        cfg.MailDailyLimit,
		WeeklyDigest: cfg.Digest.Mail.Active(),
		WeeklyDay:    time.Weekday(cfg.Digest.Day),
	}, log.With("component", "mail-budget"))
}

// stoppedSenderNotifier returns who mails the owner about a stopped sender, or
// nil. Only production does: staging and testing projects go quiet all the time.
func stoppedSenderNotifier(cfg config.Config, budget *mailbudget.Budget) *alert.SilenceNotifier {
	mc := cfg.Digest.Mail
	if !cfg.IsProduction() || cfg.AdminAlertEmail == "" || !mc.Enabled || mc.Host == "" {
		return nil
	}
	return alert.NewSilenceNotifier(budget, cfg.PublicURL, func(ctx context.Context, subject, plain, html string) error {
		return mail.Send(ctx, mc, cfg.AdminAlertEmail, subject, plain, html)
	})
}

// heldReportInterval is how often the writer looks for held-back mails to report.
const heldReportInterval = 5 * time.Minute

// heldSummarySender mails the owner the morning line with the held-back mails,
// or is nil. Like the other owner mails of this instance it is production only.
func heldSummarySender(cfg config.Config) func(ctx context.Context, subject, text string) error {
	mc := cfg.Digest.Mail
	if !cfg.IsProduction() || cfg.AdminAlertEmail == "" || !mc.Enabled || mc.Host == "" {
		return nil
	}
	return func(ctx context.Context, subject, text string) error {
		text += "\n\n" + cfg.PublicURL
		return mail.Send(ctx, mc, cfg.AdminAlertEmail, subject, text, "<p>"+html.EscapeString(text)+"</p>")
	}
}

// startHeldMailReport looks every heldReportInterval whether the morning's
// summary of held-back mails is due.
func startHeldMailReport(
	ctx context.Context, cfg config.Config, budget *mailbudget.Budget, wg *sync.WaitGroup, log *slog.Logger,
) {
	send := heldSummarySender(cfg)
	if send == nil {
		return
	}
	tick.Start(ctx, wg, heldReportInterval, func(time.Time) { reportHeldMail(ctx, budget, send, log) })
}

func reportHeldMail(
	ctx context.Context, budget *mailbudget.Budget,
	send func(ctx context.Context, subject, text string) error, log *slog.Logger,
) {
	if err := budget.ReportHeld(ctx, send); err != nil && ctx.Err() == nil {
		log.Warn("held-mail summary not sent; trying again", "error", err)
	}
}
