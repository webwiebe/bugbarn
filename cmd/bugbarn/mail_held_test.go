package main

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync"
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/mail"
	"github.com/wiebe-xyz/bugbarn/internal/storage"
)

// The morning summary of held-back mails goes out from production only.
func TestHeldSummaryIsProductionOnly(t *testing.T) {
	t.Parallel()
	store, err := storage.Open(filepath.Join(t.TempDir(), "bugbarn.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	for _, env := range []string{"production", "staging"} {
		cfg := config.Config{Environment: env, AdminAlertEmail: "owner@example.test"}
		// Nothing listens on port 1, so a send fails without leaving the machine.
		cfg.Digest.Mail = mail.Config{Enabled: true, Host: "127.0.0.1", Port: 1, From: "bugbarn@example.test"}
		send := heldSummarySender(cfg)
		if (send != nil) != (env == "production") {
			t.Fatalf("%s: sender present = %v", env, send != nil)
		}
		if send != nil {
			if err := send(context.Background(), "subject", "text"); err == nil {
				t.Fatal("a send to a closed port must fail")
			}
			// With nothing held there is nothing to send.
			reportHeldMail(context.Background(), newMailBudget(cfg, store, log), send, log)
		}
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		startHeldMailReport(ctx, cfg, newMailBudget(cfg, store, log), &wg, log)
		cancel()
		wg.Wait()
	}
}
