package config

import (
	"strings"
	"testing"
	"time"
)

func TestEnvIntInRange(t *testing.T) {
	cases := []struct {
		name, val        string
		fallback, lo, hi int
		want             int
	}{
		{"unset uses fallback", "", 8, 0, 23, 8},
		{"in range", "5", 8, 0, 23, 5},
		{"below range rejected", "-1", 0, 0, 6, 0},
		{"above range rejected", "7", 0, 0, 6, 0},
		{"non-numeric rejected", "x", 8, 0, 23, 8},
		{"boundary low", "0", 8, 0, 23, 0},
		{"boundary high", "23", 8, 0, 23, 23},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.val != "" {
				t.Setenv("TEST_RANGE", c.val)
			}
			if got := envIntInRange("TEST_RANGE", c.fallback, c.lo, c.hi); got != c.want {
				t.Errorf("envIntInRange(%q)=%d want %d", c.val, got, c.want)
			}
		})
	}
}

func TestEnvInt64Positive(t *testing.T) {
	t.Run("unset", func(t *testing.T) {
		if got := envInt64Positive("TEST_I64", 1<<20); got != 1<<20 {
			t.Errorf("got %d", got)
		}
	})
	t.Run("zero rejected", func(t *testing.T) {
		t.Setenv("TEST_I64", "0")
		if got := envInt64Positive("TEST_I64", 42); got != 42 {
			t.Errorf("zero should be rejected, got %d", got)
		}
	})
	t.Run("positive accepted", func(t *testing.T) {
		t.Setenv("TEST_I64", "4096")
		if got := envInt64Positive("TEST_I64", 42); got != 4096 {
			t.Errorf("got %d", got)
		}
	})
}

func TestEnvDurationSeconds(t *testing.T) {
	t.Run("fallback", func(t *testing.T) {
		if got := envDurationSeconds("TEST_TTL", 12*time.Hour); got != 12*time.Hour {
			t.Errorf("got %v", got)
		}
	})
	t.Run("seconds", func(t *testing.T) {
		t.Setenv("TEST_TTL", "90")
		if got := envDurationSeconds("TEST_TTL", 12*time.Hour); got != 90*time.Second {
			t.Errorf("got %v", got)
		}
	})
}

func TestParseTrustedProxies(t *testing.T) {
	got := parseTrustedProxies("10.0.0.0/8, 192.168.1.1 , , bogus")
	if len(got) != 2 {
		t.Fatalf("expected 2 valid CIDRs, got %d: %v", len(got), got)
	}
	if got[1].String() != "192.168.1.1/32" {
		t.Errorf("bare IP should become /32, got %s", got[1].String())
	}
}

func TestLoadDefaults(t *testing.T) {
	// Isolate from any inherited BUGBARN_* env by clearing the ones we assert on.
	for _, k := range []string{"BUGBARN_MODE", "BUGBARN_MAX_BODY_BYTES", "BUGBARN_ANALYTICS_RETENTION_DAYS", "BUGBARN_SESSION_TTL_SECONDS"} {
		t.Setenv(k, "")
	}
	cfg := load(t)
	if cfg.MaxBodyBytes != 1<<20 {
		t.Errorf("MaxBodyBytes default = %d", cfg.MaxBodyBytes)
	}
	// The TTL is the ABSOLUTE session cap since sessions became token-bound;
	// day-to-day validity tracks the short-lived IdP access token instead.
	if cfg.SessionTTL != 12*time.Hour {
		t.Errorf("SessionTTL default = %v", cfg.SessionTTL)
	}
	if cfg.OIDC.RefreshGrace != time.Hour {
		t.Errorf("OIDCRefreshGrace default = %v", cfg.OIDC.RefreshGrace)
	}
	if cfg.AnalyticsRetentionDays != 90 {
		t.Errorf("AnalyticsRetentionDays default = %d", cfg.AnalyticsRetentionDays)
	}
	if cfg.Digest.Mail.Port != 587 {
		t.Errorf("SMTP port default = %d", cfg.Digest.Mail.Port)
	}
}

// The checkpoint knobs let production restore the pre-bugbarn#236 behavior
// (TRUNCATE every tick, 10s wait) without a rebuild.
func TestLoadWALTruncateKnobs(t *testing.T) {
	t.Setenv("BUGBARN_WAL_TRUNCATE_EVERY", "")
	t.Setenv("BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS", "")
	cfg := load(t)
	if cfg.WAL.TruncateEvery != 10 || cfg.WAL.TruncateBusyTimeout != time.Second {
		t.Errorf("defaults = every %d, wait %v; want 10 and 1s", cfg.WAL.TruncateEvery, cfg.WAL.TruncateBusyTimeout)
	}

	if cfg.WAL.WarnBytes != 256<<20 {
		t.Errorf("WALWarnBytes default = %d, want 256 MiB", cfg.WAL.WarnBytes)
	}
	t.Setenv("BUGBARN_WAL_WARN_BYTES", "1048576")
	if got := load(t).WAL.WarnBytes; got != 1<<20 {
		t.Errorf("WALWarnBytes override = %d", got)
	}

	t.Setenv("BUGBARN_WAL_TRUNCATE_EVERY", "1")
	t.Setenv("BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS", "10000")
	cfg = load(t)
	if cfg.WAL.TruncateEvery != 1 || cfg.WAL.TruncateBusyTimeout != 10*time.Second {
		t.Errorf("legacy values = every %d, wait %v; want 1 and 10s", cfg.WAL.TruncateEvery, cfg.WAL.TruncateBusyTimeout)
	}

	t.Setenv("BUGBARN_WAL_TRUNCATE_EVERY", "0")
	t.Setenv("BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS", "-5")
	cfg = load(t)
	if cfg.WAL.TruncateEvery != 10 || cfg.WAL.TruncateBusyTimeout != time.Second {
		t.Errorf("invalid values should fall back to defaults, got every %d, wait %v", cfg.WAL.TruncateEvery, cfg.WAL.TruncateBusyTimeout)
	}
}

func TestDefaultFromName(t *testing.T) {
	cases := map[string]string{
		"":           "BugBarn",
		"production": "BugBarn",
		"Production": "BugBarn",
		"prod":       "BugBarn",
		"staging":    "BugBarn (staging)",
		"testing":    "BugBarn (testing)",
	}
	for env, want := range cases {
		if got := defaultFromName(env); got != want {
			t.Errorf("defaultFromName(%q) = %q want %q", env, got, want)
		}
	}
}

func TestMailIdentityFromEnv(t *testing.T) {
	t.Run("name derives from the environment", func(t *testing.T) {
		t.Setenv("BUGBARN_ENVIRONMENT", "staging")
		t.Setenv("SMTP_FROM_NAME", "")
		t.Setenv("SMTP_REPLY_TO", "ops@example.com")
		cfg := load(t)
		if cfg.Digest.Mail.FromName != "BugBarn (staging)" {
			t.Errorf("FromName = %q", cfg.Digest.Mail.FromName)
		}
		if cfg.Digest.Mail.ReplyTo != "ops@example.com" {
			t.Errorf("ReplyTo = %q", cfg.Digest.Mail.ReplyTo)
		}
	})
	t.Run("SMTP_FROM_NAME overrides the derived name", func(t *testing.T) {
		t.Setenv("BUGBARN_ENVIRONMENT", "staging")
		t.Setenv("SMTP_FROM_NAME", "Custom Sender")
		cfg := load(t)
		if cfg.Digest.Mail.FromName != "Custom Sender" {
			t.Errorf("FromName = %q", cfg.Digest.Mail.FromName)
		}
	})
}

func TestEnvironmentAndIsProduction(t *testing.T) {
	t.Run("BUGBARN_ENVIRONMENT wins over BUGBARN_ENV", func(t *testing.T) {
		t.Setenv("BUGBARN_ENV", "staging")
		t.Setenv("BUGBARN_ENVIRONMENT", "production")
		cfg := load(t)
		if cfg.Environment != "production" || !cfg.IsProduction() {
			t.Errorf("Environment = %q IsProduction = %v", cfg.Environment, cfg.IsProduction())
		}
	})
	t.Run("falls back to BUGBARN_ENV", func(t *testing.T) {
		t.Setenv("BUGBARN_ENVIRONMENT", "")
		t.Setenv("BUGBARN_ENV", "testing")
		cfg := load(t)
		if cfg.Environment != "testing" || cfg.IsProduction() {
			t.Errorf("Environment = %q IsProduction = %v", cfg.Environment, cfg.IsProduction())
		}
	})
	t.Run("case-insensitive production", func(t *testing.T) {
		if !(Config{Environment: "Production"}).IsProduction() {
			t.Error("IsProduction should be case-insensitive")
		}
	})
}

func TestLoadBrandTraceSiteKey(t *testing.T) {
	t.Setenv("BUGBARN_BRANDTRACE_SITE_KEY", "")
	if got := load(t).BrandTraceSiteKey; got != "" {
		t.Errorf("BrandTraceSiteKey default = %q, want empty", got)
	}
	t.Setenv("BUGBARN_BRANDTRACE_SITE_KEY", "bt-site")
	if got := load(t).BrandTraceSiteKey; got != "bt-site" {
		t.Errorf("BrandTraceSiteKey = %q, want the env value", got)
	}
}

// load is Load for tests whose environment is valid.
func load(t *testing.T) Config {
	t.Helper()
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	return cfg
}

// AdminAlertEmail defaults to the digest recipient, and IngestAlertEmail to the
// admin recipient, in that order: a digest recipient alone reaches both.
func TestDerivedAlertEmails(t *testing.T) {
	cases := []struct {
		name                    string
		digestTo, admin, ingest string
		wantAdmin, wantIngest   string
	}{
		{"digest recipient reaches both", "digest@example.com", "", "", "digest@example.com", "digest@example.com"},
		{"admin overrides the digest recipient", "digest@example.com", "admin@example.com", "", "admin@example.com", "admin@example.com"},
		{"ingest keeps its own recipient", "digest@example.com", "admin@example.com", "ingest@example.com", "admin@example.com", "ingest@example.com"},
		{"nothing set", "", "", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BUGBARN_DIGEST_TO", tc.digestTo)
			t.Setenv("BUGBARN_ADMIN_ALERT_EMAIL", tc.admin)
			t.Setenv("BUGBARN_INGEST_ALERT_EMAIL", tc.ingest)
			cfg := load(t)
			if cfg.AdminAlertEmail != tc.wantAdmin || cfg.IngestHealth.AlertEmail != tc.wantIngest {
				t.Errorf("admin = %q, ingest = %q; want %q, %q",
					cfg.AdminAlertEmail, cfg.IngestHealth.AlertEmail, tc.wantAdmin, tc.wantIngest)
			}
		})
	}
}

// readConfig leaves a derived setting as set; only applyDerivedDefaults fills it.
func TestReadConfigLeavesDerivedSettingsUnset(t *testing.T) {
	t.Setenv("BUGBARN_DIGEST_TO", "digest@example.com")
	t.Setenv("BUGBARN_ADMIN_ALERT_EMAIL", "")
	t.Setenv("BUGBARN_INGEST_ALERT_EMAIL", "")
	cfg := readConfig()
	if cfg.AdminAlertEmail != "" || cfg.IngestHealth.AlertEmail != "" {
		t.Fatalf("readConfig derived admin = %q, ingest = %q", cfg.AdminAlertEmail, cfg.IngestHealth.AlertEmail)
	}
	cfg.applyDerivedDefaults()
	if cfg.AdminAlertEmail != "digest@example.com" || cfg.IngestHealth.AlertEmail != "digest@example.com" {
		t.Fatalf("applyDerivedDefaults admin = %q, ingest = %q", cfg.AdminAlertEmail, cfg.IngestHealth.AlertEmail)
	}
}

func TestLoadRejectsAnInvalidMode(t *testing.T) {
	cases := []struct {
		name, mode, writerURL string
		wantErr               string
	}{
		{"unknown mode", "sideways", "", `invalid BUGBARN_MODE "sideways"`},
		{"reader without a writer", "reader", "", "BUGBARN_WRITER_URL is required"},
		{"reader with a writer", "reader", "http://writer:8080", ""},
		{"writer", "writer", "", ""},
		{"single process", "", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("BUGBARN_MODE", tc.mode)
			t.Setenv("BUGBARN_WRITER_URL", tc.writerURL)
			_, err := Load()
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("Load: %v", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("Load error = %v, want it to contain %q", err, tc.wantErr)
			}
		})
	}
}
