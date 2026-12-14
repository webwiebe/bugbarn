package main

import (
	"testing"

	"github.com/wiebe-xyz/bugbarn/internal/config"
	"github.com/wiebe-xyz/bugbarn/internal/mail"
)

// The stopped-sender mail goes out from production only. The environment name is
// matched like Config.IsProduction does, without regard to case, so an instance
// started with BUGBARN_ENVIRONMENT=Production still mails its owner.
func TestStoppedSenderNotifierIsProductionOnly(t *testing.T) {
	for _, tc := range []struct {
		environment string
		want        bool
	}{
		{"production", true},
		{"Production", true},
		{"PRODUCTION", true},
		{"staging", false},
		{"testing", false},
		{"", false},
	} {
		cfg := config.Config{Environment: tc.environment, AdminAlertEmail: "owner@example.test"}
		cfg.Digest.Mail = mail.Config{Enabled: true, Host: "smtp.example.test"}
		got := stoppedSenderNotifier(cfg, nil) != nil
		if got != tc.want {
			t.Errorf("environment %q: notifier present = %v, want %v", tc.environment, got, tc.want)
		}
	}
}
