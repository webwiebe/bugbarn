package config

import (
	"bufio"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wiebe-xyz/bugbarn/internal/digest"
	"github.com/wiebe-xyz/bugbarn/internal/mail"
	"github.com/wiebe-xyz/bugbarn/internal/retention"
	"github.com/wiebe-xyz/bugbarn/internal/sqlitedb"
)

// Config holds all runtime configuration for the BugBarn server.
type Config struct {
	Addr                string
	APIKey              string
	APIKeySHA256        string
	AdminUsername       string
	AdminPassword       string
	AdminPasswordBcrypt string
	// SmokeUsername and SmokePasswordHash configure the optional second login
	// used by the post-deploy browser smoke. Both empty means disabled.
	SmokeUsername     string
	SmokePasswordHash string
	SessionSecret     string
	SessionTTL        time.Duration
	AllowedOrigins    []string
	TrustedProxies    []*net.IPNet
	SpoolDir          string
	DBPath            string
	MaxBodyBytes      int64
	MaxSpoolBytes     int64
	MaxSourceMapBytes int64
	PublicURL         string
	// Environment is BUGBARN_ENVIRONMENT (falls back to BUGBARN_ENV):
	// production/staging/testing. Drives fail-closed defaults and labels
	// outgoing alert emails.
	Environment     string
	AdminAlertEmail string // BUGBARN_ADMIN_ALERT_EMAIL; per new issue/regression; defaults to BUGBARN_DIGEST_TO
	MailDailyLimit  int    // BUGBARN_MAIL_DAILY_LIMIT; mails per Amsterdam day across every path
	// IngestAlertWebhookURL and IngestAlertEmail are the out-of-band channels
	// for ingest-health alerts. They exist because the normal path (self-report
	// to our own ingest endpoint) cannot deliver an alert about ingest being
	// broken — it queues behind the very backlog it is reporting. Both are
	// optional; the email falls back to AdminAlertEmail.
	IngestAlertWebhookURL string // BUGBARN_INGEST_ALERT_WEBHOOK_URL
	IngestAlertEmail      string // BUGBARN_INGEST_ALERT_EMAIL; defaults to BUGBARN_ADMIN_ALERT_EMAIL
	// IngestStaleAfter is BUGBARN_INGEST_STALE_AFTER_SECONDS — how long the most
	// recent persisted event may age before a backed-up queue is treated as a
	// stall. Zero (unset) uses the monitor default (30m). Raise it on an idle
	// instance with no write queue whose normal quiet periods exceed the default.
	IngestStaleAfter       time.Duration
	SelfEndpoint           string
	SelfAPIKey             string
	SelfProject            string
	Digest                 digest.Config
	AnalyticsRetentionDays int
	// EventRetentionDays is BUGBARN_EVENT_RETENTION_DAYS — how long individual
	// event rows are kept before the retention sweep expires them. Issues (and
	// their lifetime event counts) are never expired; only the per-event
	// payloads are. Events were unbounded before this existed, which is what
	// grew the production database past 3M rows.
	EventRetentionDays int
	// SilenceRules is BUGBARN_SILENCE_RULES: "dry-run" (default) logs what the
	// revised silence rules would fire and files nothing; "file" also files one
	// issue per silent project and rule; "off" disables them.
	SilenceRules string
	// SilenceProject is BUGBARN_SILENCE_PROJECT: the slug of the project that
	// silence issues are filed into in file mode. Default "infra".
	SilenceProject string
	// EventSampleAfter is BUGBARN_EVENT_SAMPLE_AFTER — how many events an issue
	// stores before it starts being sampled. Past it the write path keeps one
	// event in K, K climbing a decade at a time, and records K on the row so
	// counts still report real volume. 0 disables sampling; a project can opt
	// out (or back in) on its own. It exists because one fingerprint reached
	// 1.8M events in production and nothing bounded it.
	EventSampleAfter    int
	FunnelBarnEndpoint  string // BUGBARN_FUNNELBARN_ENDPOINT
	BrandTraceSiteKey   string // BUGBARN_BRANDTRACE_SITE_KEY (public, allow-listed per origin)
	FunnelBarnAPIKey    string // BUGBARN_FUNNELBARN_API_KEY
	FrontendTracesURL   string // BUGBARN_FRONTEND_TRACES_URL: SpanBarn base URL the browser spans are relayed to
	SpanBarnUIURL       string // BUGBARN_SPANBARN_UI_URL: public SpanBarn URL the log explorer links trace ids to (empty: no link)
	FrontendTracesKey   string // BUGBARN_FRONTEND_TRACES_API_KEY: project-scoped SpanBarn key, held server-side
	AutoApproveProjects bool   // BUGBARN_AUTO_APPROVE_PROJECTS
	Mode                string // BUGBARN_MODE: "", "writer", or "reader"
	WriterURL           string // BUGBARN_WRITER_URL: writer service URL (required when Mode=="reader")
	// WriterSpoolDir is BUGBARN_WRITER_SPOOL_DIR: where a reader finds the
	// writer's spool on the shared volume, read-only, so its ingest-health
	// monitor can see whether the writer's spool worker is advancing. Unset on
	// a reader skips that check; the writer and the monolith use SpoolDir.
	WriterSpoolDir string
	// WALCheckpointInterval is BUGBARN_WAL_CHECKPOINT_INTERVAL_SECONDS — how
	// often the writer TRUNCATE-checkpoints the WAL. Nothing else checkpoints
	// (wal_autocheckpoint is 0), so this is the only thing bounding WAL growth.
	// Exposed as an env knob so it can be tuned during an incident without a
	// rebuild.
	WALCheckpointInterval time.Duration
	// WALTruncateEvery is BUGBARN_WAL_TRUNCATE_EVERY: every Nth checkpoint tick
	// is a TRUNCATE, the rest PASSIVE. Default 10; 1 restores TRUNCATE on every
	// tick (the behavior before bugbarn#236).
	WALTruncateEvery int
	// WALTruncateBusyTimeout is BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS: how long
	// one TRUNCATE attempt waits for reader snapshots while holding the write
	// connection. Default 1000; 10000 restores the old wait.
	WALTruncateBusyTimeout time.Duration
	// WALWarnBytes is BUGBARN_WAL_WARN_BYTES: a WAL file larger than this after a
	// checkpoint tick is logged at Error, so it files an issue in BugBarn itself.
	// Default 256 MiB, below the 377MB WAL of the 2026-07-16 incident.
	WALWarnBytes int64
	// Compact is the one-time storage compaction at writer start (compact.go).
	Compact       Compact
	RedisQueueURL string // BUGBARN_REDIS_QUEUE_URL: write-queue Redis URL; empty falls back to HTTP forwarding (spec 007)
	// OIDCIssuer is BUGBARN_OIDC_ISSUER — when all four OIDC vars are set,
	// OIDC login is offered alongside local auth.
	OIDCIssuer       string
	OIDCClientID     string        // BUGBARN_OIDC_CLIENT_ID
	OIDCClientSecret string        // BUGBARN_OIDC_CLIENT_SECRET
	OIDCRedirectURL  string        // BUGBARN_OIDC_REDIRECT_URL
	OIDCRefreshGrace time.Duration // BUGBARN_OIDC_REFRESH_GRACE_SECONDS — bounded grace for transient refresh failures (default 1h)
	// OIDCOrganizationID is BUGBARN_OIDC_ORGANIZATION_ID, the only IAMBarn
	// organization that may sign in. Unset refuses every OIDC sign-in.
	OIDCOrganizationID string
	Telemetry          Telemetry
	Cloudflare         Cloudflare
}

// IsProduction reports whether this instance runs in the production tier.
func (c Config) IsProduction() bool {
	return strings.EqualFold(c.Environment, "production")
}

// Load reads configuration from environment variables and config files in
// three steps: readConfig takes every value as set, applyDerivedDefaults fills
// the settings that default to another one, and validate rejects a
// combination the process cannot run with. A validation failure returns the
// error; the caller decides what to do with it.
func Load() (Config, error) {
	loadConfigFiles()
	cfg := readConfig()
	cfg.applyDerivedDefaults()
	if err := cfg.validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// readConfig reads every setting as the environment gives it. A setting that
// defaults to another one stays empty here; applyDerivedDefaults fills it.
func readConfig() Config {

	walPolicy := sqlitedb.DefaultCheckpointPolicy()
	walBusyMS := walPolicy.TruncateBusyTimeout.Milliseconds()
	cfg := Config{
		Addr:           getenv("BUGBARN_ADDR", ":8080"),
		APIKey:         os.Getenv("BUGBARN_API_KEY"),
		APIKeySHA256:   os.Getenv("BUGBARN_API_KEY_SHA256"),
		SessionSecret:  os.Getenv("BUGBARN_SESSION_SECRET"),
		AllowedOrigins: parseCSVEnv("BUGBARN_ALLOWED_ORIGINS"),
		TrustedProxies: parseTrustedProxies(os.Getenv("BUGBARN_TRUSTED_PROXIES")),
		SpoolDir:       getenv("BUGBARN_SPOOL_DIR", ".data/spool"),
		DBPath:         getenv("BUGBARN_DB_PATH", ".data/bugbarn.db"),
		// The WAL defaults belong to sqlitedb; read them there so a change is made once.
		WALCheckpointInterval:  envDurationSeconds("BUGBARN_WAL_CHECKPOINT_INTERVAL_SECONDS", sqlitedb.DefaultCheckpointInterval),
		WALTruncateEvery:       envIntPositive("BUGBARN_WAL_TRUNCATE_EVERY", walPolicy.TruncateEvery),
		WALTruncateBusyTimeout: time.Duration(envInt64Positive("BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS", walBusyMS)) * time.Millisecond,
		WALWarnBytes:           envInt64Positive("BUGBARN_WAL_WARN_BYTES", sqlitedb.DefaultWALWarnBytes),
		MaxBodyBytes:           envInt64Positive("BUGBARN_MAX_BODY_BYTES", 1<<20),
		MaxSpoolBytes:          envInt64Positive("BUGBARN_MAX_SPOOL_BYTES", 0),
		MaxSourceMapBytes:      envInt64Positive("BUGBARN_MAX_SOURCE_MAP_BYTES", 0),
		// The session TTL is the ABSOLUTE session cap — day-to-day validity is
		// bound to the ~15m IdP access token via the refresh flow, so the cap
		// can be a comfortable 12h instead of forcing hourly re-logins.
		SessionTTL:             envDurationSeconds("BUGBARN_SESSION_TTL_SECONDS", 12*time.Hour),
		OIDCRefreshGrace:       envDurationSeconds("BUGBARN_OIDC_REFRESH_GRACE_SECONDS", time.Hour),
		AnalyticsRetentionDays: envIntPositive("BUGBARN_ANALYTICS_RETENTION_DAYS", 90),
		EventRetentionDays:     envIntPositive("BUGBARN_EVENT_RETENTION_DAYS", retention.DefaultRetentionDays),
		// Sampling is on by default: a deployment that configures nothing is
		// still protected from a runaway fingerprint. envIntZeroOK, not
		// envIntPositive, because 0 is a meaningful value here (sampling off)
		// rather than a misconfiguration to ignore.
		EventSampleAfter:    envIntZeroOK("BUGBARN_EVENT_SAMPLE_AFTER", 1000),
		PublicURL:           os.Getenv("BUGBARN_PUBLIC_URL"),
		Environment:         getenv("BUGBARN_ENVIRONMENT", os.Getenv("BUGBARN_ENV")),
		SelfEndpoint:        os.Getenv("BUGBARN_SELF_ENDPOINT"),
		SelfAPIKey:          os.Getenv("BUGBARN_SELF_API_KEY"),
		SelfProject:         os.Getenv("BUGBARN_SELF_PROJECT"),
		FunnelBarnEndpoint:  os.Getenv("BUGBARN_FUNNELBARN_ENDPOINT"),
		FunnelBarnAPIKey:    os.Getenv("BUGBARN_FUNNELBARN_API_KEY"),
		FrontendTracesURL:   os.Getenv("BUGBARN_FRONTEND_TRACES_URL"),
		SpanBarnUIURL:       os.Getenv("BUGBARN_SPANBARN_UI_URL"),
		FrontendTracesKey:   os.Getenv("BUGBARN_FRONTEND_TRACES_API_KEY"),
		AutoApproveProjects: strings.EqualFold(os.Getenv("BUGBARN_AUTO_APPROVE_PROJECTS"), "true"),
		Mode:                os.Getenv("BUGBARN_MODE"),
		WriterURL:           os.Getenv("BUGBARN_WRITER_URL"),
		RedisQueueURL:       os.Getenv("BUGBARN_REDIS_QUEUE_URL"),
		OIDCIssuer:          os.Getenv("BUGBARN_OIDC_ISSUER"),
		OIDCClientID:        os.Getenv("BUGBARN_OIDC_CLIENT_ID"),
		OIDCClientSecret:    os.Getenv("BUGBARN_OIDC_CLIENT_SECRET"),
		OIDCRedirectURL:     os.Getenv("BUGBARN_OIDC_REDIRECT_URL"),
		OIDCOrganizationID:  os.Getenv("BUGBARN_OIDC_ORGANIZATION_ID"),
	}

	cfg.Digest = parseDigestConfig(cfg.PublicURL, cfg.Environment)
	cfg.Telemetry = parseTelemetryConfig(cfg.DBPath)
	cfg.Cloudflare = parseCloudflareConfig()
	cfg.Compact, cfg.BrandTraceSiteKey = parseCompactConfig(), os.Getenv("BUGBARN_BRANDTRACE_SITE_KEY")
	cfg.SilenceRules, cfg.SilenceProject = os.Getenv("BUGBARN_SILENCE_RULES"), getenv("BUGBARN_SILENCE_PROJECT", "infra")

	readMail(&cfg)
	readIngestHealth(&cfg)
	readWebLogins(&cfg)
	return cfg
}

// applyDerivedDefaults fills each setting that defaults to another one. The
// order is part of the contract: IngestAlertEmail falls back to AdminAlertEmail,
// which falls back to the digest recipient, so the admin recipient is resolved
// first.
func (c *Config) applyDerivedDefaults() {
	// Global admin alert recipient. Production errors across all projects are
	// mailed here, other new issues join the daily summary. Falls back to the
	// weekly-digest recipient so a single SMTP setup covers both.
	if c.AdminAlertEmail == "" {
		c.AdminAlertEmail = c.Digest.Mail.To
	}
	// Out-of-band alerting defaults to the admin recipient so an instance that
	// already mails alerts gets the stall alarm without new config.
	if c.IngestAlertEmail == "" {
		c.IngestAlertEmail = c.AdminAlertEmail
	}
}

// readMail reads the admin recipient as set and the daily mail budget shared by
// every mail path.
func readMail(cfg *Config) {
	cfg.AdminAlertEmail = os.Getenv("BUGBARN_ADMIN_ALERT_EMAIL")
	cfg.MailDailyLimit = envIntPositive("BUGBARN_MAIL_DAILY_LIMIT", 10)
}

// readWebLogins reads the admin login and the optional smoke login (both
// empty means the smoke login is disabled).
func readWebLogins(cfg *Config) {
	cfg.AdminUsername = os.Getenv("BUGBARN_ADMIN_USERNAME")
	cfg.AdminPassword = os.Getenv("BUGBARN_ADMIN_PASSWORD")
	cfg.AdminPasswordBcrypt = os.Getenv("BUGBARN_ADMIN_PASSWORD_BCRYPT")
	cfg.SmokeUsername = os.Getenv("BUGBARN_SMOKE_USERNAME")
	cfg.SmokePasswordHash = os.Getenv("BUGBARN_SMOKE_PASSWORD_HASH")
}

// readIngestHealth reads the ingest-health monitor's settings as set.
func readIngestHealth(cfg *Config) {
	cfg.IngestAlertWebhookURL = os.Getenv("BUGBARN_INGEST_ALERT_WEBHOOK_URL")
	cfg.IngestAlertEmail = os.Getenv("BUGBARN_INGEST_ALERT_EMAIL")
	// 0 (unset) lets the monitor apply its 30m default.
	cfg.IngestStaleAfter = envDurationSeconds("BUGBARN_INGEST_STALE_AFTER_SECONDS", 0)
	cfg.WriterSpoolDir = os.Getenv("BUGBARN_WRITER_SPOOL_DIR")
}

// parseDigestConfig builds the weekly-digest configuration from env. SMTP vars
// use the same unprefixed names as rapid-root; BUGBARN_DIGEST_ENABLED toggles
// email independent of credentials.
func parseDigestConfig(publicURL, environment string) digest.Config {
	return digest.Config{
		Day:        envIntInRange("BUGBARN_DIGEST_DAY", 0, 0, 6),
		Hour:       envIntInRange("BUGBARN_DIGEST_HOUR", 8, 0, 23),
		WebhookURL: os.Getenv("BUGBARN_DIGEST_WEBHOOK_URL"),
		PublicURL:  publicURL,
		GatherBudget: envDurationSeconds(
			"BUGBARN_DIGEST_GATHER_BUDGET_SECONDS", digest.DefaultGatherBudget),
		ProjectBudget: envDurationSeconds(
			"BUGBARN_DIGEST_PROJECT_BUDGET_SECONDS", digest.DefaultProjectBudget),
		Mail: mail.Config{
			Enabled:  os.Getenv("BUGBARN_DIGEST_ENABLED") == "true",
			Host:     os.Getenv("SMTP_HOST"),
			Port:     envIntPositive("SMTP_PORT", 587),
			User:     os.Getenv("SMTP_USER"),
			Pass:     os.Getenv("SMTP_PASS"),
			From:     os.Getenv("SMTP_FROM"),
			FromName: getenv("SMTP_FROM_NAME", defaultFromName(environment)),
			ReplyTo:  os.Getenv("SMTP_REPLY_TO"),
			To:       os.Getenv("BUGBARN_DIGEST_TO"),
		},
	}
}

// defaultFromName labels outgoing mail with the instance that sent it, so a
// staging alert is recognizable in an inbox that also receives the real ones.
// Production and an unlabeled instance both send as plain "BugBarn".
// SMTP_FROM_NAME overrides it.
func defaultFromName(environment string) string {
	switch strings.ToLower(environment) {
	case "", "production", "prod":
		return "BugBarn"
	default:
		return "BugBarn (" + environment + ")"
	}
}

// validate rejects a configuration the process cannot run with: an unknown
// CQRS mode, or a reader without a writer to forward to.
func (c Config) validate() error {
	switch c.Mode {
	case "", "writer", "reader":
	default:
		return fmt.Errorf(`invalid BUGBARN_MODE %q: must be "", "writer", or "reader"`, c.Mode)
	}
	if c.Mode == "reader" && c.WriterURL == "" {
		return errors.New(`BUGBARN_WRITER_URL is required when BUGBARN_MODE is "reader"`)
	}
	return nil
}

// parseCSVEnv splits a comma-separated env var into trimmed, non-empty values.
func parseCSVEnv(key string) []string {
	raw := os.Getenv(key)
	if raw == "" {
		return nil
	}
	var out []string
	for _, v := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// parseTrustedProxies parses a comma-separated list of CIDRs (a bare IP is
// treated as /32), skipping unparseable entries.
func parseTrustedProxies(raw string) []*net.IPNet {
	if raw == "" {
		return nil
	}
	var out []*net.IPNet
	for _, cidr := range strings.Split(raw, ",") {
		cidr = strings.TrimSpace(cidr)
		if cidr == "" {
			continue
		}
		if !strings.Contains(cidr, "/") {
			cidr += "/32"
		}
		if _, network, err := net.ParseCIDR(cidr); err == nil {
			out = append(out, network)
		}
	}
	return out
}

// envInt64Positive returns the parsed positive int64 at key, or fallback.
func envInt64Positive(key string, fallback int64) int64 {
	if raw := os.Getenv(key); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			return parsed
		}
	}
	return fallback
}

// envIntPositive returns the parsed positive int at key, or fallback.
func envIntPositive(key string, fallback int) int {
	if raw := os.Getenv(key); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			return parsed
		}
	}
	return fallback
}

// envIntZeroOK returns the parsed int at key when it is zero or positive, else
// fallback. Unlike envIntPositive it treats 0 as a value rather than as a
// misconfiguration, for settings where "off" is a legitimate choice.
func envIntZeroOK(key string, fallback int) int {
	if raw := os.Getenv(key); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			return parsed
		}
	}
	return fallback
}

// envIntInRange returns the parsed int at key when within [lo,hi], else fallback.
func envIntInRange(key string, fallback, lo, hi int) int {
	if raw := os.Getenv(key); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= lo && parsed <= hi {
			return parsed
		}
	}
	return fallback
}

// envDurationSeconds returns a duration from a positive seconds value at key, or
// fallback.
func envDurationSeconds(key string, fallback time.Duration) time.Duration {
	if s := envInt64Positive(key, 0); s > 0 {
		return time.Duration(s) * time.Second
	}
	return fallback
}

func getenv(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

// loadConfigFiles applies KEY=VALUE config files to the process environment.
// Files are read in order: system-wide first, then user-specific. Values from
// later files win over earlier ones, but env vars already set in the environment
// always take precedence over values in any file.
//
// Supported locations:
//   - /etc/bugbarn/bugbarn.conf          (Linux system-wide, read by systemd EnvironmentFile)
//   - ~/.config/bugbarn/bugbarn.conf     (XDG user config, Linux + macOS)
func loadConfigFiles() {
	candidates := []string{
		"/etc/bugbarn/bugbarn.conf",
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".config", "bugbarn", "bugbarn.conf"))
	}
	for _, path := range candidates {
		if err := applyConfigFile(path); err != nil && !os.IsNotExist(err) {
			slog.Warn("error reading config file", "path", path, "error", err)
		}
	}
}

// applyConfigFile reads KEY=VALUE pairs and sets them as environment variables
// for keys not already set. Blank lines and # comments are ignored.
// Values may optionally be wrapped in single or double quotes.
func applyConfigFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		key, val, ok := parseConfigLine(scanner.Text())
		if ok && os.Getenv(key) == "" {
			os.Setenv(key, val) //nolint:errcheck
		}
	}
	return scanner.Err()
}

// parseConfigLine splits one config file line into its key and value. ok is
// false for a blank line, a # comment, a line without '=' and an empty key.
func parseConfigLine(raw string) (key, val string, ok bool) {
	line := strings.TrimSpace(raw)
	if line == "" || strings.HasPrefix(line, "#") {
		return "", "", false
	}
	idx := strings.IndexByte(line, '=')
	if idx < 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:idx])
	return key, unquoteConfigValue(strings.TrimSpace(line[idx+1:])), key != ""
}

// unquoteConfigValue strips one pair of matching single or double quotes.
func unquoteConfigValue(val string) string {
	if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
		return val[1 : len(val)-1]
	}
	return val
}
