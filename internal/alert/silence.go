package alert

import (
	"context"
	"fmt"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// SilenceNotifier puts a project that used to report and has gone quiet in the
// daily summary. It satisfies silence.Notifier.
type SilenceNotifier struct {
	budget MailBudget
}

// NewSilenceNotifier builds a notifier queueing into budget.
func NewSilenceNotifier(budget MailBudget) *SilenceNotifier {
	return &SilenceNotifier{budget: budget}
}

// NotifySilent queues one info line about slug having reported nothing for
// silentFor. A quiet project is often good news, so it gets no mail of its own.
func (n *SilenceNotifier) NotifySilent(ctx context.Context, slug string, silentFor time.Duration) error {
	n.budget.Queue(ctx, domain.MailRecord{
		Path:     domain.MailSilence,
		Severity: "info",
		Project:  slug,
		Title: fmt.Sprintf("No errors from this project for %d days; it reported regularly before",
			int(silentFor.Hours()/24)),
	})
	return nil
}
