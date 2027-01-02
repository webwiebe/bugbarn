# storage: the SQLite layer

One SQLite file, one `Store`. `Store` is a facade that embeds a domain store per model
(`IssueStore`, `EventStore`, `LogStore`, ...) over a shared `core` (`types.go`). Services
should depend on a domain store or a narrow interface over one.

## Errors stop here

Wrap every DB error before it leaves this package, with `wrapErr` / `wrapNotFound`
(`errors.go`):

- `sql.ErrNoRows` becomes `apperr.NotFound`
- a UNIQUE violation becomes `apperr.Conflict`
- SQLITE_BUSY and SQLITE_LOCKED (including extended codes) become `apperr.Busy`, which the
  API answers with 503 and Retry-After
- anything else becomes `apperr.Internal`

Never return `sql.ErrNoRows`, a `*sqlite.Error` or a raw driver error. Services and the API
map on `apperr` codes; a raw error surfaces as a 500. `IsDatabaseLocked` and
`IsTransient` (busy, locked or an expired deadline) are the exported checks for retry
decisions in the ingest consumers and the log service. They match on `apperr.ErrBusy` or
the driver result code through `sqlitedb.IsBusy`, never on error text.

This package does not log as a rule. The existing `slog` calls are best-effort side paths
(driver registration, the background fingerprint migration, regression bookkeeping). Do
not add new ones; return an error and let the service log it.

## Connections and roles

- `Open` (single-process and writer): a write pool with `SetMaxOpenConns(1)` and
  `_txlock=immediate`, plus a read pool of 4. Runs goose migrations from
  `migrations/*.sql` (embedded) and starts the background fingerprint migration (see
  `internal/fingerprint/CLAUDE.md`).
- `OpenReadOnly` (reader pods): read pool only, `mode=ro`, no migrations. Write methods
  fail because `db` is nil. Readers share the writer's file on the same PVC.

The generic SQLite plumbing lives in `internal/sqlitedb`, shared with `internal/telemetrydb`
(security.db, metrics.db): driver registration and names, the read-only recovery driver,
`IsReadonlyRecovery` and the WAL checkpoint mechanics that work on a `*sql.DB`. `storage`
keeps what is specific to bugbarn.db: the DSNs, pools, migrations, `RunPeriodicCheckpoint`
and `FinalCheckpoint` as thin methods over `sqlitedb`, and the `CheckpointPolicy`,
`WALFileSize` names that `cmd/bugbarn` uses (aliases in `wal.go`). Put new driver or
checkpoint code that any SQLite file could use in `sqlitedb`.

The single write connection is shared by ingest, retention, log trimming, admin mutations
and the WAL checkpoint. A slow write statement stalls all ingestion. A per-insert
`COUNT(DISTINCT ...)` once cost 46s per event this way; keep hot-path writes to indexed
point lookups.

## WAL

`sqliteDSN` sets `journal_mode(wal)` and `wal_autocheckpoint(0)`. `RunPeriodicCheckpoint`
(`wal.go`, running `sqlitedb.RunPolicyLoop` in `internal/sqlitedb/checkpoint.go`; writer only, every `BUGBARN_WAL_CHECKPOINT_INTERVAL_SECONDS`) is the
sole checkpointer. It runs PASSIVE on most ticks and TRUNCATE every
`BUGBARN_WAL_TRUNCATE_EVERY`-th tick (`CheckpointPolicy`), with a bounded retry per tick.
Reader pods hold snapshots continuously, so PASSIVE alone never resets the WAL file; the
TRUNCATE tick must stay. A TRUNCATE attempt waits for readers at most
`BUGBARN_WAL_TRUNCATE_BUSY_TIMEOUT_MS` (default 1s, not the connection's 10s) because it
holds the single write connection while it waits (bugbarn#236). After 3 consecutive
blocked TRUNCATE ticks with a WAL over 64 MiB, one TRUNCATE waits 15s (the backstop), and
every tick logs `wal checkpoint` with its result. Do not add a second
checkpointer, and keep WAL mode: the readers depend on it.

The write pool opens on `sqlitedb.WriteDriverName` (`internal/sqlitedb/hold_driver.go`), which
records how long each borrower keeps the single write connection in the histogram
`bugbarn.db.write.hold` (ms), labeled `first_stmt` with the verb and table of its first
statement ("update monitors"). A borrow is recorded when the next one takes the connection
over, and it ends at the last statement, the last row read or the commit. The pool wait
counters say that writes queue; this says behind whom (#300). A borrow of 250 ms or more
is also logged at Warn (`slow write connection hold`) with its statement count and its first
and last statement text. A borrow is labeled by its first statement, so "select issues" is
the event-persist transaction (`upsertIssue`), not a read. The writer records API key
uses in memory and writes them in one transaction every 30 s (`batchedKeyTouch` in
`cmd/bugbarn/auth.go`), as the readers do; one UPDATE per request had made it the most
frequent borrower.

Reader pods mount the volume read-only, so a reader holds the `-shm` file read-only. When
the wal-index header there needs recovery, only the writer can rebuild it, and until its
next write every read on the reader fails with `SQLITE_READONLY_RECOVERY` (264).
`OpenReadOnly` therefore opens its pool on a driver (`sqlitedb.ReadOnlyDriverName`, `internal/sqlitedb/readonly_driver.go`) that retries
every query and prepare on 264 three times (`retryReadonlyRecovery` in `internal/sqlitedb`, 175 ms in all),
counts the outcome in `bugbarn.storage.readonly_recovery` and puts the WAL's size and
age on a span event (#242, #261). SQLITE_READONLY_CANTINIT (1288), a reader that cannot
initialize the wal-index, is the same state and takes the same path (#268), and so is
SQLITE_PROTOCOL (15, "locking protocol"), a reader that lost the wal-index lock race to
the writer (#275). A 264, 1288 or 15 that outlasts the retries becomes `apperr.Unavailable` (503) in `wrapErr`. Do not add per-call retries; the driver covers every read.

`internal/sqlitedb/readonly_recovery_process_test.go` reproduces the state: a reader in a child process,
opened with `readonly_shm=1` (a file mode would not hold, since CI runs the tests as
root), reads once; the test zeroes the header and the reader's
next read gets 264. The reader must be a separate, long-lived process. A reader in the
writer's process shares the writer's shm mapping, and a connection opened after the
header was zeroed does not hit 264.

## Free space

bugbarn.db was created with `auto_vacuum=NONE`, so rows the retention sweep deletes leave
freelist pages and the file never shrinks. `Compact` (`compact.go`) rewrites the file once
in `auto_vacuum=INCREMENTAL` mode; after that the checkpoint loop runs
`PRAGMA incremental_vacuum` on every tick and freed pages go back to the volume. The
writer runs it at start when `BUGBARN_COMPACT_ON_START=true` (testing and staging), and
skips it when live data exceeds `BUGBARN_COMPACT_MAX_LIVE_BYTES` (default 1 GiB), since
VACUUM holds the write connection. The same switch deletes the `.bugbarn.db-litestream`
shadow directory Litestream left behind.

## Project-owned tables

`projectTables` (`project_tables.go`) names every table with a `project_id` column, once, in
delete order (children first) with a merge mode: move, move the rows the target lacks, or
drop with the source. `DeleteProject` and `MergeProjects` both walk it, and
`TestProjectTablesCoverEverySchemaTable` fails when a migration adds a table the list lacks.
A new table with `project_id` gets an entry in the same PR. `api_keys.project_id` has no
ON DELETE action, so a key left behind blocks the delete of its project (#270).

## Migrations

`migrations/NNNNN_name.sql`, goose format, applied on writer start before the pod is
ready. Production's database is over 10 GB: an index build or table rewrite takes minutes,
and the startupProbe budget (600s) is the ceiling. Measure a new migration against a
realistic copy and state its cost in the PR.

A migration runs before the writer listens, so writes wait for it (#319). A migration after
00040 may not build an index on `events`, `log_entries`, `event_facets`, `issues` or
`analytics_pageviews`, or rewrite their rows (`TestNewMigrationsDoNoSlowWorkOnLargeTables`).
Put the index in `deferredIndexes` (`deferred_indexes.go`), which builds it after start, and
backfill in batches as `backfillIssueSeverity` does.

## Timestamps are text

Timestamp columns are TEXT, and SQLite compares them as strings. Write every time
parameter and value through `formatTime`: UTC with a nine-digit fraction, so string order
is time order (#253). `time.RFC3339Nano` trims trailing zeros and sorts wrong inside one
second; `time.RFC3339` drops the fraction and sorts wrong against stored fractions. Rows
written before #253 keep the trimmed form and `parseTime` reads both. Against those rows
`<` and `>` stay correct across seconds, and `=` does not match, which is why migration
00026 rewrote `monitors.last_checkin_at` for `MarkMonitorMissed`. A new `=` match on a
timestamp column needs the same rewrite or a match on the parsed time.

## Query plans over timings

Several indexes exist only so a query can be answered index-only (`00011`, `00012`,
`00015`). Changing a query shape, for example `COUNT(*)` to `SUM(col)` or dropping an
`ORDER BY` column, can silently fall back to a table scan. Tests that guard these assert
on `EXPLAIN QUERY PLAN` output (`COVERING INDEX`); follow that pattern rather than
asserting a duration.

The all-projects open issue list (`GET /api/v1/issues` without a project) reads
`idx_issues_open_cover` (00031), a partial expression index in the list's own order: regressed
first, then `last_seen DESC, id DESC`, followed by every column the list reads. The older
`idx_issues_open_list` (00030) and `idx_issues_open_order` (00028) were dropped by 00033;
`openOrderIndexInUse` still picks the best one the schema has, for a reader that runs before the writer's migrations. The query
names the index (`INDEXED BY`), because without table statistics the planner prefers
`idx_issues_status_regression`, and then sorts every open issue. `listShape.usesOpenOrderIndex` limits the hint
to the one query shape the index serves, and a missing index leaves the hint out (a reader can run
newer code than the writer's migrations).

The list without a status filter (`status` empty or `all`, no project, group or facet, default order) reads
`idx_issues_last_seen_cover` (00032): `last_seen DESC, id DESC` and the same list columns, over every status. Without
it the planner scans the `(project_id, fingerprint)` unique index, reads every issue's table row and sorts them in a
temporary b-tree (1.1 to 4.1 s in production after v0.236.406). `listIndexHint` (`issues_list_index.go`, which holds every list-index name and rule, including `listShape`, which reads the filter once for the order, the status condition, the hint and the span label) picks the
index per query shape and leaves the hint out when the schema lacks it. The open list of one project reads
`idx_issues_project_open_cover` (00033: `project_id`, the open order, the list columns). Other shapes (`resolved`, `muted`,
`regressed`, a group, `first_seen` or `event_count` order) still use the status or project indexes and a
temporary b-tree; give one its own covering index when production traces show it slow. Each covering index is
rewritten on every event of an issue, so add one per measured shape, not per possible shape.

The list columns live in the index on purpose. `representative_event_json` spills to overflow
pages, and a column behind it in the row (`first_release`, `severity`, anything `ALTER TABLE`
added) is read by walking the whole overflow chain; the table row itself is one random page per
row. In a test with 40 KB event blobs, 101 rows cost 1,020 page reads from the table, 111 with
`first_release` and `severity` indexed, and 3 with every list column indexed; on a cold production
cache that was 330 to 560 ms. A column the list starts to read belongs in this index, and
`TestOpenListIndexCoversTheListColumns` lists them. The one column left out is the event blob, read
only for a row whose `severity` the backfill has not set (`COALESCE` stops at the first value).
Keep the covering columns narrow: the index entry is rewritten on every event of an issue, since
`last_seen` moves.

List and count spans carry `db.acquire_ms`, `db.prepare_ms`, `db.first_row_ms` and the pool state
(`queryTimed`, `query_timing.go`): the driver's own span ends before SQLite runs the statement, so
the step cost shows only in `first_row_ms`. `db.plan` holds the statement's query plan.

The index expression and `listShape.orderBy` must stay identical;
`TestOpenIssueListUsesOrderIndex` fails when they drift. On 150k synthetic issues the list went
from 390 ms to 4 ms and the all-projects status count from 106 ms to 13 ms. The status count
groups on the raw `regression_count` so rows come out of the index already grouped.

## Cached status counts

`IssueStatusCounts` caches per scope (`issues_counts_cache.go`) while `issue_counts_version` stands still, at most
30 s. Triggers from 00038 bump it on an issue insert or delete and on a change of `status`, `regression_count` or
`project_id`. A count over another column needs that column in the update trigger.

## Tests

Use a real database in `t.TempDir()`; there are no storage mocks. Tests that write
explicit fingerprints use `open(path, false)` so the background migration does not
rewrite them.

`storage` takes `event.ProcessedEvent` from the leaf package `internal/event` and does not
import `internal/worker`. The Redis consumer pipeline lives in `internal/ingestproc`, which
ties the worker's decode and fingerprint step to storage.
