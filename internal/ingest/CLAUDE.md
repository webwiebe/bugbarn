# The ingest write path

Covers `ingest`, `ingestproc`, `ingesthealth`, `ingestresp`, `queue`, `spool`, `worker`,
`mutqueue` and `logparse`. Wiring is in `cmd/bugbarn/run_writer.go` (single-process and writer; `run` in `main.go` calls its phases)
and `cmd/bugbarn/reader.go` (reader). Both roles share the reporting start, the HTTP stack, the listener and the exit flush in `cmd/bugbarn/role_common.go`.

## Roles

`BUGBARN_MODE` picks the role (`internal/config`):

- `""` (single-process) and `"writer"` wire identically: read-write store, file spool,
  legacy spool worker, Redis consumer when `BUGBARN_REDIS_QUEUE_URL` is set, retention,
  digest, analytics rollup, WAL checkpoint.
- `"reader"` opens the store read-only and never writes SQLite. `BUGBARN_WRITER_URL` is
  required. Every non-GET request it cannot answer from the read store (issue mutations,
  releases, login/logout, session writes) is proxied to the writer by `writeforward.Proxy`.

Production runs one writer and several readers on the same PVC; see `deploy/CLAUDE.md`.

## Reader to writer handoff

Events, logs, Alertmanager webhooks and analytics collect arrive at a reader. What
happens next is fixed at startup:

| `BUGBARN_SPOOL_DIR` set? | `BUGBARN_REDIS_QUEUE_URL` set? | Path |
|---|---|---|
| no | any | Synchronous proxy to the writer (`writeforward.Proxy`, 30s). A writer outage returns a plain 502. |
| yes | no | Append to the reader's `forward.ndjson`, reply 202, drain by POSTing to `BUGBARN_WRITER_URL` (`writeforward.Spool`). |
| yes | yes | Same append and 202, drain by `LPUSH` to the Redis list `bugbarn:write-queue` (`queue.Publish`). |

The reader only gets a spool when `BUGBARN_SPOOL_DIR` is set explicitly in the
environment; the config default is not writable in the container.

The reader's disk spool is the durability anchor in both drained modes. Its cursor
advances only after a successful publish or POST, so a Redis or writer outage backs the
spool up without loss. There is no runtime switch between Redis and HTTP.

In Redis mode only `/api/v1/events` and `/api/v1/logs` map to queue kinds. Alertmanager
envelopes are expanded to one event per alert before publishing; analytics collect is
dropped with a warning.

## Writer side

Two consumers persist events. Both call `ingestproc.Processor.PersistRecord`: parse
(`worker.ProcessRecordCtx`), project resolution, holding for a pending project,
symbolication, `storage.PersistProcessedEvent` and the domain event. Each rule exists once
there. The consumers keep only their delivery policy:

- **Legacy file-spool worker** (`internal/worker/spool_worker.go`, 1s tick). Drains
  `internal/mutqueue` first, then `ingest.ndjson` from its cursor. Used by direct writer
  ingest, HTTP-mode reader replays, Alertmanager and `POST /api/v1/releases`. A transient
  outcome (database busy or locked, or an expired deadline) stops the batch and retries on
  the next tick without spending the retry budget; other failures retry 3 times, then go
  to `deadletter.ndjson`. A held outcome advances the cursor like a success. Retries log at
  WARN and only the dead letter logs at ERROR. It opens spans (`worker.ResolveProject`,
  `worker.Symbolicate`, `worker.Persist`) through `Processor.SetTracer`; the Redis consumer sets none.
- **Redis consumer** (`internal/ingestproc`, spec 007). `BLMOVE`s each entry into the
  writer's processing list (`bugbarn:write-queue:processing:writer`), runs `PersistRecord`
  with up to 5 retries on transient errors, and acks with `LREM` once every item has a
  final disposition. A non-transient failure drops the item and acks. On start, and after
  a failed read, it moves the processing list back to the write queue. Delivery is
  at-least-once: a writer killed after its commit and before the ack stores that entry
  again on the next start (bugbarn#257). On shutdown the unfinished tail is pushed back
  and the entry acked; if that push fails, the whole entry replays. A failed queue call
  logs at WARN, because the entry replays and nothing is lost, and the third failure in a
  row logs one ERROR for the outage (`consumerErrorAfter`); a good read resets the count
  (bugbarn#276, after one lossless BLMOVE timeout filed BS2-163). Honours pending projects: with
  `BUGBARN_AUTO_APPROVE_PROJECTS` off, events for an unapproved project are stored via
  `HoldEvent` and replayed by `ingestproc.Replayer` on approval.

A change to what happens to a record belongs in `Processor.PersistRecord` and reaches both
consumers. A change to retries, acks, the cursor or the dead letter belongs to one consumer.
The pipeline lives in `ingestproc` because `storage` imports `worker`, so `worker` cannot
hold anything that needs `storage`. The spool worker therefore takes the pipeline and the
issue store as interfaces (`worker.RecordPersister`, `worker.IssueMutator`);
`cmd/bugbarn/spool_worker.go` adapts `ingestproc.Processor` to the first, and `*storage.Store`
satisfies the second. `cmd/bugbarn/worker_once.go` (`replayPending`) stays in `cmd` because it
calls `ingestproc` directly and returns the CLI summary. `storage.IsTransient` is the one rule for a retryable
write failure, by SQLite result code and not by error text.

Direct log ingest on the writer skips the spool and inserts synchronously.
`internal/logparse` parses pino-style bodies for both the HTTP endpoint and the consumer.

`internal/mutqueue` (writer only) is the fallback for admin issue mutations: the handler
tries the store for 5s, then appends to `mutations.ndjson` and returns 202
`{"queued":true}`. `Drain` claims the file as `mutations.processing.ndjson` and writes a
byte-offset cursor after each handled line, so a failed drain resumes after the last
applied mutation. A line that does not parse goes to `mutations.deadletter.ndjson` with
one ERROR log.

A record with no project slug belongs to the default project. A record whose slug cannot
be resolved (store error) is a failure, never filed under the default project: transient
causes retry, others count as persist errors.

## Response contract (`ingestresp`)

SDKs decide whether to retry from the status and body alone:

- 202 `{"accepted":true,"ingestId"}` (empty id on readers)
- permanent, do not retry: 400 `malformed_payload`, 401 `unauthorized`, 403 `forbidden`, 413 `payload_too_large`
- transient, retry: 429 `spool_full`, 503 `ingest_unavailable`, with `Retry-After: 1`

`ingest.Handler` runs `normalize.Validate` before replying, so a 202 means the payload
will parse. The reader's spool forwarder does the same for events and for JSON log bodies
(`logparse.DecodeJSONBody`: a `logs` array, #263). Known exceptions still answer outside the contract: route-level API-key checks
(plain 401), a reader log without a project (plain 400) and `writeforward.Proxy`. The proxy
answers 503 `ingest_unavailable` only when the dial failed (the writer cannot have seen the
request) and a plain 502 for anything after a connection existed, so an SDK retry never
duplicates an event. Each failure is logged at warn and tagged on the span with
`forward.error_class` (dial, eof, reset, timeout, canceled, other).
Use `ingestresp` for any new ingest response.

## Check-ins while the writer is down (#319)

A reader tries the writer for 2 s (`forwardOrQueueCheckIn`, `internal/api/checkin_queue.go`), then puts
the check-in on the write queue as `queue.KindCheckIn`; `Item.ReceivedAt` is the check-in time. Storage
ignores a check-in older than the monitor's last one, so a late one never moves a monitor back.

## Foreign project header (#235)

`CheckAPIKey` counts requests where a bound, non-full-scope key names another project in
`X-BugBarn-Project` (`bugbarn.ingest.foreign_project_header`, plus one info log per
key-project/header-project pair). Wired in both entrypoints through `SetProjectSlugResolver`.
The first sighting of each pair is also shipped to the self-report project's log store through
`SetForeignHeaderShipper` (`selflog.LogShipper`, `cmd/bugbarn/selfship.go`), tagged with `pod` and
`component`, so `bb logs --project bugbarn --query "another project"` counts hits over days and
across rollouts. It needs `BUGBARN_SELF_ENDPOINT` and `BUGBARN_SELF_API_KEY`, and drops the line when
the shipper is busy or the send fails.
`requireIngestKey` (`internal/api/keycheck.go`) refuses those requests with 403 `forbidden`
on events, logs, Alertmanager and check-ins, the way `internal/api/keybind.go` refuses them on
the authenticated routes, release markers included. A slug no project has is refused too: a
bound key never creates a project. Full-scope and unbound keys still route by the header. The
counter keeps counting the refused requests.

## Setup keys

A setup key is derived from the session secret and the slug, so the fallback in
`CheckWithSetupFallback` accepts it with or without an `api_keys` row. A row in
`setup_key_revocations` ends it; `DELETE /api/v1/apikeys/{id}` on a setup key's row and
`POST /api/v1/apikeys/revoke-setup` both write one. The check runs after the HMAC matched,
on every fallback request, and a failed read answers the retryable 503.

## Stall detection (`ingesthealth`)

Runs in every role. Every 60s it samples `MAX(received_at)` of events, Redis `LLEN`
(entries are batches of up to 500 items), the oldest queued entry (`LINDEX -1`) and the
WAL file size:

- stale last event with a known queue depth of 0 is idle and healthy
- stale with depth > 0 is unhealthy only when the queue is not draining: the oldest entry
  is the one the previous sample saw, or it has waited longer than the stale threshold
  (FR-711 in spec 007). The queue also carries log, security and metrics batches, so
  depth alone reads a quiet instance as stalled (#301)
- stale with no queue (monolith) is unhealthy
- depth above 50,000 is always unhealthy
- writer spool backlog (`spool.ReadBacklog`: unprocessed bytes after the cursor, in the
  rotated segment being drained plus the active segment) with the cursor not moved for
  30 minutes (`SpoolStallAfter`) is unhealthy; an empty spool is healthy however old the
  cursor is
- WAL size only logs a warning

The Redis consumer persists without touching the writer spool, so a stalled spool worker
leaves the queue depth at 0 (#95). The spool check covers it. "Cursor not moved" is the
newer of `cursor.json`'s mtime (rewritten after every record) and the monitor's last
sample that found the spool empty or its first sample, so neither an idle instance nor a
reader that restarted during a rollout counts hours of idle time as stall. The writer and
the monolith read their own `BUGBARN_SPOOL_DIR`; readers read the writer's spool on the
shared volume through `BUGBARN_WRITER_SPOOL_DIR` (read-only) and skip the check when it
is unset or unreadable.

A verdict only counts once it holds for 3 consecutive samples (`ConfirmSamples`); until
then the sample logs at WARN and the snapshot stays healthy. The queue is briefly stuck
during every rollout (the writer restarts, the readers keep queueing), and production can
go 30 minutes without an error event. One sample of that paged as BS2-107.

Unhealthy makes `/api/v1/health?detail=true` return 503, logs a throttled ERROR, and
notifies out of band (`BUGBARN_INGEST_ALERT_WEBHOOK_URL`, `BUGBARN_INGEST_ALERT_EMAIL`).
The out-of-band path exists because self-reporting goes through the pipeline that has
stalled. Notifier failures log at WARN for the same reason.

One recent event hides a large backlog from the staleness check. Judge a backlog by
queue depth.

## Queue stalls (spec 007 FR-720 to FR-723)

The Redis node's disk stalls now and then, up to 5 s. `internal/queue` retries every
non-blocking command 4 times (2 s, 4 s, 8 s apart) on a transient error, with a 6 s client
timeout. `Reserve` and `Consume` are not retried there: the consumer replays its processing
list before it reserves again, and a retry would skip that. Each attempt feeds
`bugbarn.queue.op.duration`, `.timeouts`, `.stalls` and `.retries` (`stall.go`); a process logs
one ERROR an hour (`write queue stalls are out of hand`) when a command still fails after its
fourth attempt or more than 10 attempts time out within an hour. A stall a retry absorbs stays
a counter (BUG-173).
`queue.SetRetry(1)` turns the retry off for tests that count failures.

## One receive path

`ServeHTTP` and `ServeAlertmanagerHTTP` share `readAuthorizedBody` (wired handler, POST,
API key, size limit). Each refusal there records its outcome on `bugbarn.ingest.received`
and the span; the entry points record what happens after the read. A new ingest entry point
calls it instead of copying the checks (#270). Every refusal goes through `refuse` and every
202 through `accept` (`handler.go`), which count the outcome and write the response; copy
neither (H68).

## Key environment (#282)

A key bound to an environment overrides the payload's environment. Queue items carry no
key, so the stamp has to happen where the key is checked: the ingest and log handlers
(single process, and the writer on the HTTP replay path) and the reader's spool before it
publishes to Redis (`writeforward/key_environment.go`). A new ingest path that accepts
events or logs stamps there too. A failed key lookup on the reader keeps the record in
the spool.
