package alert

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/domain"
)

type captureBudget struct {
	sent    []domain.MailRecord
	sendErr error
}

func (c *captureBudget) Send(ctx context.Context, rec domain.MailRecord, send func(context.Context) error) error {
	if c.sendErr != nil {
		return c.sendErr
	}
	c.sent = append(c.sent, rec)
	return send(ctx)
}

func TestSilenceNotifier_MailsThroughTheBudget(t *testing.T) {
	t.Parallel()

	budget := &captureBudget{}
	var subject, text string
	send := func(_ context.Context, s, plain, _ string) error {
		subject, text = s, plain
		return nil
	}
	n := NewSilenceNotifier(budget, "http://example.com", send)
	if err := n.NotifyStopped(context.Background(), "demo", 9*time.Hour); err != nil {
		t.Fatal(err)
	}

	if len(budget.sent) != 1 || budget.sent[0].Path != domain.MailSilence || budget.sent[0].Project != "demo" {
		t.Fatalf("sent = %+v", budget.sent)
	}
	if !strings.Contains(subject, "demo stopped sending") || !strings.Contains(text, "9 hours") {
		t.Errorf("subject %q, text %q", subject, text)
	}
}
