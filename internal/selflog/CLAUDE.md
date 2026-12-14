# selflog: BugBarn reporting to itself

`Handler` wraps the process's `slog.Handler`. On every record at `Level >= Error` it calls
`bb.CaptureMessage` (message plus the `error` attr, with the record's attrs as event
attributes) before passing the record on. Capture is
fire-and-forget with a 2s timeout, so a slow or down ingest endpoint delays a log call by
at most 2s and never fails it.

It is installed only when both `BUGBARN_SELF_ENDPOINT` and `BUGBARN_SELF_API_KEY` are set
(`BUGBARN_SELF_PROJECT` picks the project slug), in `cmd/bugbarn/run_writer.go` (`startSelfReporting`, single-process
and writer) and `cmd/bugbarn/reader.go` (reader). Both call `slog.SetDefault`, so
package-level `slog.Error` calls are captured too.

## The cycle

`bb` is `github.com/wiebe-xyz/bugbarn-go`, and `go.mod` has
`replace github.com/wiebe-xyz/bugbarn-go => ./sdks/go`. The server is built against the SDK
in this repo, so an SDK change ships in the next server build and is dogfooded before any
SDK release. It also means a broken `sdks/go` breaks the server build.

Captured messages go to the BugBarn instance at `BUGBARN_SELF_ENDPOINT`, which in production is
itself. Production, staging and testing all use the production endpoint, one ingest key and the one
project `bugbarn` (`BUGBARN_SELF_PROJECT`, set per environment in the SOPS secret). The environment
comes from `BUGBARN_ENVIRONMENT` and rides on every event and shipped log line, so the three are
told apart by `bb issues --project bugbarn --env production|staging|testing`.

Records below ERROR do not pass through `Handler`. `LogShipper` (`logship.go`) sends a chosen line to
`POST /api/v1/logs` of the same endpoint with the same key, so it shows in
`bb logs --project bugbarn` and works on readers, which cannot write the store. It never blocks
(4 sends in flight, then it drops) and logs nothing on failure, because an ERROR record would file an
issue. Use it only for lines worth keeping across rollouts; today that is the foreign project header
reading (#248).

Records below ERROR do not pass through here. In production the layer7 Vector agent ships
every line the writer and readers print, at any level, to the log store
(`bb logs --project bugbarn`); see `deploy/vector/README.md`.

## Rules

- An error path that does not go through `slog` at ERROR is invisible. `log.Printf`,
  `fmt.Fprintln(os.Stderr, ...)` and a returned-then-dropped error never reach this handler.
- ERROR means something was lost: an event, a mutation, a notification. Cancellations,
  shutdowns, 404s and client disconnects file bugs against ourselves if logged at ERROR;
  log them at WARN or below. Loops over projects must stop on `ctx.Err()` instead of
  logging one ERROR per remaining project.
- Services log failures through `apperr.LogFailure`: ERROR unless `apperr.IsClientError` (not
  found, conflict, invalid input, context cancellation). `logtest.CheckRule` asserts it per method.
- Every ERROR creates or bumps an issue. The message plus the `error` attr is the issue
  title and fingerprint. All attrs, including ones bound with `With`/`WithGroup` (group
  keys flattened to `group.key`), are sent as event attributes, and the SDK adds
  `environment` and `release`. Keep variable data in attrs, out of the message, or every
  occurrence becomes a new issue.
