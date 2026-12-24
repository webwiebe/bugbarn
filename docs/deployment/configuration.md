# BugBarn Configuration Reference

## Config File Locations

BugBarn reads configuration from files before applying environment variables. Files are processed in order; values already present in the process environment always take precedence over file values.

| Location | Purpose |
|---|---|
| `/etc/bugbarn/bugbarn.conf` | System-wide (e.g., set by `systemd EnvironmentFile`) |
| `~/.config/bugbarn/bugbarn.conf` | Per-user (XDG config dir, Linux and macOS) |

Environment variables have the highest precedence and override both config files.

### File Format

Plain `KEY=VALUE` pairs, one per line. Blank lines and lines starting with `#` are ignored. Values may be wrapped in single or double quotes.

```
# BugBarn configuration
BUGBARN_ADMIN_USERNAME=admin
BUGBARN_ADMIN_PASSWORD_BCRYPT=$2y$10$...
BUGBARN_SESSION_SECRET=somelong32bytesecret
BUGBARN_PUBLIC_URL=https://bugbarn.example.com
BUGBARN_ALLOWED_ORIGINS=https://app.example.com,https://staging.example.com
```

---

## Environment Variable Reference

### Core

| Variable | Default | Required | Description |
|---|---|---|---|
| `BUGBARN_ADDR` | `:8080` | No | TCP address the HTTP server listens on. |
| `BUGBARN_DB_PATH` | `.data/bugbarn.db` | No | Path to the SQLite database file. |
| `BUGBARN_SPOOL_DIR` | `.data/spool` | No | Directory used for the event spool (write-ahead buffer). |
| `BUGBARN_MAX_BODY_BYTES` | `1048576` (1 MiB) | No | Maximum size of an ingest request body in bytes. Requests larger than this value are rejected with `413`. |
| `BUGBARN_MAX_SPOOL_BYTES` | `0` (unlimited) | No | Maximum total size of the spool directory in bytes. When set and exceeded, ingest requests return `429 Too Many Requests` with a `Retry-After` header. Set this to protect disk space on constrained nodes. |
| `BUGBARN_PUBLIC_URL` | — | No | Base URL of the BugBarn instance (e.g., `https://bugbarn.example.com`). Used to build links in alert notifications and digest emails. |
| `BUGBARN_EVENT_RETENTION_DAYS` | `30` | No | How long individual event rows are kept before the hourly retention sweep deletes them. Issues and their lifetime event counts are never expired — only the per-event payloads. Values `<= 0` fall back to the 30-day default, so retention cannot be switched off by misconfiguration, only widened. |
| `BUGBARN_SILENCE_RULES` | `dry-run` | No | Silence rules (logs stop, events stop), evaluated hourly on the writer. `dry-run` writes one `silence rule would fire` line per project and rule to the log and to the self-report project (`BUGBARN_SELF_PROJECT`, visible in `bb logs`) and files nothing (the stopped-sender mail under [Mail budget](#mail-budget) goes out in dry run too); each hourly sweep also writes one `silence rules swept` line with the project count and the number of rules that would fire (no project name), so a sweep that fires nothing is visible. Both lines carry `environment` from `BUGBARN_ENVIRONMENT`, so one self-report project can hold the lines of several environments (#281). `file` also files one issue per silent project in `BUGBARN_SILENCE_PROJECT` and resolves it when the project reports again. `off` disables the rules. Staging and production set `file` in their writer manifests (#252); testing keeps the default. Any other value is treated as `off`. A project opts out with `PUT /api/v1/projects/:slug/silence-watch`. |
| `BUGBARN_SILENCE_PROJECT` | `infra` | No | Project that receives the issues filed by `BUGBARN_SILENCE_RULES=file`. It must exist; a missing project is logged and nothing is filed. |
| `BUGBARN_EVENT_SAMPLE_AFTER` | `1000` | No | How many events one issue stores before BugBarn starts sampling it. Past this threshold one event in K is stored, K climbing a decade at a time (1 in 10, then 1 in 100, and so on), and each stored event records how many occurrences it stands for so counts still report real volume. `0` disables sampling; individual projects can opt out or back in. |

#### BUGBARN_MAX_SPOOL_BYTES

Set this variable when you want a hard ceiling on disk usage by the event spool. Useful in production where disk is shared with other workloads or where you prefer to drop events over crashing. When the limit is exceeded, the ingest endpoint returns `429` with `Retry-After: 60`. SDKs and clients that respect `Retry-After` will back off and retry automatically.


#### BUGBARN_EVENT_RETENTION_DAYS

`events` is the fastest-growing table in the database, and before retention existed it grew without bound — a single noisy integration can contribute millions of rows, and one busy issue alone can account for most of the file. The writer runs an hourly sweep that deletes events older than this window in small batches, pausing between them so ingest keeps the write connection.

Retention only removes individual event payloads. The issue each event belonged to survives, along with its lifetime `event_count`, so the record of what happened and how often is preserved even after the events themselves age out. Widen the window if you need to browse older individual events; the cost is roughly linear in database size.

Only the writer sweeps. Readers open the database read-only and skip retention entirely.

---

### Authentication

| Variable | Default | Required | Description |
|---|---|---|---|
| `BUGBARN_API_KEY` | — | No | Static ingest API key in plaintext. BugBarn hashes it with SHA-256 at startup. Mutually exclusive with `BUGBARN_API_KEY_SHA256`. |
| `BUGBARN_API_KEY_SHA256` | — | No | Static ingest API key pre-hashed as a hex-encoded SHA-256 digest. Use this instead of `BUGBARN_API_KEY` to avoid storing the plaintext value. |
| `BUGBARN_ADMIN_USERNAME` | — | No | Username for the web UI admin account. |
| `BUGBARN_ADMIN_PASSWORD` | — | No | Admin password in plaintext. BugBarn bcrypts it at startup. Mutually exclusive with `BUGBARN_ADMIN_PASSWORD_BCRYPT`. |
| `BUGBARN_ADMIN_PASSWORD_BCRYPT` | — | No | Admin password pre-hashed as a bcrypt string. Use this to avoid storing the plaintext password. A value that is not a bcrypt hash stops startup with an error. |
| `BUGBARN_SESSION_SECRET` | — | No | HMAC key used to sign session tokens. Must be a long, random string (at minimum 32 bytes of entropy). **If unset, a random key is generated at startup — sessions will not survive process restarts.** In production, always set this to a stable value so users are not logged out on redeploy. |
| `BUGBARN_SESSION_TTL_SECONDS` | `43200` (12 h) | No | Session lifetime in seconds. After expiry the user must log in again. |

A project can carry its own, shorter window — set it under Settings → Projects, or with `PUT /api/v1/projects/{slug}/limits`. It may only be shorter than this one: the global sweep expires anything past the deployment window regardless, so a longer per-project value would be a promise BugBarn cannot keep, and is capped on the way in.

#### BUGBARN_EVENT_SAMPLE_AFTER

Retention bounds how *long* events are kept. Sampling bounds how *many* of them one issue can be.

An issue is a fingerprint, so every event under it is the same error. The first few hundred are evidence; the five hundred thousandth is storage. Production once carried 1,842,279 events for a single fingerprint, and `events` is the overwhelming majority of the database, so one client stuck in a loop decides the size of the whole file and crowds out every other project.

Past this threshold the writer keeps one event in K and records K on the row, so `SUM(sample_weight)` — which is what the digest, the 24-hour sparkline and the per-project usage figures read — still reports how many events actually happened. What sampling costs you is individual copies of an error you already have hundreds of examples of. What it never costs you:

- **`issues.event_count` stays exact.** It is incremented before the sampling decision, so an issue that fired 1.8M times still says 1.8M.
- **Alerts are unaffected.** They read that count, not the number of stored rows.
- **Every issue keeps a full example.** `issues.representative_event_json` holds a complete payload, so a heavily sampled issue still shows the error, its stack trace and the environments and hosts it was seen on.

Per-project overrides live under Settings → Projects, or `PUT /api/v1/projects/{slug}/limits`.


#### BUGBARN_SESSION_SECRET

Without a stable `BUGBARN_SESSION_SECRET`, every restart of the BugBarn process invalidates all existing sessions. In a Kubernetes environment this means every pod restart logs every user out. Generate a value with:

```sh
openssl rand -hex 32
```

Store the result in your secrets manager and inject it as an environment variable.

---

### CORS

| Variable | Default | Required | Description |
|---|---|---|---|
| `BUGBARN_ALLOWED_ORIGINS` | — | No | Comma-separated list of origins permitted to make credentialed (session-cookie) requests. Example: `https://app.example.com,https://staging.example.com`. If unset, only same-origin requests are allowed with credentials. The ingest endpoints (`POST /api/v1/events`, `POST /api/v1/logs`) always allow all origins regardless of this setting. |

---

### Digest

| Variable | Default | Required | Description |
|---|---|---|---|
| `BUGBARN_DIGEST_ENABLED` | `false` | No | Set to `true` to enable weekly email digests. SMTP must also be configured. |
| `BUGBARN_DIGEST_TO` | — | Yes (if digest enabled) | Recipient email address for digest emails. |
| `BUGBARN_DIGEST_DAY` | `0` (Sunday) | No | Day of the week to send the digest (0 = Sunday, 1 = Monday, …, 6 = Saturday). |
| `BUGBARN_DIGEST_HOUR` | `8` | No | Hour of the day (UTC, 0–23) to send the digest. |
| `BUGBARN_DIGEST_WEBHOOK_URL` | — | No | Optional webhook URL. When set, the digest payload is also `POST`ed to this URL as JSON. |

---

### Mail budget

| Variable | Default | Required | Description |
|---|---|---|---|
| `BUGBARN_MAIL_DAILY_LIMIT` | `10` | No | Most mails the writer sends per Europe/Amsterdam day, counted across admin mails, project rule mails, stopped-sender mails, the weekly digest and ingest-stall alarms. |

One slot a day is kept for the ingest-stall alarm, and one more for the weekly digest on its day, so with the default the other mails get 9. A mail over the budget is not sent.

BugBarn mails only what needs a person now. The admin address (`BUGBARN_ADMIN_ALERT_EMAIL`, falling back to `BUGBARN_DIGEST_TO`) and project rules with an email address get a mail only for a new or regressed production issue at level error or fatal. Issues from other environments, warnings and event counts get no mail; they stay open in BugBarn. Webhook rules receive everything they match.

The admin address also gets one mail when a project stops sending: it shipped logs all the time, has stopped, and its ingest key has not been used since. A project that only has fewer errors is never mailed. Only the production instance sends this mail, and `BUGBARN_SILENCE_RULES=off` turns it off.

The metric `bugbarn.mail.messages` counts mails by `path` and `outcome` (`sent`, `over_budget`).

---

### SMTP

These variables do not use the `BUGBARN_` prefix, matching conventions used by other services (e.g., `rapid-root`).

| Variable | Default | Required | Description |
|---|---|---|---|
| `SMTP_HOST` | — | Yes (if digest enabled) | SMTP server hostname. |
| `SMTP_PORT` | `587` | No | SMTP server port. |
| `SMTP_USER` | — | Yes (if digest enabled) | SMTP authentication username. |
| `SMTP_PASS` | — | Yes (if digest enabled) | SMTP authentication password. |
| `SMTP_FROM` | value of `SMTP_USER` | No | From address used in outgoing digest emails. Defaults to `SMTP_USER` if not set. |
| `SMTP_FROM_NAME` | `BugBarn` in production, `BugBarn (<env>)` elsewhere | No | Display name on the From header, derived from `BUGBARN_ENVIRONMENT`. The SMTP envelope always uses the bare `SMTP_FROM` address. |
| `SMTP_REPLY_TO` | unset | No | Reply-To address on outgoing mail. Set it when `SMTP_FROM` is a send-only notification mailbox; with no value, no Reply-To header is sent. |

---

### Self-Reporting

BugBarn can report its own unhandled errors to a BugBarn instance (including itself).

| Variable | Default | Required | Description |
|---|---|---|---|
| `BUGBARN_SELF_ENDPOINT` | — | No | URL of the BugBarn instance to report own errors to (e.g., `https://bugbarn.example.com`). |
| `BUGBARN_SELF_API_KEY` | — | No | API key for the self-reporting instance. Both `BUGBARN_SELF_ENDPOINT` and `BUGBARN_SELF_API_KEY` must be set to enable self-reporting. |
| `BUGBARN_SPANBARN_UI_URL` | — | No | Public SpanBarn address (e.g., `https://spanbarn.example.com`). The Logs view links a log entry's `trace_id` to `<url>/traces/<id>`. Unset shows the id as plain text. |

---

### Infrastructure Telemetry

Security logs and host metrics live in their own SQLite files next to the main database (see `POST /api/v1/telemetry/*` in the API reference). Each file has a hard size cap: the writer evicts the oldest rows past 90% of it and refuses inserts at 100%. One maintenance pass has 20 seconds; a large eviction continues on the next pass and is logged with the rows it deleted and the bytes in use. It is a warning when a pass fails, deletes nothing before its time runs out, or the file is at its cap.

| Variable | Default | Required | Description |
|---|---|---|---|
| `BUGBARN_SECURITY_DB_PATH` | `security.db` next to `BUGBARN_DB_PATH` | No | Path of the security log database. |
| `BUGBARN_SECURITY_MAX_BYTES` | `2147483648` (2 GiB) | No | Size cap of the security log database. |
| `BUGBARN_METRICS_DB_PATH` | `metrics.db` next to `BUGBARN_DB_PATH` | No | Path of the host metrics database. |
| `BUGBARN_METRICS_MAX_BYTES` | `268435456` (256 MiB) | No | Size cap of the host metrics database. |
| `BUGBARN_METRICS_RAW_RETENTION_DAYS` | `7` | No | How long per-minute host samples are kept. The writer rolls each finished hour into an hourly min/avg/max row first, so older ranges stay visible at hourly resolution. |
| `BUGBARN_METRICS_HOURLY_RETENTION_DAYS` | `90` | No | How long hourly host metric rollups are kept. Hosts that have not reported for this long are removed from the host list. |
| `BUGBARN_TELEMETRY_PROJECT` | `infra` | No | Project whose ingest keys may post telemetry, and where detections file their issues. |
| `BUGBARN_TELEMETRY_TRUSTED_GATEWAYS` | empty | No | Comma-separated addresses or CIDRs of reverse proxies in front of Traefik (for example the staging gateway). Security rules read the client address from `X-Forwarded-For` only when the request came from one of these; empty means the header is never used. |

---

## CLI Commands

```
bugbarn [serve]                                          # Start the server
bugbarn version                                          # Print version and build time
bugbarn worker-once                                      # Process the spool once and exit (useful for debugging)
bugbarn user create --username=X --password=Y            # Create or update an admin user in the database
bugbarn apikey create --project=SLUG --name=NAME \
        --scope=ingest|full                              # Create a new API key
bugbarn project create --slug=SLUG --name=NAME           # Create a new project
bugbarn project approve --slug=SLUG                      # Approve a pending project and replay its held events
bugbarn key-request approve ID                           # Approve a pending API key request
```

Run the approve commands where the writer's database is (`BUGBARN_DB_PATH`). They print no key value: the requester collects the key by polling. An unknown command prints the usage and exits with an error.

`bugbarn worker-once` reads the pending spool records (from the worker's cursor on, across any rotated segment the cursor names, then the active segment), processes them into the database through the same pipeline as the running worker, advances the cursor after each record and exits. A second run finds nothing to do. It is useful for draining a spool backup restore or for debugging ingestion issues without running the full server. Stop the server first: both write the same cursor. To replay records the worker already handled, delete `cursor.json` in the spool directory first.

---

## Resource Sizing Guidance

The default resource requests (100m CPU / 128 Mi RAM) are appropriate for:

- Low-to-medium traffic (up to a few hundred events per minute).
- A single project with up to tens of thousands of issues in the database.

**Consider increasing memory limits when:**

- The issue list query is slow and you see SQLite page-cache pressure.
- You are ingesting many events per second with large payloads close to the 1 MiB limit.
- You are running source-map upload and lookup for many releases simultaneously.

**Consider increasing CPU limits when:**

- You see throttling (`cpu_cfs_throttled_seconds_total` rising) during peak ingest bursts.
- bcrypt login operations are noticeably slow (bcrypt is CPU-intensive by design).

A typical small production deployment fits comfortably within the defaults. Start there and adjust based on observed usage.
