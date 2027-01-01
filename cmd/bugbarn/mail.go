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

// startHeldMailReport mails the owner each morning how many mails per project
// the budget held back. Like the other owner mails of this instance it runs in
// production only.
func startHeldMailReport(
	ctx context.Context, cfg config.Config, budget *mailbudget.Budget, wg *sync.WaitGroup, log *slog.Logger,
) {
	mc := cfg.Digest.Mail
	if !cfg.IsProduction() || cfg.AdminAlertEmail == "" || !mc.Enabled || mc.Host == "" {
		return
	}
	tick.Start(ctx, wg, heldReportInterval, func(time.Time) {
		err := budget.ReportHeld(ctx, func(ctx context.Context, subject, text string) error {
			text += "\n\n" + cfg.PublicURL
			return mail.Send(ctx, mc, cfg.AdminAlertEmail, subject, text, "<p>"+html.EscapeString(text)+"</p>")
		})
		if err != nil && ctx.Err() == nil {
			log.Warn("held-mail summary not sent; trying again", "error", err)
		}
	})
}
