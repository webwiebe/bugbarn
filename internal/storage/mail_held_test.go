package storage

import (
	"context"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

func TestHeldAndIssueMail(t *testing.T) {
	t.Parallel()
	s := openTestStore(t).Domains().Settings
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	for _, m := range []domain.MailRecord{
		{At: now, Path: domain.MailAdminIssue, Outcome: domain.MailSent, Project: "a", Kind: domain.MailKindNew},
		{At: now, Path: domain.MailRule, Outcome: domain.MailSent, Project: "a", Kind: domain.MailKindNew},
		{At: now, Path: domain.MailSilence, Outcome: domain.MailSent, Project: "a"},
		{At: now, Path: domain.MailAdminIssue, Outcome: domain.MailOverBudget, Project: "a", Kind: domain.MailKindNew},
		{At: now, Path: domain.MailAdminIssue, Outcome: domain.MailOverBudget, Project: "b"},
		{At: now, Path: domain.MailWeeklyDigest, Outcome: domain.MailOverBudget},
	} {
		if err := s.RecordMail(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	from, to := now.Add(-time.Hour), now.Add(time.Hour)

	sent, err := s.SentIssueMailSince(ctx, from)
	if err != nil || len(sent) != 1 || sent[domain.ProjectMail{Project: "a", Kind: domain.MailKindNew}] != 2 {
		t.Fatalf("issue mail = %v, %v", sent, err)
	}
	held, err := s.UnreportedHeldMail(ctx, from, to)
	if err != nil || len(held) != 2 || held["a"] != 1 || held["b"] != 1 {
		t.Fatalf("held = %v, %v", held, err)
	}
	if err := s.MarkHeldMailReported(ctx, from, to, now); err != nil {
		t.Fatal(err)
	}
	if held, err = s.UnreportedHeldMail(ctx, from, to); err != nil || len(held) != 0 {
		t.Fatalf("after mark = %v, %v", held, err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.SentIssueMailSince(canceled, from); err == nil {
		t.Fatal("want an error on a canceled context")
	}
	if _, err := s.UnreportedHeldMail(canceled, from, to); err == nil {
		t.Fatal("want an error on a canceled context")
	}
}
