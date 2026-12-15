# internal/api

## Routing

One `http.ServeMux`, built lazily by `Server.router()`. Every route is a pattern
(`"METHOD /path/{wildcard}"`) read with `r.PathValue`, registered in `routes_*.go`:

- `routes_ingest.go`: key-authenticated and CORS-open ingest paths. They answer before the session pipeline.
- `routes_public.go`: setup, health, login and OIDC. No session needed.
- `routes_internal.go`: HMAC-signed reader-to-writer endpoints. 404 until enabled, then 405 for non-POST.
- `routes_protected.go`: everything behind general CORS, `authenticate`, and (in a reader) `forwardWrites`. The `"/"` catch-all sits behind the same pipeline.
- `routes_middleware.go`: route flags (`flagAdminOnly`, `flagNoCSRF`) carried in the request context.

## Server state

`Server` holds its fields in one embedded struct per concern, so a handler still reads `s.issues` or
`s.environment`: `services` (the domain services), `authState` (users, sessions, OIDC, trusted proxies),
`limiters`, `siteIntegrations` (runtime-config blocks and the build), `writePath` (ingest handler, spool, write
forwarder, mutation queue) and `healthSources`. A new field goes into the group it belongs to. The setters sit
in `server_auth.go`, `server_site.go` and `server_wiring.go`; deployment configuration goes through `Options`
and `Apply` (`options.go`), and a setter stays only for wiring that differs between roles. A struct literal of
`Server` names the group (`Server{writePath: writePath{...}}`).

## Writes in a reader

`internal/writeforward` holds the reader-to-writer transport: `Proxy` (synchronous HTTP relay), `Spool`
(on-disk forward spool, drained over HTTP or into the Redis queue) and the Alertmanager expansion on the
Redis drain. `internal/api` calls it from `write_delivery.go` (`deliverWrite`, `forwardWrite`) and never the
other way round; depguard enforces it. Wire formats (spool NDJSON, Redis payload, headers, metric and span
names) are part of the transport, so a change there is a change to the spool file or the queue contract.

Rules:

- Register with `group.handle` for an API operation and `group.fallback` for anything that is not (preflights, wrong-method answers, `{$}` trailing-slash twins). `routePatterns()` lists operations only; `openapi_routes_test.go` compares them with `api/openapi.yaml`.
- An unauthenticated request to a protected path is 401, whatever the method or whether the path exists. Authenticated unknown paths are 404 and wrong methods 405 with `Allow`. Routing errors are plain text, as `http.Error` writes them.
- Some ingest paths answer a wrong method with 405 before authentication (`rejectMethods`, `methodNotAllowed`). List the methods explicitly: a method-less pattern overlaps wildcard patterns such as `GET /api/v1/setup/{slug...}` and panics at registration.
- A handler never re-checks the method or the path prefix. Use `r.Pattern` or a route flag.
- Add a protected GET route to `scopedReadRoutes` or `routesCoveredElsewhere` in `keybind_routes_test.go`, and to `routes_characterization.tsv` (`go test ./internal/api -run TestRoutesCharacterization -update-routes`, then review the diff).
- A route whose `{slug}` is a project goes through `inProjectScope` in the route table (`registerProjectRoutes`), which answers a key bound to another project 403. `TestBoundKeysAreRefusedEveryProjectRoute` walks the route table for project, group and alias routes, so a new one is checked without an edit.
- A route whose data belongs to the whole install (telemetry reads, detection rules) is wrapped in `installLevel`, which answers a project-bound key 403. `TestBoundKeysAreRefusedInstallLevelRoutes` walks the route table for `/api/v1/telemetry/` and `/api/v1/detection/`.
- An ingest-style route checks its API key once with `ingestKey` (`keycheck.go`) and passes the `auth.KeyIdentity` on; a handler never calls `CheckKey` a second time. `requireIngestKey` is the variant for routes that need no identity.
- Tests that call a handler directly have no `PathValue`; go through `server.ServeHTTP`.
