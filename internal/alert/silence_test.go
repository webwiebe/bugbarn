package alert

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

type captureBudget struct {
	sent, queued []domain.MailRecord
	sendErr      error
}

func (c *captureBudget) Send(ctx context.Context, rec domain.MailRecord, send func(context.Context) error) error {
	if c.sendErr != nil {
		return c.sendErr
	}
	c.sent = append(c.sent, rec)
	return send(ctx)
}

func (c *captureBudget) Queue(_ context.Context, rec domain.MailRecord) {
	c.queued = append(c.queued, rec)
}

func TestSilenceNotifier_QueuesAnInfoLineAndSendsNothing(t *testing.T) {
	t.Parallel()

	budget := &captureBudget{}
	if err := NewSilenceNotifier(budget).NotifySilent(context.Background(), "demo", 7*24*time.Hour); err != nil {
		t.Fatal(err)
	}

	if len(budget.sent) != 0 || len(budget.queued) != 1 {
		t.Fatalf("sent %v, queued %v", budget.sent, budget.queued)
	}
	got := budget.queued[0]
	if got.Path != domain.MailSilence || got.Severity != "info" || got.Project != "demo" || !strings.Contains(got.Title, "7 days") {
		t.Errorf("unexpected record %+v", got)
	}
}
