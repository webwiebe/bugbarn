package main

import (
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/mailbudget"
)

// The mail budget joins the digest configuration as a value. The loaded
// configuration stays as it was, so a later phase cannot depend on an earlier
// phase having written into it.
func TestDigestConfigAttachesTheBudgetWithoutChangingTheConfig(t *testing.T) {
	var cfg config.Config
	cfg.Digest.Day = 3
	budget := &mailbudget.Budget{}

	got := digestConfig(cfg, budget)

	if got.MailBudget != budget {
		t.Errorf("digest budget = %v, want the one passed in", got.MailBudget)
	}
	if got.Day != 3 {
		t.Errorf("digest day = %d, want 3 carried over", got.Day)
	}
	if cfg.Digest.MailBudget != nil {
		t.Errorf("config was written to: budget %v", cfg.Digest.MailBudget)
	}
}
