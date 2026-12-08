# Operations Guide

## Spool

BugBarn uses an append-only NDJSON spool to decouple ingest from storage. Accepted events are written to disk before the HTTP response is sent; a background worker reads and processes them into SQLite.

**Location**: `BUGBARN_SPOOL_DIR` (default `.data/spool/`)

**Active file**: `ingest.ndjson` — appended to by the ingest handler.

**Rotation**: The worker rotates the active file to `ingest-YYYYMMDDTHHMMSS.nnnnnnnnnZ.ndjson` once it exceeds 64 MiB, finishes processing the records left in that rotated segment, and then deletes it. At most one rotated segment exists at a time. Rotated segments the cursor does not name (for example ones left behind by versions before this behaviour) are deleted when the worker starts. Set `BUGBARN_MAX_SPOOL_BYTES` to cap total spool growth and trigger 503 backpressure instead.

**Cursor**: `cursor.json` holds the byte offset just past the last handled record and, while a rotated segment is being drained, that segment's file name (`{"segment": "ingest-....ndjson", "offset": N}`). Without a segment the offset refers to `ingest.ndjson`. Delete it to force a full replay from the beginning of `ingest.ndjson` on next startup.

**Dead-letter**: `deadletter.ndjson` receives records that fail processing 3 times. Inspect and replay manually if needed.

**Sizing**: Budget ~1 KiB per event. 100 MiB (`BUGBARN_MAX_SPOOL_BYTES=104857600`) handles ~100 k events before backpressure kicks in.

## Backpressure

When the spool file reaches `BUGBARN_MAX_SPOOL_BYTES`, the ingest endpoint returns `503 Service Unavailable` with a `Retry-After: 5` header. SDKs and clients should respect this and back off. The default is unlimited (no cap), which is safe for low-traffic personal use but should be set explicitly in production.

## Retention

An hourly sweep on the writer deletes event rows older than `BUGBARN_EVENT_RETENTION_DAYS` (default 30). Issues and their lifetime event counts are kept. Each project keeps its newest 1000 release markers, by insertion order; the same sweep deletes older ones. The SQLite file at `BUGBARN_DB_PATH` grows with what is kept.

The worker deletes rotated spool segments once it has processed them, so the spool holds at most the active file plus one rotated segment.

## Backup and Recovery

**Backup** (safe while running):
```sh
sqlite3 "$BUGBARN_DB_PATH" ".backup /path/to/backup.db"
cp -r "$BUGBARN_SPOOL_DIR" /path/to/spool-backup/
```

**Full restore**:
1. Stop BugBarn.
2. Replace `BUGBARN_DB_PATH` with the backup DB.
3. Replace `BUGBARN_SPOOL_DIR` contents with the spool backup.
4. Start BugBarn. The worker resumes from `cursor.json`.
5. A backup older than a setup key revocation brings that key back: repeat every revocation made since the backup was taken.

**Spool-only recovery** (events not yet in DB):
- If the DB is lost but the spool is intact, delete or reset the DB, delete `cursor.json`, and restart. All spooled events will replay.

**DB-only recovery** (spool lost):
- Restore the DB backup. Events processed before the backup point are present; events accepted after the last backup but before the spool was lost are gone.

## Admin Setup

**Bootstrap admin user** — two options:

Option A: environment variables (recommended for containers)
```sh
BUGBARN_ADMIN_USERNAME=admin
BUGBARN_ADMIN_PASSWORD_BCRYPT=$(htpasswd -bnBC 10 "" mypassword | tr -d ':' | sed 's/^bcrypt://')
```

Option B: CLI
```sh
bugbarn user create --username=admin --password=mypassword
```

**Create a project**:
```sh
bugbarn project create --name="My App"
# → prints {"id":1,"name":"My App","slug":"my-app"}
```

**Create an API key** (key is printed once and never stored):
```sh
bugbarn apikey create --project=my-app --name=production
# → API key: bb_live_<hex>
```

Use the key as the `X-BugBarn-Api-Key` header in SDK configuration.

## Environment Variables

| Variable | Default | Description |
|---|---|---|
| `BUGBARN_ADDR` | `:8080` | Listen address |
| `BUGBARN_DB_PATH` | `.data/bugbarn.db` | SQLite database path |
| `BUGBARN_SPOOL_DIR` | `.data/spool` | Spool directory |
| `BUGBARN_MAX_SPOOL_BYTES` | unlimited | Spool size cap before 503 backpressure |
| `BUGBARN_MAX_BODY_BYTES` | `1048576` | Max ingest request size (1 MiB) |
| `BUGBARN_API_KEY` | — | Plaintext ingest API key (env-var shortcut) |
| `BUGBARN_API_KEY_SHA256` | — | SHA-256 hex of API key (preferred over plaintext) |
| `BUGBARN_ADMIN_USERNAME` | — | Bootstrap admin username |
| `BUGBARN_ADMIN_PASSWORD` | — | Bootstrap admin plaintext password |
| `BUGBARN_ADMIN_PASSWORD_BCRYPT` | — | Bootstrap admin bcrypt hash (preferred) |
| `BUGBARN_SESSION_SECRET` | — | Secret for session token signing (random 32+ chars) |
| `BUGBARN_SESSION_TTL_SECONDS` | `43200` | Session lifetime (default 12h) |
| `BUGBARN_PUBLIC_URL` | — | Public base URL included in alert webhook payloads as issue deep-link |
| `BUGBARN_SELF_ENDPOINT` | — | BugBarn ingest endpoint for self-reporting (dogfooding) |
| `BUGBARN_SELF_API_KEY` | — | Ingest API key for self-reporting |

## Self-Reporting (Dogfooding)

BugBarn can report its own panics and dead-lettered events back to a BugBarn project. This requires a running BugBarn instance and a project + ingest key to send to (can be the same instance).

**Setup**:

```sh
# Create a project and ingest key for self-monitoring
bugbarn project create --name="BugBarn Self"
bugbarn apikey create --project=bugbarn-self --name=self --scope=ingest
# → prints the key once; copy it
```

**Configure**:

```sh
export BUGBARN_SELF_ENDPOINT=https://bugbarn.example.com/api/v1/events
export BUGBARN_SELF_API_KEY=<key from above>
```

When both are set the server will:
- Capture any HTTP handler panics as `FATAL` events
- Capture dead-lettered ingest records (after 3 failed processing attempts) as `ERROR` events
- Flush its event queue on graceful shutdown
- Hand the key to the dashboard through the public `/api/v1/runtime-config`, so the browser reports its own errors. This happens only for a key with ingest scope; with any other key the dashboard stays silent and the server logs a warning

Reports carry `BUGBARN_ENVIRONMENT` as their environment. The `bb` CLI reports
its own failures to the project `bb-cli`, with `BUGBARN_ENVIRONMENT` when set,
else `production` for a released binary and `dev` for a local build.
