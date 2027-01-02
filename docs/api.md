# BugBarn REST API Reference

## Base URL

All endpoints are prefixed with `/api/v1`.

---

## Authentication

BugBarn supports two authentication mechanisms. Which one is required depends on the endpoint group.

### API Key (X-BugBarn-Api-Key header)

Pass the API key in the `X-BugBarn-Api-Key` request header:

```
X-BugBarn-Api-Key: <your-api-key>
```

API keys have one of three scopes:

| Scope | Access |
|---|---|
| `ingest` | May only call `POST /api/v1/events`, `POST /api/v1/logs` and `POST /api/v1/releases`. |
| `full` | All protected endpoints, except approving or denying a key request, which takes a signed-in session. |
| `read` | `GET` requests only, without the settings and API key endpoints. |

Keys are created with `bugbarn apikey create --project <slug> --name <label> --scope full|ingest|read` on the server, or by approving a key request (`bb key-request`, `POST /api/v1/setup/{slug}/key-requests`). No API route creates a key directly. The plaintext key is shown only once.

### Session Cookie

Browser clients authenticate by calling `POST /api/v1/login` with a JSON body containing `username` and `password`. On success, BugBarn sets two cookies:

- `bugbarn_session` — HttpOnly session token.
- `bugbarn_csrf` — readable CSRF token derived from the session.

### CSRF Token

State-changing requests made with a session cookie (POST, PUT, DELETE — excluding `/api/v1/login`, `/api/v1/logout`, and `/api/v1/events`) must include the CSRF token in the `X-BugBarn-CSRF` header:

```
X-BugBarn-CSRF: <value of the bugbarn_csrf cookie>
```

Requests authenticated via API key are exempt from CSRF checks.

---

## Project Scoping

Most endpoints operate in the context of a project.

### X-BugBarn-Project Header

Send the project slug in this header to scope the request to that project:

```
X-BugBarn-Project: my-project
```

If the slug does not exist, BugBarn creates the project automatically. A key bound to a project never creates one (see API Key Scoping).

### All-Projects Mode

Session-authenticated `GET` requests that omit the `X-BugBarn-Project` header return results from all projects in this BugBarn instance. Each result carries a `project_slug` field identifying which project it belongs to. This is how the web UI shows a global issue list.

### API Key Scoping

When using an API key that was created for a specific project, that project is the implicit scope. A `full`-scope key may name another project in `X-BugBarn-Project`. Any other bound key may name only its own project. Another project, or a slug that does not exist, answers `403` on every route, the ingest endpoints (events, logs, Alertmanager, monitor check-ins, release markers) included. On the ingest endpoints the body is `{"accepted":false,"reason":"forbidden","retryable":false}`. Keys without a project, such as the instance key, route by the header.

---

## Error Responses

All error responses use plain text bodies with standard HTTP status codes. Successful responses are JSON.

| Status | Meaning |
|---|---|
| `400` | Bad request — malformed or missing payload. |
| `401` | Unauthorized — no valid session or API key. |
| `403` | Forbidden: an ingest-only key on a protected endpoint, a bound key that names another project, or a missing/invalid CSRF token. |
| `404` | Not found. |
| `405` | Method not allowed. |
| `413` | Payload too large — body exceeds `BUGBARN_MAX_BODY_BYTES`. |
| `429` | Too many requests — spool full (ingest) or login rate limit exceeded. Includes `Retry-After` header. |
| `500` | Internal server error. |

Error body (plain text):

```
unauthorized
```

---

## Rate Limiting

- **Ingest (`POST /api/v1/events`, `POST /api/v1/logs`):** Returns `429` when the spool exceeds `BUGBARN_MAX_SPOOL_BYTES`. Includes `Retry-After: 60`. No other ingest rate limiting applies.
- **Login (`POST /api/v1/login`):** Rate-limited to 10 attempts per IP per minute. Returns `429` with `Retry-After: 60`.
- No rate limiting applies to any other endpoint.

---

## Endpoint Reference

### Public Endpoints (no auth required)

#### GET /api/v1/health

Health check. Always returns `200` when the server is running.

**Response:**
```json
{"status": "ok"}
```

---

#### POST /api/v1/login

Authenticate and obtain a session cookie.

**Request body:**
```json
{"username": "admin", "password": "hunter2"}
```

**Response (success):**
```json
{"authenticated": true, "authEnabled": true, "username": "admin"}
```

Sets `bugbarn_session` and `bugbarn_csrf` cookies on success.

---

#### POST /api/v1/logout

Clear the session cookie.

**Response:**
```json
{"authenticated": false}
```

---

#### GET /api/v1/me

Return the current authentication state.

**Response (authenticated):**
```json
{"authenticated": true, "authEnabled": true, "username": "admin"}
```

**Response (unauthenticated):**
```json
{"authenticated": false, "authEnabled": true}
```

If authentication is not configured, `authEnabled` is `false` and `authenticated` is always `true`.

---

### Ingest Endpoints

Ingest endpoints accept wildcard CORS (`Access-Control-Allow-Origin: *`) so browser SDKs can call them from any origin. Authentication requires an API key with `ingest` or `full` scope.

#### POST /api/v1/events

Ingest an error event.

**Auth:** API key (`ingest` or `full` scope).

**Request body:** Event JSON object (see [Event Payload](#event-payload)).

**Response `202`:**
```json
{"accepted": true, "ingestId": "01HX..."}
```

The event is written to the spool and processed asynchronously. The `ingestId` can be used to correlate spool entries during debugging.

---

#### POST /api/v1/logs

Ingest one or more log entries.

**Auth:** API key (`ingest` or `full` scope).

**Content-Type options:**

- `application/json` — body: `{"logs": [<entry>, ...]}`
- `application/x-ndjson` — one JSON object per line (newline-delimited JSON)

**Request body (JSON):**
```json
{
  "logs": [
    {
      "time": 1777199400000,
      "level": "error",
      "level_num": 50,
      "message": "Database connection failed",
      "data": {
        "host": "db.internal",
        "retries": 3
      }
    }
  ]
}
```

**Response:** `204 No Content` on success, or `202 Accepted` from a reader that queues the batch for the writer. A JSON body without a `logs` array (the key missing, `null` or another type) answers `400`.

A project must be determinable from either the API key or the `X-BugBarn-Project` header. Requests without a resolvable project are rejected with `400`.

---

#### POST /api/v1/telemetry/security and POST /api/v1/telemetry/metrics

Infrastructure telemetry from Vector agents: security log lines (Traefik access logs, k8s audit events, journald/syslog, macOS `log stream`) and `host_metrics` samples.

**Auth:** a `full` key, or an `ingest` key of the telemetry project (`BUGBARN_TELEMETRY_PROJECT`, default `infra`). Ingest keys of other projects get `401`, because browser SDK keys are public.

**Body:** newline-delimited JSON or a JSON array, at most `BUGBARN_MAX_BODY_BYTES`. Lines may carry `source` and `host` tags; lines that do not parse are skipped.

**Response:** `202 Accepted`. Rows are stored in size-capped side files (`security.db`, 2GiB; `metrics.db`, 256MiB) and the oldest rows are evicted first. A batch is still accepted when a file is at its cap. `503` means the file failed to open on the writer.

---

#### POST /api/v1/monitors/{slug}/check-ins

A scheduled job or worker reports that it ran. A monitor that stays silent past its interval plus grace opens an issue; an `ok` check-in resolves it again.

**Auth:** API key (`ingest` or `full` scope). The project is the key's own project. A key without a project names it in `X-BugBarn-Project`. A bound key that names another project gets `403`.

**Slug:** 1 to 64 characters of `a-z`, `0-9`, `.`, `_`, `-`. At most 100 monitors per project.

**Request body:**
```json
{"status": "ok", "message": "swept 12 rows", "interval": "1h", "grace": "10m"}
{"status": "ok", "schedule": "0 6 * * *", "timezone": "Europe/Amsterdam", "grace": "10m"}
```

- `status`: `ok` or `error`. An `error` check-in opens an issue right away.
- `message`: optional note, cut at 200 characters. It appears only on the issue an `error` check-in opens; keep personal data out of it.
- `interval`: how often a check-in is expected, from `1m` to `31d` (Go duration syntax). The first check-in must send it; it creates the monitor. Later check-ins may omit it to keep the stored value, or send it to replace it.
- `schedule`: a standard 5-field cron expression (minute, hour, day of month, month, day of week; ranges, steps, lists and names like `MON` or `JAN` work) for jobs that run at fixed times. It replaces `interval`: send one of the two, not both. BugBarn expects a check-in after each scheduled time, within the grace. A check-in belongs to the run it follows, so a late `ok` after a missed run recovers the monitor and the next expected run is the one after it. Check in when the job has run, after its scheduled time.
- `timezone`: IANA zone of `schedule`, such as `Europe/Amsterdam`. Defaults to `UTC`. Scheduled times follow the zone's wall clock across daylight saving: a time skipped in spring runs at the shifted time that day, and a time repeated in autumn counts once. Needs a `schedule`.
- `grace`: extra time after the interval or scheduled time before the monitor counts as missed. Defaults to 0. With an interval it may not exceed the interval; with a schedule it may not exceed `31d`.

**Responses:** `201` monitor created, `200` monitor updated, `400` invalid input, `401` bad key, `503` the key could not be checked because the key store failed (retry), `404` unknown monitor and no `interval` or `schedule` sent, `409` monitor limit reached.

While BugBarn restarts for a release, a check-in is answered `202` with `{"accepted":true,"queued":true,"monitor":"<slug>"}`. It is stored once the writer is back, with the time it was sent, and it never moves a monitor back behind a newer check-in. A queued check-in that BugBarn would have answered `404` or `409` is dropped and logged. Treat any `2xx` as delivered.

**Issues:** a miss opens `Monitor missed: <slug>`, an error check-in opens `Monitor failed: <slug>`. Both are issues in the monitor's project and go through the normal alert path. An `ok` check-in records a recovery event with the check-in time and resolves the open issue; a later miss regresses the same issue. A muted or resolved issue is left alone. An incident that stays unresolved is reported again after 24 hours. For 5 minutes after a BugBarn restart no monitor is marked missed.

---

#### GET /api/v1/monitors

List the monitors of the scoped project (session users without a project header get every project). Monitors in state `error` or `missed` come first.

**Auth:** session or API key.

**Response `200`:**
```json
{"monitors": [{"slug": "pending-sweep", "project": "geo", "state": "missed", "lastStatus": "ok", "intervalSeconds": 3600, "graceSeconds": 600, "dueBy": "2026-10-13T11:10:00Z", "stateSince": "2026-10-13T11:11:00Z", "lastCheckInAt": "2026-10-13T10:00:00Z"}]}
```

Cron monitors carry `schedule` and `timezone` and report `intervalSeconds` as `0`; `dueBy` is the next scheduled run plus the grace.

#### DELETE /api/v1/monitors/{slug}

Delete a monitor of the scoped project (send `X-BugBarn-Project`). Its issues stay as they are. The miss detector stops watching it at once. A job that checks in again with an interval or a schedule creates the monitor anew.

**Auth:** session or API key. **Responses:** `204` deleted, `404` unknown monitor, `400` no project scope.

---

### Telemetry (read)

**Auth:** Session cookie or full-scope API key, like the other dashboard endpoints. The dashboard shows these under **Security** and **Hosts**.

Times (`from`, `to`) are RFC 3339 or unix milliseconds. Without them the range is the last 24 hours. On reader pods the telemetry files are opened read-only on first use; until the writer has created them these endpoints answer `503` with a message saying so.

#### GET /api/v1/telemetry/security

Search stored security log lines, newest first.

| Parameter | Description |
|---|---|
| `from`, `to` | Time range. |
| `source`, `host`, `src_ip`, `user`, `kind` | Exact match. |
| `status` | HTTP status code. |
| `q` | Substring of the message or path. |
| `limit` | 1 to 500, default 100. |
| `cursor` | `next_cursor` from the previous page. |

**Response:**
```json
{
  "rows": [
    {
      "id": 812,
      "ts": "2026-10-04T12:00:00Z",
      "source": "sshd",
      "host": "k3s1",
      "kind": "auth_failure",
      "src_ip": "203.0.113.7",
      "user": "root",
      "action": "password",
      "status": 0,
      "method": "",
      "path": "",
      "message": "Failed password for root from 203.0.113.7",
      "raw": "{...original line...}"
    }
  ],
  "next_cursor": "812"
}
```

`next_cursor` is `null` on the last page.

#### GET /api/v1/telemetry/hosts

Hosts that report metrics, most recently seen first: `{"hosts": [{"host": "k3s1", "cores": 8, "lastSeen": "2026-10-04T12:00:00Z"}]}`. `cores` is `0` when unknown.

#### GET /api/v1/telemetry/hosts/{host}/metrics

Metric names the host reported in the last 7 days, for example `cpu.util`, `load1`, `mem.avail_pct`, `fs./.used_pct`, `net.eth0.rx_bytes_per_s`.

#### GET /api/v1/telemetry/hosts/{host}/series

One metric over a range: `metric` (required), `from`, `to`. Ranges up to 7 days return per-minute samples (`"resolution": "1m"`); longer ranges, up to 90 days, return hourly rollups (`"resolution": "1h"`, the average as `value` plus `min` and `max`).

```json
{
  "host": "k3s1",
  "metric": "load1",
  "resolution": "1m",
  "points": [{"ts": "2026-10-04T11:59:00Z", "value": 0.7, "min": 0.7, "max": 0.7}]
}
```

---

### Issues

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/issues

List issues with optional filtering.

**Query parameters:**

| Parameter | Description |
|---|---|
| `sort` | Sort order: `last_seen` (default), `first_seen`, or `event_count`. |
| `status` | Filter by status: `open`, `muted`, `resolved`, or `all`. |
| `q` | Full-text search query. |
| `new_in_release` | A release ID. Returns the issues first seen at or after that release's `observed_at` and before the next release of the same environment. The latest release of an environment has no upper bound. The total is then approximate. An unknown release returns 404. |
| `<facet_key>=<value>` | Filter by any facet key. Example: `environment=production`. Multiple facets can be combined. |

**Response:**
```json
{
  "issues": [
    {
      "id": "issue-000001",
      "title": "TypeError: Cannot read property 'x' of undefined",
      "status": "open",
      "event_count": 42,
      "first_seen": "2026-04-01T08:00:00Z",
      "last_seen": "2026-04-26T10:30:00Z",
      "hourly_counts": [0, 0, 1, 3, 0, ...]
    }
  ]
}
```

`hourly_counts` is an array of 24 integers representing event counts for each of the last 24 hours (oldest first), used to render a sparkline.

`counts` holds the number of issues per status, and `total` the number that match the request. With `attributes.environment=<name>` both cover that environment only. A text query, a range or any other facet filter makes `total` the size of the page and sets `totalIsApproximate`.

`first_release` is the release carried by the first event of the issue, set once when the issue is created. It is absent when that event had no release and for issues created before the field existed. Generic webhook alert payloads carry it as `issue.first_release` under the same rule.

---

#### GET /api/v1/issues/{id}

Fetch a single issue.

**Response:**
```json
{"issue": { ...issue object... }}
```

---

#### GET /api/v1/issues/{id}/events

List events grouped under an issue.

**Query parameters:**

| Parameter | Default | Description |
|---|---|---|
| `limit` | 25 | Maximum number of events to return. |
| `before` | — | Return events with ID less than this value (pagination cursor). |
| `attr` | — | `key=value`: only events whose attribute has this value. Repeatable, ANDed. Looks at the issue's newest 20000 stored events. |

**Response:**
```json
{"events": [ ...event objects... ]}
```

---

#### GET /api/v1/issues/{id}/attributes

How often each value of an attribute occurs in an issue, over its newest 20000 stored events. `key` is repeatable (at most 5, default `source` and `kind`); each key lists its 25 most frequent values and the number of distinct ones. `sampled` is true when the issue stores a sample (above 1000 events), so a value that occurred can be missing.

```json
{
  "attributes": [
    {"key": "source", "distinct": 2, "values": [{"value": "acme", "events": 3, "last_seen": "2026-10-01T09:03:00Z"}]}
  ],
  "examined_events": 4,
  "sampled": false
}
```

---

#### GET /api/v1/issues/{id}/releases

Releases an issue occurs in, counted over the issue's latest 500 events. Events without a release are counted in `sampled_events` and not listed.

**Response:**
```json
{
  "releases": [
    {"release": "0.3.0", "events": 1, "first_seen": "2026-10-01T09:03:00Z", "last_seen": "2026-10-01T09:03:00Z"},
    {"release": "0.2.0", "events": 3, "first_seen": "2026-10-01T09:00:00Z", "last_seen": "2026-10-01T09:02:00Z"}
  ],
  "sampled_events": 5
}
```

Releases are ordered by last seen, newest first. The list is empty when no event carries a release.

---

#### POST /api/v1/issues/{id}/resolve

Mark the issue as resolved. No request body.

**Response:**
```json
{"issue": { ...updated issue object... }}
```

---

#### POST /api/v1/issues/{id}/reopen

Reopen the issue to `unresolved`. No request body.

**Response:**
```json
{"issue": { ...updated issue object... }}
```

---

#### PATCH /api/v1/issues/{id}/mute

Mute the issue.

**Request body:**
```json
{"mute_mode": "until_regression"}
```

| Field | Values | Description |
|---|---|---|
| `mute_mode` | `until_regression`, `forever` | How to mute the issue. |

**Response:**
```json
{"issue": { ...updated issue object... }}
```

---

#### PATCH /api/v1/issues/{id}/unmute

Remove the mute and return the issue to `unresolved`. No request body.

**Response:**
```json
{"issue": { ...updated issue object... }}
```

---

### Events

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/events/timeline

Error events per project over time, for the stacked chart on the Issues page. It
counts events with severity `ERROR`, `CRITICAL`, `FATAL`, `ALERT` or `EMERGENCY`, summed by
`sample_weight` so sampled events count at their full weight. The request's
project scope applies: with a session and no `X-BugBarn-Project` header the
result covers all projects, an API key or the header narrows it to one project,
and `X-BugBarn-Group` narrows it to the group's members. Results are cached for 30 seconds.

**Query parameters:**

| Parameter | Description |
|-----------|-------------|
| `range` | `24h` (default, 24 hourly buckets), `7d` (28 buckets of 6 hours) or `30d` (30 daily buckets). Any other value returns 400. |

Buckets are aligned to UTC and end at the current bucket, so the last bucket is
partial. Every bucket is present; a bucket without errors has an empty `counts` object.

`environment=<name>` counts that environment only. Events stored before BugBarn recorded the environment of each event count in every environment until retention removes them.

**Response:**
```json
{
  "range": "24h",
  "bucket_seconds": 3600,
  "buckets": [
    {"start": "2026-10-13T11:00:00Z", "counts": {}},
    {"start": "2026-10-13T12:00:00Z", "counts": {"web": 4, "api": 1}}
  ],
  "projects": [
    {"slug": "web", "name": "Web", "total": 4},
    {"slug": "api", "name": "API", "total": 1}
  ]
}
```

`projects` lists the projects with errors in the range, largest total first.

---

#### GET /api/v1/events/{id}

Fetch a single event by ID.

**Response:**
```json
{"event": { ...event object... }}
```

---

#### GET /api/v1/events/stream

Server-Sent Events (SSE) stream of live events as they are processed from the spool.

`environment` keeps only events whose `environment` attribute has that value.

See [SSE Endpoints](#sse-endpoints) for the stream format.

---

#### GET /api/v1/live/events

List recent events (polling alternative to SSE).

**Query parameters:**

| Parameter | Default | Description |
|---|---|---|
| `limit` | 50 | Maximum number of events to return. |
| `since` | — | RFC 3339 timestamp. Return only events received after this time. |
| `environment` | — | Only events whose `environment` attribute has this value. |

**Response:**
```json
{"events": [ ...event objects... ]}
```

---

### Releases

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/releases

List the scoped project's newest 200 releases, newest observed first. Each project keeps its newest 1000 release rows; the writer's hourly retention sweep deletes older ones.

**Query parameters:** `environment` (optional) keeps only the releases whose environment equals it, chosen from those 200.

**Response:**
```json
{"releases": [ ...release objects... ]}
```

---

#### POST /api/v1/releases

Create a release.

**Auth:** a session, or an API key of `ingest` or `full` scope. A bound `ingest` key posts markers for its own project only. When the project named in `X-BugBarn-Project` cannot be resolved, the marker is refused with a retryable `503` and nothing is stored. `notes` is cut to 2000 characters.

**Request body:**
```json
{
  "name": "v1.2.3",
  "environment": "production",
  "version": "1.2.3",
  "commitSha": "abc123",
  "url": "https://github.com/org/repo/releases/tag/v1.2.3",
  "notes": "Bug fixes and performance improvements."
}
```

**Response:**
```json
{"release": { ...release object... }}
```

---

#### GET /api/v1/releases/{id}

Fetch a single release.

---

#### PATCH /api/v1/releases/{id}

Update a release. Accepts the same fields as the create request (all optional).

---

#### DELETE /api/v1/releases/{id}

Delete a release.

**Response:**
```json
{"deleted": true}
```

---

### Alerts

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/alerts

List all alerts.

**Response:**
```json
{"alerts": [ ...alert objects... ]}
```

---

#### POST /api/v1/alerts

Create an alert.

**Request body:**
```json
{
  "name": "High error rate",
  "enabled": true,
  "severity": "error",
  "condition": "event_count_exceeds",
  "threshold": 10,
  "cooldown_minutes": 60,
  "webhook_url": "https://hooks.example.com/notify"
}
```

**Response:**
```json
{"alert": { ...alert object... }}
```

---

#### GET /api/v1/alerts/{id}

Fetch a single alert.

---

#### PATCH /api/v1/alerts/{id}

Update an alert. Accepts the same fields as the create request (all optional).

---

#### DELETE /api/v1/alerts/{id}

Delete an alert.

**Response:**
```json
{"deleted": true}
```

---

### Detection Rules

**Auth:** Session cookie or full-scope API key.

Detection rules turn infrastructure telemetry into issues in the telemetry project (`BUGBARN_TELEMETRY_PROJECT`, default `infra`). The built-in rules ship with the server. A stored rule with a built-in id replaces that rule, so you tune or disable a built-in by storing your own version of it. Any other id adds a custom rule. A change takes effect on the writer immediately and resets the counters of every rule.

#### GET /api/v1/detection/rules

List the effective rules: built-ins with overrides applied, then custom rules.

**Response:**
```json
{"rules": [{
  "id": "disk-full",
  "name": "Filesystem over 90% full",
  "enabled": true,
  "severity": "ERROR",
  "track": "metrics",
  "metric": "fs.*.used_pct",
  "op": "gt",
  "threshold": 90,
  "for": "10m",
  "cooldown": "6h",
  "builtin": true,
  "overridden": false
}]}
```

`builtin` says the id ships with the server; `overridden` says a stored version replaces it. Stored rules also carry `updated_at`.

Rule fields:

| Field | Applies to | Meaning |
|---|---|---|
| `track` | all | `security` (log records), `metrics` (host samples) or `heartbeat` (host silence) |
| `severity` | all | `INFO`, `WARNING`, `ERROR` or `CRITICAL` |
| `match` | security | list of `{field, op, value}`; ops `eq`, `ne`, `in`, `not_in`, `prefix`, `not_prefix`, `suffix`, `contains`; fields include `src_ip`, `host` (reporting node) and `request_host` (host the client asked for) |
| `group_by` | security | record fields that make up one group, e.g. `["src_ip"]` |
| `issue_by` | security | `day` files all groups of the rule under one issue per UTC day; counting and cooldown stay per group and each group is its own event. Empty (default) is one issue per group. The built-in `ssh-bruteforce` and `http-auth-denied` use `day` |
| `exclude` | security | list of `{field, op, value}`; a record matching any of them is not counted toward the threshold, but is counted in the `bugbarn.detect.excluded` metric and logged at debug. Empty by default |
| `threshold` | security, metrics | matching records per `window` (security) or the sample value limit (metrics) |
| `window` | security, heartbeat | counting window (security) or allowed silence (heartbeat) |
| `metric` | metrics | metric name glob, `*` matches any run of characters |
| `exclude_metric` | metrics | metric globs the rule skips. The built-in `disk-full` skips `/Volumes/Recovery` and the container bind mounts `/etc/*`, `/var/lib/vector` and `/var/log` |
| `op` | metrics | `gt` or `lt` |
| `per_core` | metrics | multiply the threshold by the host's core count |
| `for` | metrics | how long the value must stay past the threshold |
| `cooldown` | all | minimum time between two detections for one group |

Durations are strings like `"5m"` or a number of seconds.

**Heartbeat rules and stalled ingest.** With three or more known hosts, heartbeat rules raise nothing while even the most recently heard host is older than half the shortest heartbeat window: telemetry is then not reaching BugBarn. When reports arrive again, silence counts from that moment, as after a writer restart.

**Host roles.** The shipped rules skip this barn's laptops and CI minis (`MacBookPro.localdomain`, `MacBook-Pro-2.local`, `macbook-pro-2.ison-bass.ts.net`, `mini.localdomain`, `mini.local`, `e2e-check`) in `host-silent`, `load-high` and `disk-full`; the workstation data volume has `disk-full-ci-host` at 97.5%. For other host names, scope the rules per deployment with a stored override whose `match` holds a `host` condition:

| Role | Examples | `host-silent` | `load-high` | `disk-full`, `memory-low` |
|---|---|---|---|---|
| server | k3s1, k3s2, layer7-prod, ssd-wiebe | yes (`match` with `host in [...]`) | yes | yes |
| CI runner | the build mac-minis | no | no, load from CI jobs is expected | yes |
| laptop | developer machines | no, they sleep | no | yes |
| short-lived | e2e-check | no | no | no |

Use `in` for an include list on `host-silent` and `not_in` for an exclude list on `load-high` and `load-spike`. A new host follows the table: a machine that is meant to be always on and idle-ish is a server.

---

#### PUT /api/v1/detection/rules/{id}

Store a rule under `{id}`: an override for a built-in, or a custom rule. The body is a rule object; `id` may be left out and must match the path when given. An invalid rule gets `400` with the reason.

**Response:**
```json
{"rule": { ...rule object... }}
```

---

#### DELETE /api/v1/detection/rules/{id}

Delete the stored rule. A custom rule is removed; a built-in returns to its shipped definition. `404` when nothing is stored under `{id}`.

**Response:**
```json
{"deleted": true}
```

---

### Logs

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/logs

Query stored log entries.

**Query parameters:**

| Parameter | Default | Description |
|---|---|---|
| `level` | — | Minimum log level name to return: `trace`, `debug`, `info`, `warn`, `error`, `fatal`. |
| `q` | — | Full-text search query against log messages. |
| `limit` | 200 | Maximum entries to return (capped at 500). |
| `before` | — | Return entries with ID less than this value (pagination cursor). |
| `from` | — | Only entries received at or after this RFC 3339 time. |
| `to` | — | Only entries received before this RFC 3339 time. |
| `attr` | — | Attribute filter `key=value`, repeatable; all filters must match (AND). `key` is a top-level attribute of the entry. |
| `environment` | — | Only entries whose `environment` attribute equals this value (`production`, `staging`, `testing`, ...). The same as `attr=environment=<value>`. Entries without an `environment` attribute match no value. |

**Response:**
```json
{
  "logs": [ ...log entry objects... ],
  "next_cursor": 12345
}
```

Pass `next_cursor` as `before` in the next request to page backwards through older entries.

---

#### GET /api/v1/logs/histogram

Entry counts per time bucket and level over `from`..`to` (default: the last 24 hours), for the same filters as `GET /api/v1/logs` (`level`, `q`, `attr`, `environment`).

| Parameter | Default | Description |
|---|---|---|
| `bucket_seconds` | derived from the range | Bucket width. At most 200 buckets over the range, else `400`. |

**Response:**
```json
{"from": "...", "to": "...", "bucket_seconds": 300,
 "buckets": [{"start": "...", "counts": {"info": 12, "error": 1}}],
 "truncated": false}
```

`truncated` is true when the scan window (the newest 200000 log rows) starts after `from`, so older rows in the range are not counted.

---

#### GET /api/v1/logs/facets

Without `key`: the attribute keys present in the matching entries, most common first (up to 50). With `key`: the top 10 values of that attribute with their counts. Takes the same filters and time range as the histogram.

**Response:**
```json
{"key": "user", "items": [{"value": "u1", "count": 40}], "truncated": false}
```

---

#### GET /api/v1/logs/stream

Server-Sent Events (SSE) stream of live log entries as they are ingested.

See [SSE Endpoints](#sse-endpoints) for the stream format.

---

### Facets

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/facets

List all known facet keys.

**Response:**
```json
{"keys": ["environment", "severity", "release", "http.route"]}
```

---

#### GET /api/v1/facets/{key}

List all observed values for a given facet key.

**Response:**
```json
{"key": "environment", "values": ["production", "staging", "development"]}
```

---

#### GET /api/v1/surfaces

Issues seen per value of the `surface` event attribute (for example `wordpress`, `lightroom`, `mcp`) in the current project. Facets are an issue-level set, so the numbers count issues. Only issues last seen in the past 7 days are listed; `open` counts unresolved and regressed ones. The Issues page shows the same table as "By surface" for a single project and hides it when no issue carries a surface. When the project has a `funnelbarn_url`, each row gets a FunnelBarn link (see `PUT /api/v1/projects/:slug/funnelbarn`).

**Response:**
```json
{"surfaces": [{"surface": "wordpress", "issues_24h": 2, "issues_7d": 4, "open": 3}]}
```

`environment=<name>` counts only the issues seen in that environment.

---

#### GET /api/v1/environments

The environments the current project has issues for, newest activity first. Each row carries the issue count, the open count (unresolved and regressed) and the newest `last_seen` among its issues. The environment is the `environment` attribute SDKs send (facet `attributes.environment`) or the OpenTelemetry `deployment.environment` attribute (facet `environment`); an issue that carries both counts once. Facets are an issue-level set, so the numbers count issues. Issues stored before an SDK sent the attribute carry no environment and are not listed.

**Response:**
```json
{"environments": [{"environment": "production", "issues": 12, "open": 3, "last_seen": "2026-11-18T03:12:44Z"}]}
```

---

### Projects

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/projects

List all projects.

**Query parameters:**

| Name | Description |
|---|---|
| `usage` | Set to `true` to include `issue_count`, `event_count` and `log_count` on each project. |

Usage counts are opt-in because computing them aggregates the issues, events and log_entries tables in full. Callers that only need the project list should omit the parameter.

**Response:**
```json
{"projects": [{"id": 1, "name": "My App", "slug": "my-app"}]}
```

**Response with `?usage=true`:**
```json
{
  "projects": [{"id": 1, "name": "My App", "slug": "my-app",
                "issue_count": 12, "event_count": 3401, "log_count": 890}],
  "usage_available": true
}
```

The counts are served from a short-lived cache. `usage_available` is `false` when the aggregate could not be computed; in that case the three count fields are **absent** from every project. An absent count means "unknown" and must not be rendered as zero. `usage_stale: true` means the counts are real but came from a cached snapshot because a refresh failed.

`event_count` is the number of events *currently retained*. Events older than the retention window — the project's own `retention_days` when set, otherwise `BUGBARN_EVENT_RETENTION_DAYS` (default 30) — are expired, so this is a live count, not a lifetime total; lifetime counts live on each issue. Sampled events still count: this figure sums what each stored event stands for, not how many rows survived sampling.

Each project also carries `retention_days` (null when it inherits the deployment window) and `sampling_mode` (`""` inherit, `"on"`, `"off"`), and the response carries a `defaults` object with the `retention_days` and `sample_after` an unset project inherits.

Each project also carries `funnelbarn_url`, the FunnelBarn page its "By surface" rows link to (`""` when unset).

---

#### PUT /api/v1/projects/:slug/funnelbarn

Set the FunnelBarn page the project's "By surface" rows link to. BugBarn only renders a link: it never calls FunnelBarn and stores no key for it. Send an empty `funnelbarn_url` to clear it. The value must be an absolute `http` or `https` URL without credentials, at most 2048 characters. `{surface}` in the URL is replaced by each row's surface name (URL-encoded); a URL without it is used as is for every row. FunnelBarn's funnels page opens one group of a breakdown from `?funnel=<id>&breakdown=<property>&group=<value>`, so a row links to its own surface with `group={surface}`.

**Request body:**
```json
{"funnelbarn_url": "https://funnelbarn.example/funnels/PROJECT_ID?funnel=FUNNEL_ID&breakdown=signup_surface&group={surface}"}
```

**Response:**
```json
{"ok": true, "funnelbarn_url": "https://funnelbarn.example/funnels/PROJECT_ID?funnel=FUNNEL_ID&breakdown=signup_surface&group={surface}"}
```

`400` for a value that is not an allowed URL, `404` for an unknown project.

---

#### GET /api/v1/projects/:slug/silence-watch

Read whether the silence rules watch the project. The response is `{"silence_watch": ""}` for a watched project and `{"silence_watch": "off"}` for one that is opted out. `404` for an unknown project.

---

#### PUT /api/v1/projects/:slug/silence-watch

Opt a project out of the silence rules, or back in. Use `off` for a project that was shut down on purpose or that only exists for tests; the rules then skip it and file nothing. An empty value watches it again.

**Request body:**
```json
{"silence_watch": "off"}
```

**Response:**
```json
{"ok": true, "silence_watch": "off"}
```

`400` for any value other than `""` and `off`, `404` for an unknown project.

---

#### POST /api/v1/projects

Create a project.

**Request body:**
```json
{"name": "My App", "slug": "my-app"}
```

**Response:**
```json
{"project": {"id": 1, "name": "My App", "slug": "my-app"}}
```

A name or slug that ends in an environment (`-prod`, `-production`, `-staging`, `-test`, `-testing`, `-dev`, `-e2e`) is refused with `400` and a message pointing at the environment field. A project is one product; send the environment with each event (SDK option `environment`, or `deployment.environment`).

---

#### POST /api/v1/projects/:slug/merge

Merge the project `:slug` into another project. The source project's data moves to the target, the source slug becomes an alias that still routes SDK traffic to the target, and the source project is deleted.

**Request body:**
```json
{"target": "bugbarn", "environment": "staging"}
```

`environment` is optional. When it is set, the source rows that name no environment get it: issues receive the `attributes.environment` facet, releases the environment column and log entries the `environment` attribute. Rows that already name an environment keep it. Event payloads are not rewritten. The value is 1 to 64 letters, digits, dots, underscores or hyphens; anything else is refused with `400` and nothing merges.

**Response:**
```json
{"ok": true}
```

---

#### POST /api/v1/projects/:slug/archive

Archive a project that stopped receiving data. The project must have received no event, log line or page view for 7 days; otherwise the call is refused with `409`. Archived data stays readable, and the project drops out of `GET /api/v1/projects` unless `include_archived=true` is passed.

**Response:**
```json
{"ok": true, "last_event_at": "2026-11-01T10:00:00Z"}
```

`last_event_at` is the time of the project's last event, log line or page view (`null` when it never had one). The server logs it with the archive.

#### POST /api/v1/projects/:slug/unarchive

Return an archived project to active. Answers `404` when the project is not archived.

---

### Key Requests

An agent that needs a key for an existing project asks for one, and an admin approves it. The two `setup` routes need no credentials and are rate limited per IP address (`429`).

#### POST /api/v1/setup/{slug}/key-requests

Open a request. The project must exist and be active (`404` otherwise).

**Request:**
```json
{"label": "my-org/my-repo production"}
```

`label` is required, 1 to 100 printable characters, and is shown to the admin. A project holds at most 10 pending requests (`409`).

**Response (`202`):**
```json
{"id": "...", "pollSecret": "...", "status": "pending", "expiresAt": "2026-01-02T00:00:00Z"}
```

#### GET /api/v1/setup/{slug}/key-requests/{id}

Poll a request. Send `pollSecret` in the `X-BugBarn-Poll-Secret` header. A wrong secret, id or slug answers `404`.

The answer is `{"status": "pending"}` or `{"status": "denied"}` while there is no key. The first poll after an approval answers `{"status": "approved", "apiKey": "..."}`; every later poll answers `{"status": "claimed"}`. A request expires 24 hours after it was opened and then answers `410` with `{"status": "expired"}`. The key has the `ingest` scope.

#### GET /api/v1/key-requests

**Auth:** Session cookie, or an API key of `full` or `read` scope.

List the pending requests under `keyRequests` (`id`, `projectId`, `project`, `label`, `status`, `createdAt`, `expiresAt`).

#### POST /api/v1/key-requests/{id}/approve and /deny

**Auth:** Signed-in admin session. An API key of any scope is refused with `403`.

**Response:**
```json
{"ok": true}
```

---

### API Keys

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/apikeys

List all API keys. The plaintext key value is never returned; only metadata is shown.

**Response:**
```json
{
  "apiKeys": [
    {
      "id": 1,
      "name": "production-sdk",
      "projectId": 1,
      "scope": "ingest",
      "createdAt": "2026-01-01T00:00:00Z",
      "lastUsedAt": "2026-04-26T10:00:00Z",
      "environment": "staging"
    }
  ]
}
```

`environment` is present only on a key that is bound to one.

---

#### PUT /api/v1/apikeys/{id}/environment

Bind a key to an environment. Events and log lines sent with a bound key are stored with that environment, whatever the sender wrote. A key without one keeps the sender's value. Releases and page views keep what they send. The name is 1 to 64 letters, digits, dots, underscores or hyphens; an empty string releases the key. A project merge with an environment binds the source project's unbound keys.

**Request:**
```json
{"environment": "staging"}
```

**Response:**
```json
{"id": 1, "environment": "staging"}
```

---

#### DELETE /api/v1/apikeys/{id}

Delete an API key by its numeric ID. Deleting a project's setup key revokes it: the key stops working and no row comes back. An agent then asks for a new key through `POST /api/v1/setup/{slug}/key-requests`.

**Response:**
```json
{"deleted": true}
```

#### POST /api/v1/apikeys/revoke-setup

Revoke the setup key of a slug, also when it has no row in the list. Requires a signed-in session; an API key of any scope is refused. Revoked setup keys are listed under `revokedSetupKeys` in `GET /api/v1/apikeys`.

**Request:**
```json
{"slug": "my-project"}
```

**Response:**
```json
{"revoked": true}
```

---

### Settings

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/settings

Return current instance settings as a key-value map.

**Response:**
```json
{"settings": {"some_key": "some_value"}}
```

---

#### PUT /api/v1/settings

Update one or more settings.

**Request body:**
```json
{"some_key": "new_value"}
```

**Response:**
```json
{"settings": {"some_key": "new_value"}}
```

---

### Source Maps

**Auth:** Session cookie or full-scope API key.

#### GET /api/v1/source-maps

List uploaded source maps.

**Response:**
```json
{"sourceMaps": [ ...source map objects... ]}
```

---

#### POST /api/v1/source-maps

Upload a source map file. Uses `multipart/form-data`.

**Form fields:**

| Field | Description |
|---|---|
| `bundle_url` | URL of the JavaScript bundle this map corresponds to. |
| `release` | Release name or version string. |
| `dist` | Optional distribution identifier. |
| `source_map` | The source map file (`.map`). |

---

#### DELETE /api/v1/source-maps/{id}

Delete a source map by ID.

**Response:**
```json
{"deleted": true}
```

---

## SSE Endpoints

Two endpoints stream data using [Server-Sent Events](https://developer.mozilla.org/en-US/docs/Web/API/Server-sent_events):

- `GET /api/v1/events/stream` — live error events
- `GET /api/v1/logs/stream` — live log entries

### Stream Format

Each message is a standard SSE frame with a `data` field containing a JSON-encoded object:

```
data: {"id":1,"message":"Database connection failed","level":"error",...}

data: {"id":2,"message":"Order placed","level":"info",...}

```

Keep-alive comments are sent every 15 seconds to prevent proxy timeouts:

```
:

```

### Reconnection

The browser's `EventSource` API reconnects automatically on disconnect. To avoid re-displaying events already seen, track the last received event ID and use the `since` parameter on `GET /api/v1/live/events` (the polling alternative) when reconnecting.

### Project Filtering

SSE streams respect the `X-BugBarn-Project` header. Omitting the header streams events from all projects (session auth only).

---

## Event Payload

The full shape of the JSON body for `POST /api/v1/events`:

```json
{
  "timestamp": "2026-04-26T10:30:00.000Z",
  "severityText": "error",
  "body": "Something went wrong",
  "exception": {
    "type": "TypeError",
    "message": "Cannot read property 'x' of undefined",
    "stacktrace": [
      {
        "function": "processOrder",
        "module": "orders",
        "filename": "orders.js",
        "lineno": 42
      }
    ]
  },
  "attributes": {
    "http.route": "/api/orders",
    "http.method": "POST",
    "http.status_code": "500",
    "environment": "production",
    "release": "v1.2.3"
  },
  "resource": {
    "service.name": "api",
    "host.name": "web-01"
  },
  "user": {
    "id": "usr_123",
    "email": "user@example.com",
    "username": "johndoe"
  }
}
```

| Field | Type | Description |
|---|---|---|
| `timestamp` | RFC 3339 string | When the event occurred. |
| `severityText` | string | Severity level: `trace`, `debug`, `info`, `warn`, `error`, `fatal`. |
| `body` | string | Human-readable event message. |
| `exception` | object | Optional. Exception details. |
| `exception.type` | string | Exception class name. |
| `exception.message` | string | Exception message. |
| `exception.stacktrace` | array | Stack frames. Each frame may include `function`, `module`, `filename`, `lineno`, `colno`. |
| `attributes` | object | Arbitrary key-value metadata. Values used for faceting and filtering. |
| `resource` | object | Resource attributes describing the originating service or host. |
| `user` | object | Optional. User context: `id`, `email`, `username`. |

All top-level fields except `body` are optional. Ingest accepts any JSON object — unrecognised fields are stored and surfaced in the UI.

---

## Log Entry Payload

The shape of each entry in `POST /api/v1/logs`:

```json
{
  "time": 1777199400000,
  "level": "error",
  "level_num": 50,
  "message": "Database connection failed",
  "data": {
    "host": "db.internal",
    "retries": 3
  }
}
```

| Field | Type | Description |
|---|---|---|
| `time` | integer | When the log entry was produced, in epoch milliseconds. Without it, or in any other form (an RFC 3339 string, or a `timestamp` field, which is kept as data), the entry takes the time BugBarn received it. |
| `level` | string or integer | Level name (`trace`, `debug`, `info`, `warn`, `error`, `fatal`, any case) or a Pino numeric level (10, 20, 30, 40, 50, 60). Defaults to `info`. |
| `level_num` | integer | Kept as data; the level is read from `level` only. |
| `message` | string | Log message text. Also accepted under the key `msg` (Pino convention). |
| `data` | object | Arbitrary additional structured fields. |

The log ingest endpoint also accepts raw [Pino](https://getpino.io) JSON output (where `msg` is the message key and `time` is epoch milliseconds) — both via `application/json` with a `{"logs":[...]}` wrapper and via `application/x-ndjson` line-by-line.
