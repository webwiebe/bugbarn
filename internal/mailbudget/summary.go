package mailbudget

import (
	"context"
	"fmt"
	"html"
	"strings"
	"sync"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
	"github.com/wiebe-xyz/bugbarn/internal/tick"
)

const (
	// summaryHour is the Amsterdam hour the daily summary goes out in.
	summaryHour = 8
	// summaryMaxItems bounds the items one summary lists.
	summaryMaxItems = 200
	// keepRecords is how long mail records are kept.
	keepRecords = 30 * 24 * time.Hour
)

// SendFunc delivers one rendered mail.
type SendFunc func(ctx context.Context, subject, plain, html string) error

// StartSummary sends the daily summary in its hour until ctx ends. A day with
// nothing held back sends no mail.
func (b *Budget) StartSummary(ctx context.Context, wg *sync.WaitGroup, origin string, send SendFunc) {
	tick.Start(ctx, wg, 5*time.Minute, func(time.Time) { b.summarize(ctx, origin, send) })
}

func (b *Budget) summarize(ctx context.Context, origin string, send SendFunc) {
	now := b.now()
	if now.In(b.loc).Hour() != summaryHour {
		return
	}
	if n, loaded := b.sentToday(ctx, domain.MailDailySummary); n > 0 || !loaded {
		return
	}
	items, total, maxID, err := b.store.UnreportedMail(ctx, summaryMaxItems)
	if err != nil {
		b.log.Error("mail summary: read held-back mail", "error", err)
		return
	}
	if total == 0 {
		return
	}
	subject, plain, body := b.render(origin, items, total)
	rec := domain.MailRecord{Path: domain.MailDailySummary, Title: subject}
	if err := b.Send(ctx, rec, func(ctx context.Context) error { return send(ctx, subject, plain, body) }); err != nil {
		b.log.Error("mail summary: delivery failed", "items", total, "error", err)
		return
	}
	if err := b.store.MarkMailReported(ctx, maxID, now); err != nil {
		b.log.Error("mail summary: mark items reported", "error", err)
	}
	if err := b.store.PruneMailLog(ctx, now.Add(-keepRecords)); err != nil {
		b.log.Warn("mail summary: prune mail log", "error", err)
	}
	b.log.Info("mail summary sent", "items", total)
}

var sections = []struct {
	title string
	has   func(domain.MailRecord) bool
}{
	{"Over the daily mail budget", func(m domain.MailRecord) bool { return m.Outcome == domain.MailFolded }},
	{"Issues that get no mail of their own", func(m domain.MailRecord) bool {
		return m.Outcome == domain.MailSummaryOnly && m.Path != domain.MailSilence
	}},
	{"Quiet projects (info)", func(m domain.MailRecord) bool {
		return m.Outcome == domain.MailSummaryOnly && m.Path == domain.MailSilence
	}},
}

func (b *Budget) render(origin string, items []domain.MailRecord, total int) (subject, plain, body string) {
	subject = fmt.Sprintf("BugBarn daily summary: %d items", total)
	if origin != "" {
		subject = fmt.Sprintf("BugBarn [%s] daily summary: %d items", origin, total)
	}
	var p, h strings.Builder
	h.WriteString("<!DOCTYPE html><html><body style=\"font-family:sans-serif;max-width:640px;margin:0 auto;padding:24px\">")
	for _, s := range sections {
		var lines []domain.MailRecord
		for _, m := range items {
			if s.has(m) {
				lines = append(lines, m)
			}
		}
		if len(lines) == 0 {
			continue
		}
		fmt.Fprintf(&p, "%s (%d)\n", s.title, len(lines))
		fmt.Fprintf(&h, "<h3>%s (%d)</h3><ul>", html.EscapeString(s.title), len(lines))
		for _, m := range lines {
			label := strings.Join(nonEmpty(m.Project, m.Severity), " ")
			when := m.At.In(b.loc).Format("02-01 15:04")
			fmt.Fprintf(&p, "- %s [%s] %s %s\n", when, label, m.Title, m.URL)
			title := html.EscapeString(m.Title)
			if m.URL != "" {
				title = fmt.Sprintf(`<a href="%s">%s</a>`, html.EscapeString(m.URL), title)
			}
			fmt.Fprintf(&h, "<li>%s [%s] %s</li>", when, html.EscapeString(label), title)
		}
		p.WriteString("\n")
		h.WriteString("</ul>")
	}
	if more := total - len(items); more > 0 {
		fmt.Fprintf(&p, "and %d more\n", more)
		fmt.Fprintf(&h, "<p>and %d more</p>", more)
	}
	h.WriteString("</body></html>")
	return subject, p.String(), h.String()
}

func nonEmpty(values ...string) []string {
	var out []string
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}
	return out
}
