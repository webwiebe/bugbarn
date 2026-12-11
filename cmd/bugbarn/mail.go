package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/alert"
	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/mail"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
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
	if cfg.Environment != "production" || cfg.AdminAlertEmail == "" || !mc.Enabled || mc.Host == "" {
		return nil
	}
	return alert.NewSilenceNotifier(budget, cfg.PublicURL, func(ctx context.Context, subject, plain, html string) error {
		return mail.Send(ctx, mc, cfg.AdminAlertEmail, subject, plain, html)
	})
}
