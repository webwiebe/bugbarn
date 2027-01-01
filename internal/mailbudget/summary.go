package mailbudget

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

// summaryHour is the Amsterdam hour from which the held-back mails of the past
// day are reported.
const summaryHour = 7

// ReportHeld mails one line with the number of held-back mails per project over
// the 24 hours up to this morning, once. Before summaryHour, or with nothing
// held, it does nothing. A failed send is tried again on the next call. The
// summary is sent even when the day's budget is full, and counts against it.
func (b *Budget) ReportHeld(ctx context.Context, send func(ctx context.Context, subject, text string) error) error {
	now := b.now().In(b.loc)
	y, m, d := now.Date()
	to := time.Date(y, m, d, summaryHour, 0, 0, 0, b.loc)
	if now.Before(to) || b.reported.Load() == to.Unix() {
		return nil
	}
	from := time.Date(y, m, d-1, summaryHour, 0, 0, 0, b.loc)
	held, err := b.store.UnreportedHeldMail(ctx, from, to)
	if err != nil || len(held) == 0 {
		return err
	}
	subject, text := heldSummary(held)
	if err := send(ctx, subject, text); err != nil {
		return fmt.Errorf("held-mail summary: %w", err)
	}
	b.reported.Store(to.Unix()) // a failed mark must not repeat the mail
	rec := domain.MailRecord{Path: domain.MailHeldSummary, Title: subject}
	b.count(ctx, rec.Path)
	b.record(ctx, rec, domain.MailSent)
	return b.store.MarkHeldMailReported(ctx, from, to, b.now().UTC())
}

// heldSummary renders the subject and the one line, noisiest project first.
func heldSummary(held map[string]int) (subject, text string) {
	names := make([]string, 0, len(held))
	total := 0
	for name, n := range held {
		names = append(names, name)
		total += n
	}
	sort.Slice(names, func(i, j int) bool {
		if held[names[i]] != held[names[j]] {
			return held[names[i]] > held[names[j]]
		}
		return names[i] < names[j]
	})
	parts := make([]string, len(names))
	for i, name := range names {
		label := name
		if label == "" {
			label = "BugBarn"
		}
		parts[i] = fmt.Sprintf("%s %d", label, held[name])
	}
	subject = fmt.Sprintf("BugBarn production: %d alert mails held back", total)
	return subject, "Held back in the 24 hours up to 07:00, per project: " + strings.Join(parts, ", ") + "."
}
