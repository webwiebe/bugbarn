package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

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

// startMailSummary mails the admin address what was held back, once a day. Only
// production sends it: a testing or staging instance has a budget of its own,
// and its summary would add to the same inbox.
func startMailSummary(ctx context.Context, cfg config.Config, budget *mailbudget.Budget, wg *sync.WaitGroup) {
	mc := cfg.Digest.Mail
	production := cfg.Environment == "" || cfg.Environment == "production"
	if !production || cfg.AdminAlertEmail == "" || !mc.Enabled || mc.Host == "" {
		return
	}
	budget.StartSummary(ctx, wg, cfg.Environment, func(ctx context.Context, subject, plain, html string) error {
		return mail.Send(ctx, mc, cfg.AdminAlertEmail, subject, plain, html)
	})
}
