package alert

import (
	"context"
	"fmt"
	"html"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// SilenceNotifier mails the owner that a project stopped sending. It satisfies
// silence.Notifier.
type SilenceNotifier struct {
	budget    MailBudget
	publicURL string
	send      func(ctx context.Context, subject, plain, html string) error
}

// NewSilenceNotifier builds a notifier sending with send, within budget.
func NewSilenceNotifier(
	budget MailBudget, publicURL string, send func(ctx context.Context, subject, plain, html string) error,
) *SilenceNotifier {
	return &SilenceNotifier{budget: budget, publicURL: publicURL, send: send}
}

// NotifyStopped mails that slug has sent no logs for gap and that its ingest
// key has not been used since.
func (n *SilenceNotifier) NotifyStopped(ctx context.Context, slug string, gap time.Duration) error {
	subject := fmt.Sprintf("BugBarn: %s stopped sending", slug)
	text := fmt.Sprintf("%s sent logs regularly and has sent none for %d hours. Its ingest key has not been "+
		"used since. Check that the app runs and that its BugBarn key and endpoint work.", slug, int(gap.Hours()))
	rec := domain.MailRecord{
		Path: domain.MailSilence, Severity: "error", Project: slug, Title: subject, URL: n.publicURL,
	}
	body := "<p>" + html.EscapeString(text) + "</p>"
	return n.budget.Send(ctx, rec, func(ctx context.Context) error {
		return n.send(ctx, subject, text+"\n\n"+n.publicURL, body)
	})
}
