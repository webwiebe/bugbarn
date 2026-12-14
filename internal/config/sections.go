package config

import (
	"os"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/sqlitedb"
)

// The types in this file are the sections of Config. Each has its own read
// function, so a setting is read next to the others it belongs with, the way
// parseDigestConfig, parseTelemetryConfig and parseCompactConfig read theirs.

// Logins is the admin login and the optional smoke login.
type Logins struct {
	AdminUsername       string
	AdminPassword       string
	AdminPasswordBcrypt string
	// SmokeUsername and SmokePasswordHash configure the optional second login
	// used by the post-deploy browser smoke. Both empty means disabled.
	SmokeUsername     string
	SmokePasswordHash string
}

func readLogins() Logins {
	return Logins{
		AdminUsername:       os.Getenv("BUGBARN_ADMIN_USERNAME"),
		AdminPassword:       os.Getenv("BUGBARN_ADMIN_PASSWORD"),
		AdminPasswordBcrypt: os.Getenv("BUGBARN_ADMIN_PASSWORD_BCRYPT"),
		SmokeUsername:       os.Getenv("BUGBARN_SMOKE_USERNAME"),
		SmokePasswordHash:   os.Getenv("BUGBARN_SMOKE_PASSWORD_HASH"),
	}
}

// OIDC configures OIDC login. When Issuer, ClientID, ClientSecret and
// RedirectURL are all set, OIDC login is offered alongside local auth.
type OIDC struct {
	Issuer       string // BUGBARN_OIDC_ISSUER
	ClientID     string // BUGBARN_OIDC_CLIENT_ID
	ClientSecret string // BUGBARN_OIDC_CLIENT_SECRET
	RedirectURL  string // BUGBARN_OIDC_REDIRECT_URL
	// RefreshGrace is BUGBARN_OIDC_REFRESH_GRACE_SECONDS: the bounded grace for
	// transient refresh failures (default 1h).
	RefreshGrace time.Duration
	// OrganizationID is BUGBARN_OIDC_ORGANIZATION_ID, the only IAMBarn
	// organization that may sign in. Unset refuses every OIDC sign-in.
	OrganizationID string
}

func readOIDC() OIDC {
	return OIDC{
		Issuer:         os.Getenv("BUGBARN_OIDC_ISSUER"),
		ClientID:       os.Getenv("BUGBARN_OIDC_CLIENT_ID"),
		ClientSecret:   os.Getenv("BUGBARN_OIDC_CLIENT_SECRET"),
		RedirectURL:    os.Getenv("BUGBARN_OIDC_REDIRECT_URL"),
		RefreshGrace:   envDurationSeconds("BUGBARN_OIDC_REFRESH_GRACE_SECONDS", time.Hour),
		OrganizationID: os.Getenv("BUGBARN_OIDC_ORGANIZATION_ID"),
	}
}

// WAL configures the writer's WAL checkpoint loop.
type WAL struct {
	// CheckpointInterval is BUGBARN_WAL_CHECKPOINT_INTERVAL_SECONDS: how often
	// the writer checkpoints the WAL. Nothing else checkpoints
	// (wal_autocheckpoint is 0), so this is the only thing bounding WAL growth.
	// Exposed as an env knob so it can be tuned during an incident without a
	// rebuild.
	CheckpointInterval time.Duration
	// TruncateEvery is BUGBARN_WAL_TRUNCATE_EVERY: every Nth checkpoint tick is
	// a TRUNCATE, the rest PASSIVE. Default 10; 1 restores TRUNCATE on every
	// tick (the behavior before bugbarn#236).
	TruncateEvery int
	// TruncateBusyTimeout is BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS: how long one
	// TRUNCATE attempt waits for reader snapshots while holding the write
	// connection. Default 1000; 10000 restores the old wait.
	TruncateBusyTimeout time.Duration
	// WarnBytes is BUGBARN_WAL_WARN_BYTES: a WAL file larger than this after a
	// checkpoint tick is logged at Error, so it files an issue in BugBarn
	// itself. Default 256 MiB, below the 377MB WAL of the 2026-07-16 incident.
	WarnBytes int64
}

func readWAL() WAL {
	// The WAL defaults belong to sqlitedb; read them there so a change is made once.
	policy := sqlitedb.DefaultCheckpointPolicy()
	busyMS := policy.TruncateBusyTimeout.Milliseconds()
	return WAL{
		CheckpointInterval:  envDurationSeconds("BUGBARN_WAL_CHECKPOINT_INTERVAL_SECONDS", sqlitedb.DefaultCheckpointInterval),
		TruncateEvery:       envIntPositive("BUGBARN_WAL_TRUNCATE_EVERY", policy.TruncateEvery),
		TruncateBusyTimeout: time.Duration(envInt64Positive("BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS", busyMS)) * time.Millisecond,
		WarnBytes:           envInt64Positive("BUGBARN_WAL_WARN_BYTES", sqlitedb.DefaultWALWarnBytes),
	}
}

// SelfReport points BugBarn's own error reporting at an ingest endpoint.
type SelfReport struct {
	Endpoint string // BUGBARN_SELF_ENDPOINT
	APIKey   string // BUGBARN_SELF_API_KEY
	Project  string // BUGBARN_SELF_PROJECT
}

func readSelfReport() SelfReport {
	return SelfReport{
		Endpoint: os.Getenv("BUGBARN_SELF_ENDPOINT"),
		APIKey:   os.Getenv("BUGBARN_SELF_API_KEY"),
		Project:  os.Getenv("BUGBARN_SELF_PROJECT"),
	}
}

// FunnelBarn configures the product analytics events BugBarn sends about itself.
type FunnelBarn struct {
	Endpoint string // BUGBARN_FUNNELBARN_ENDPOINT
	APIKey   string // BUGBARN_FUNNELBARN_API_KEY
}

func readFunnelBarn() FunnelBarn {
	return FunnelBarn{
		Endpoint: os.Getenv("BUGBARN_FUNNELBARN_ENDPOINT"),
		APIKey:   os.Getenv("BUGBARN_FUNNELBARN_API_KEY"),
	}
}

// FrontendTraces configures the relay of browser spans to SpanBarn and the
// link from the log explorer to its UI.
type FrontendTraces struct {
	URL string // BUGBARN_FRONTEND_TRACES_URL: SpanBarn base URL the browser spans are relayed to
	Key string // BUGBARN_FRONTEND_TRACES_API_KEY: project-scoped SpanBarn key, held server-side
	// SpanBarnUIURL is BUGBARN_SPANBARN_UI_URL: the public SpanBarn URL the log
	// explorer links trace ids to (empty: no link).
	SpanBarnUIURL string
}

func readFrontendTraces() FrontendTraces {
	return FrontendTraces{
		URL:           os.Getenv("BUGBARN_FRONTEND_TRACES_URL"),
		Key:           os.Getenv("BUGBARN_FRONTEND_TRACES_API_KEY"),
		SpanBarnUIURL: os.Getenv("BUGBARN_SPANBARN_UI_URL"),
	}
}

// IngestHealth configures the ingest-health monitor. The alert channels exist
// because the normal path (self-report to our own ingest endpoint) cannot
// deliver an alert about ingest being broken: it queues behind the very backlog
// it is reporting.
type IngestHealth struct {
	// AlertWebhookURL is BUGBARN_INGEST_ALERT_WEBHOOK_URL. Optional.
	AlertWebhookURL string
	// AlertEmail is BUGBARN_INGEST_ALERT_EMAIL. Optional; it falls back to
	// Config.AdminAlertEmail (applyDerivedDefaults).
	AlertEmail string
	// StaleAfter is BUGBARN_INGEST_STALE_AFTER_SECONDS: how long the most recent
	// persisted event may age before a backed-up queue is treated as a stall.
	// Zero (unset) uses the monitor default (30m). Raise it on an idle instance
	// with no write queue whose normal quiet periods exceed the default.
	StaleAfter time.Duration
	// WriterSpoolDir is BUGBARN_WRITER_SPOOL_DIR: where a reader finds the
	// writer's spool on the shared volume, read-only, so its monitor can see
	// whether the writer's spool worker is advancing. Unset on a reader skips
	// that check; the writer and the monolith use Config.SpoolDir.
	WriterSpoolDir string
}

func readIngestHealth() IngestHealth {
	return IngestHealth{
		AlertWebhookURL: os.Getenv("BUGBARN_INGEST_ALERT_WEBHOOK_URL"),
		AlertEmail:      os.Getenv("BUGBARN_INGEST_ALERT_EMAIL"),
		// 0 (unset) lets the monitor apply its 30m default.
		StaleAfter:     envDurationSeconds("BUGBARN_INGEST_STALE_AFTER_SECONDS", 0),
		WriterSpoolDir: os.Getenv("BUGBARN_WRITER_SPOOL_DIR"),
	}
}

// Silence configures the rules that alert when a project that reported errors
// goes quiet.
type Silence struct {
	// Rules is BUGBARN_SILENCE_RULES: "dry-run" (default) logs what the revised
	// silence rules would fire and files nothing; "file" also files one issue
	// per silent project and rule; "off" disables them.
	Rules string
	// Project is BUGBARN_SILENCE_PROJECT: the slug of the project that silence
	// issues are filed into in file mode. Default "infra".
	Project string
}

func readSilence() Silence {
	return Silence{
		Rules:   os.Getenv("BUGBARN_SILENCE_RULES"),
		Project: getenv("BUGBARN_SILENCE_PROJECT", "infra"),
	}
}
