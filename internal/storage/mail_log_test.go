package storage

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func TestMailLog(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	s := store.Domains().Settings
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

	for _, m := range []domain.MailRecord{
		{At: now.Add(-48 * time.Hour), Path: domain.MailRule, Outcome: domain.MailSent},
		{At: now, Path: domain.MailRule, Outcome: domain.MailSent},
		{At: now, Path: domain.MailRule, Outcome: domain.MailSent},
		{At: now, Path: domain.MailAdminIssue, Outcome: domain.MailFolded, Project: "a", Title: "one", URL: "u", Severity: "error"},
		{At: now, Path: domain.MailSilence, Outcome: domain.MailSummaryOnly, Project: "b", Title: "two"},
	} {
		if err := s.RecordMail(ctx, m); err != nil {
			t.Fatal(err)
		}
	}

	sent, err := s.SentMailSince(ctx, now.Add(-time.Hour))
	if err != nil || len(sent) != 1 || sent[domain.MailRule] != 2 {
		t.Fatalf("sent = %v, %v", sent, err)
	}

	items, total, maxID, err := s.UnreportedMail(ctx, 1)
	if err != nil || total != 2 || len(items) != 1 {
		t.Fatalf("items = %+v, total %d, %v", items, total, err)
	}
	if got := items[0]; got.Title != "one" || got.Project != "a" || got.URL != "u" || got.Severity != "error" || !got.At.Equal(now) {
		t.Fatalf("item = %+v", got)
	}
	if err := s.MarkMailReported(ctx, maxID, now); err != nil {
		t.Fatal(err)
	}
	if _, total, _, err = s.UnreportedMail(ctx, 10); err != nil || total != 0 {
		t.Fatalf("total after mark = %d, %v", total, err)
	}

	if err := s.PruneMailLog(ctx, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if sent, err = s.SentMailSince(ctx, now.Add(-72*time.Hour)); err != nil || sent[domain.MailRule] != 2 {
		t.Fatalf("after prune = %v, %v", sent, err)
	}
}

func TestSilenceAlerted(t *testing.T) {
	t.Parallel()
	store := openTestStore(t)
	p := store.Domains().Projects
	ctx := context.Background()
	id := store.defaultProjectID

	for range 2 { // recording twice is harmless
		if err := p.SetSilenceAlerted(ctx, id, true); err != nil {
			t.Fatal(err)
		}
	}
	got, err := p.SilenceAlerted(ctx)
	if err != nil || len(got) != 1 || !got[id] {
		t.Fatalf("alerted = %v, %v", got, err)
	}
	if err := p.SetSilenceAlerted(ctx, id, false); err != nil {
		t.Fatal(err)
	}
	if got, err = p.SilenceAlerted(ctx); err != nil || len(got) != 0 {
		t.Fatalf("after clear = %v, %v", got, err)
	}
}
