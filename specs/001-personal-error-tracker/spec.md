# Feature Specification: Personal Error Tracker Foundation

**Feature Branch**: `001-personal-error-tracker`  
**Created**: 2026-04-15  
**Spec**: 001-personal-error-tracker
**Status**: Shipped
**Last verified against the tree**: 2026-10-17 at 70a663f
**Issues**: [#154](https://github.com/webwiebe/bugbarn/issues/154), [#157](https://github.com/webwiebe/bugbarn/issues/157), [#205](https://github.com/webwiebe/bugbarn/issues/205), [#223](https://github.com/webwiebe/bugbarn/issues/223)
**Principles touched**: I, II, III, IV, V, VI
**Input**: Build a barebones, open-source, self-hosted Sentry-like system for personal use with fast non-blocking ingest, OpenTelemetry-based event normalization, deduplicated errors/issues, live event views, lightweight auth, SDKs for TypeScript and Python, Docker/binary deployment, and homelab CI/CD.

## User Scenarios & Testing

### User Story 1 - Applications Can Send Errors Without Waiting on Storage (Priority: P1)

As an application owner, I want my services to send high volumes of errors to the tracker without being slowed down by database writes, so error reporting never becomes an outage amplifier.

**Why this priority**: The ingest path is the core product risk. If it blocks on storage, the project fails its primary purpose.

**Independent Test**: Run a local load test against the ingest endpoint while the database is stopped or slow; authenticated requests are accepted into the durable ingest buffer until configured backpressure limits are reached.

**Acceptance Scenarios**:

1. **Given** a valid application API key, **When** an application posts an OpenTelemetry-shaped exception event, **Then** the service authenticates the request and returns an accepted response after durable enqueue, without waiting for issue/event database rows.
2. **Given** a burst of valid events, **When** workers cannot persist them as fast as they arrive, **Then** the ingest service continues accepting events until the configured local spool limit and then returns explicit retryable backpressure responses.
3. **Given** malformed but parseable JSON, **When** required canonical fields are missing, **Then** the service creates a best-effort event with parse diagnostics rather than rejecting the payload unless authentication or size limits fail.

### User Story 2 - Repeated Events Collapse Into Issues (Priority: P1)

As a user, I want repeated occurrences of the same error to appear as one issue with many events, so I can focus on unique problems instead of duplicate noise.

**Why this priority**: Issue grouping is the main difference between a log stream and an error tracker.

**Independent Test**: Submit events with the same exception type/message/normalized stack trace but different timestamps, IDs, IPs, and request paths; verify one issue is created with multiple events.

**Acceptance Scenarios**:

1. **Given** two events with the same normalized exception and stack trace, **When** workers process them, **Then** both events reference the same issue.
2. **Given** volatile tokens such as UUIDs, numeric IDs, IP addresses, timestamps, and hex addresses inside messages or paths, **When** a fingerprint is generated, **Then** those volatile tokens are stripped or generalized before hashing.
3. **Given** a new fingerprint, **When** the first matching event is processed, **Then** a new issue is created with first-seen, last-seen, and occurrence count metadata.

### User Story 3 - Users Can Investigate Issues and Events (Priority: P2)

As a user, I want a web interface that lists issues, shows their frequency and recency, and lets me move through the linked events, so I can understand what is breaking and where.

**Why this priority**: The product must be usable without direct database access.

**Independent Test**: Seed issues and events through the ingest API, open the web UI, filter/sort the issue list, open an issue, and navigate between its events.

**Acceptance Scenarios**:

1. **Given** processed issues, **When** the user opens the issue list, **Then** issues are sorted by a useful default such as most recent or highest frequency and include counts, first seen, last seen, project, severity, and selected facets.
2. **Given** an issue with multiple events, **When** the user opens the issue detail page, **Then** they can inspect normalized exception data, scrubbed raw context, facets, and previous/next events.
3. **Given** stored event context, **When** it appears in the UI, **Then** sensitive values have already been removed or redacted and the fingerprint material used for grouping is visible.

### User Story 4 - Users Can Watch Live Event Flow (Priority: P2)

As a user, I want a live view of events currently flowing through the system, so I can see whether a deploy or incident is actively producing errors.

**Why this priority**: Real-time feedback makes the self-hosted tool useful during debugging and deployment.

**Independent Test**: Open the live events page, submit events from a test SDK, and verify new events appear without page refresh.

**Acceptance Scenarios**:

1. **Given** the live page is open, **When** new events are accepted and processed, **Then** the UI appends them in near real time.
2. **Given** events include runtime context such as host, release, environment, user agent, status code, or route, **When** the live view renders, **Then** it shows useful non-PII context for each event.
3. **Given** live updates are unavailable, **When** the connection drops, **Then** the UI recovers through reconnect or polling without losing the ability to inspect persisted events.

### User Story 5 - Applications Integrate Through SDKs (Priority: P2)

As a developer, I want TypeScript and Python SDKs that can become the default error handlers, so I can add reporting with minimal application code.

**Why this priority**: SDKs determine whether the system is practical outside manual API calls.

**Independent Test**: Install each SDK in a small sample app, configure an endpoint and API key, throw an uncaught exception, and verify the event reaches the ingest service.

**Acceptance Scenarios**:

1. **Given** a TypeScript Node.js app, **When** the SDK is initialized, **Then** uncaught exceptions and unhandled promise rejections are captured and sent asynchronously.
2. **Given** a Python app, **When** the SDK is initialized, **Then** uncaught exceptions are captured through `sys.excepthook` and can also be reported manually.
3. **Given** the ingest endpoint is unavailable, **When** an SDK captures an error, **Then** it fails quietly from the application perspective and does not block process shutdown longer than a configurable timeout.

**Note**: A future PHP SDK is desired, but it is out of scope for this foundation spec.

### User Story 7 - Build Artifacts Can Be Linked Back to Errors (Priority: P3)

As a developer, I want captured events to carry release and distribution metadata and to upload source maps for the corresponding build artifacts, so stack traces can be symbolicated later without a public registry.

**Why this priority**: Release-aware metadata and artifact uploads make regressions easier to diagnose without turning the project into a package-hosting service.

**Independent Test**: Capture a TypeScript error with `release` and `dist`, upload a source map artifact to the documented backend endpoint, and verify the backend can associate the artifact with the same build metadata.

**Acceptance Scenarios**:

1. **Given** a TypeScript app is initialized with release and dist values, **When** it captures an exception, **Then** the event payload includes those values for later lookup.
2. **Given** a source map artifact and bundle URL, **When** the upload helper posts it to the backend, **Then** the backend receives a multipart upload keyed by release, dist, bundle URL, and source map file content.
3. **Given** the source map endpoint is temporarily unavailable, **When** the upload helper is used, **Then** it fails independently of the application error-capture path.

### User Story 6 - Operators Can Configure Access and Deploy Simply (Priority: P3)

As a self-hosting operator, I want simple application API keys, a local user login, Docker images, and a standalone binary path, so I can run the system on a small server without managing a large platform.

**Why this priority**: The project is intended for personal infrastructure, not a managed SaaS environment.

**Independent Test**: Start the system with Docker Compose or a binary plus environment variables, create or configure an admin user and project API key, and log in to view events.

**Acceptance Scenarios**:

1. **Given** a fresh deployment, **When** `BUGBARN_ADMIN_USERNAME` and `BUGBARN_ADMIN_PASSWORD` or a CLI setup command is provided, **Then** an initial admin user can log in.
2. **Given** an application API key, **When** events are submitted, **Then** they are associated with the correct project/application.
3. **Given** no valid API key, **When** an application submits an event, **Then** the ingest service rejects it before enqueueing.

### User Story 8 - Users Can Manage Releases, Alerts, Settings, and Tracebacks (Priority: P3)

As a user, I want releases, alerts, settings, issue resolution, source-map uploads, and clearer traceback detail in the UI, so I can correlate regressions with deploys and move through incidents without guessing at the backend shape.

**Why this priority**: These controls turn the UI from a read-only event browser into a usable operational tool.

**Independent Test**: Open the web UI, create or inspect a release marker, define an alert rule, resolve and reopen an issue, upload source maps, and inspect a stacktrace with source snippet data when the backend provides it.

**Acceptance Scenarios**:

1. **Given** the same-origin API exposes release marker data, **When** the user opens the Releases view, **Then** the UI lists release markers and provides a form for creating new markers.
2. **Given** the same-origin API exposes alert rule data, **When** the user opens the Alerts view, **Then** the UI lists configured alerts and provides a form for creating new rules.
3. **Given** an issue detail page, **When** the user resolves or reopens the issue, **Then** the UI calls the corresponding issue status endpoint and reflects the current state.
4. **Given** source map upload support and frame source data, **When** the user opens Settings or an issue/event detail page, **Then** the UI can upload source maps and show a concise snippet when one is available.

## Requirements

### Functional Requirements

- **FR-001**: The system MUST expose an authenticated ingest endpoint for application events. Issues: none found. Tests: `internal/ingest/handler_test.go::TestServeHTTPRejectsMissingAPIKeyWhenEnabled`.
- **FR-002**: The ingest endpoint MUST durably enqueue accepted events before responding and MUST NOT perform issue/event database inserts in the request path. Issues: [#9](https://github.com/webwiebe/bugbarn/issues/9). Tests: `internal/ingest/handler_test.go::TestServeHTTPAcceptedAndSpoolsBody`.
- **FR-003**: The system MUST define a canonical event envelope based on OpenTelemetry concepts for exceptions, logs, resources, attributes, traces, and severity. Issues: none found. Tests: `internal/normalize/normalize_test.go::TestNormalizeOpenTelemetryShapedEvent`.
- **FR-004**: The system MUST preserve unknown sender-provided fields in scrubbed raw context. [inferred]
- **FR-005**: The system MUST reject unauthenticated ingest requests. Issues: none found. Tests: `internal/ingest/handler_test.go::TestServeHTTPRejectsMissingAPIKeyWhenEnabled`.
- **FR-006**: The system MUST enforce configurable request size and spool size limits. Issues: [#8](https://github.com/webwiebe/bugbarn/issues/8). Tests: `internal/ingest/handler_test.go::TestServeHTTPRejectsOversizeBody`.
- **FR-007**: Background workers MUST normalize queued payloads into canonical events. Issues: none found. Tests: `internal/normalize/normalize_test.go::TestNormalizeSDKStyleEvent`.
- **FR-008**: Background workers MUST scrub PII and secrets before persistence and UI exposure. Issues: none found. Tests: `internal/privacy/scrub_test.go::TestScrubRedactsSensitiveKeysAndStringPatterns`.
- **FR-009**: Background workers MUST fingerprint events into issues using normalized exception type, normalized message, stack frames, and selected stable context. Issues: none found. Tests: `internal/fingerprint/fingerprint_test.go::TestFingerprintChangesForDifferentExceptionType`.
- **FR-010**: Fingerprinting MUST remove volatile identifiers such as UUIDs, IP addresses, timestamps, large numeric IDs, memory addresses, and obvious random tokens. It MUST also drop the path, query and fragment of an absolute URL in a message (scheme and host stay) and collapse an allowlisted context value that holds a path separator (a `service.name` of `scrape/lyon`) to `<path>`; the context allowlist (`stableContextKeys`) holds only low-cardinality keys, and `region` is not one of them, so two events that differ only in region share an issue; route templates (`http.route`, `route`) keep their slashes. The stored event and the title keep the full URL. Issues: [#205](https://github.com/webwiebe/bugbarn/issues/205), [#241](https://github.com/webwiebe/bugbarn/issues/241). Tests: `internal/fingerprint/fingerprint_test.go::TestFingerprintIgnoresVolatileIdentifiers`, `internal/fingerprint/timestamp_test.go::TestFingerprintGroupsMessagesDifferingOnlyByTimestamp`, `internal/fingerprint/url_path_test.go::TestFingerprintGroupsErrorsDifferingOnlyByURLPath`, `::TestFingerprintKeepsDifferentHostsAndCategoriesApart`, `::TestRegionDoesNotSplitIssues`, `internal/storage/migrate_fingerprints_test.go::TestMigrateFingerprintsURLRegroupDoesNotCreateIssues`.
- **FR-011**: The data model MUST represent an issue/error separately from its event occurrences. Issues: none found. Tests: `internal/storage/storage_test.go::TestPersistProcessedEventGroupsByFingerprintAndKeepsEventsQueryable`.
- **FR-012**: Events MUST reference their grouped issue when grouping succeeds. Issues: none found. Tests: `internal/storage/storage_test.go::TestPersistProcessedEventGroupsByFingerprintAndKeepsEventsQueryable`.
- **FR-013**: The system MUST track first seen, last seen, occurrence count, project/application, severity, and representative event metadata per issue. [inferred]
- **FR-014**: The system MUST support flexible facets extracted from event context, including but not limited to host, runtime, release, environment, route, status code, user agent family, and region. Issues: [#157](https://github.com/webwiebe/bugbarn/issues/157). Tests: `internal/storage/events_releases_test.go::TestExtractFacetsReleaseSpellings`.
- **FR-015**: The system MUST keep a registry of discovered facet keys and maintain queryable facet values. Issues: [#157](https://github.com/webwiebe/bugbarn/issues/157). Tests: `internal/storage/facets_lazycount_test.go::TestPersistFacetsWithExistingKeysStillPersists`.
- **FR-016**: The API MUST provide issue list, issue detail, event list, event detail, and facet filtering endpoints. Issues: none found. Tests: `internal/api/issues_test.go::TestListIssuesPagination`, `internal/storage/facets_test.go::TestListIssuesFilteredByFacets`.
- **FR-017**: The web UI MUST include an issue list view. [inferred]
- **FR-018**: The web UI MUST include an issue detail view with event navigation. [inferred]
- **FR-019**: The web UI MUST include a live event flow view. Issues: none found. Tests: `internal/service/issues/service_test.go::TestListLiveEvents_DefaultSince`.
- **FR-020**: The system MUST support username/password login for human users. Issues: none found. Tests: `internal/auth/auth_test.go::TestUserAuthenticator`.
- **FR-021**: Initial user credentials MUST be configurable through environment variables and/or CLI setup. [inferred]
- **FR-022**: The system MUST provide project/application API key management. Issues: none found. Tests: `internal/auth/auth_test.go::TestValidWithHashedAPIKey`.
- **FR-022a**: A project-bound API key with the `ingest` or `read` scope MUST reach only its own project on the authenticated read and admin routes: a request naming another project through `X-BugBarn-Project` or `project_slug` is answered 403, an issue of another project 404, and such a key MUST NOT create projects. Full-scope keys, user sessions and unbound keys stay cross-project. Issues: [#235](https://github.com/webwiebe/bugbarn/issues/235). Tests: `internal/api/keybind_test.go::TestBoundKeyIsConfinedToItsProject`.
- **FR-022c**: Every request that authenticates with an API key MUST record the key's row id and the request's User-Agent on its server span (`bugbarn.caller.api_key_id`, `bugbarn.caller.user_agent`), and MUST log one `api key used` line per key and user agent per hour with the key id, project, scope, user agent, client address and path, so the callers of a leaked key can be found. The id is 0 for the static key and for setup keys. The key and its hash MUST NOT reach a span or a log. Issues: [#283](https://github.com/webwiebe/bugbarn/issues/283). Tests: `internal/ingest/keyuse_test.go::TestAcceptedKeyLogsIdentityWithoutKeyOrHash`.
- **FR-022b**: The same key MUST write only to its own project on the ingest routes (events, logs, Alertmanager, monitor check-ins): naming another project, or a slug no project has, is a permanent 403 `forbidden` that stores and creates nothing. An `ingest` key MAY post release markers, for its own project only. A marker whose named project cannot be resolved is a retryable 503, and a marker's notes are stored up to 2000 characters. Issues: [#235](https://github.com/webwiebe/bugbarn/issues/235). Tests: `internal/api/keycheck_project_test.go::TestBoundKeyWritesOnlyToItsOwnProject`, `internal/api/releases_project_test.go::TestReleaseMarkerFailsWhenItsProjectDidNotResolve`, `internal/storage/releases_notes_test.go::TestReleaseNotesAreCappedOnARuneBoundary`.
- **FR-055**: The dashboard MUST load project groups with the project list on every route, so the project picker shows them without a visit to Settings. A settings reload MUST NOT redraw the overview over the Projects page, and an environment list that arrives after the project changed MUST be dropped. Tests: `web/scripts/app-r18-web.test.mjs`.
- **FR-051**: Behind a trusted proxy the rate limiters on login, setup and back-channel logout MUST key on the rightmost `X-Forwarded-For` entry that no trusted proxy owns, so a forged prefix does not change the key; their per-address counters MUST be safe under concurrent requests. Tests: `internal/api/client_ip_forged_test.go::TestClientIPIgnoresAForgedForwardedPrefix`, `::TestOverRateLimitIsSafeAcrossGoroutines`.
- **FR-052**: A page view or an analytics read that names a project MUST NOT fall back to the default project. A page view whose project cannot be resolved is a retryable 503; an analytics read uses the project the request pipeline resolved (FR-048). Tests: `internal/api/analytics_project_test.go::TestPageViewWithAnUnresolvableProjectIsRetryable`, `::TestAnalyticsReadUsesTheResolvedProject`.
- **FR-022d**: A request signed in with a user session that carries no API key MUST NOT be logged as a denied key. A key that is presented and refused, and a request with neither a session nor a key, are logged with the key's fingerprint, User-Agent, Origin, project header and path, so the sender can be found. The refusal is a warning, except for the key `key-probe-invalid`, which deploy checks send to prove bad keys are refused: it is refused the same way and logged at INFO. Issues: [#305](https://github.com/webwiebe/bugbarn/issues/305). Tests: `internal/api/session_key_log_test.go::TestOnlyARefusedKeyIsLoggedAsDenied`, `internal/ingest/denied_test.go::TestDeniedKeyLogsCallerWithoutTheKey`, `internal/ingest/denied_test.go::TestDeniedProbeKeyIsRefusedWithoutAWarning`.
- **FR-023**: The project MUST ship Docker images for ingest/API/worker and web components. Issues: none found. Gate: `deploy/docker/service.Dockerfile`, built by `.woodpecker/build-images.yaml`.
- **FR-024**: The ingest/API/worker service SHOULD build as a standalone binary. Issues: none found. Gate: `.woodpecker/binary-release.yaml`.
- **FR-025**: The project MUST provide TypeScript and Python SDKs before the first public release. Issues: [#154](https://github.com/webwiebe/bugbarn/issues/154).
- **FR-026**: SDKs MUST support default uncaught error handlers and manual capture. Issues: none found. Tests: `sdks/go/middleware_test.go::TestRecoverMiddlewarePanic`.
- **FR-027**: SDKs MUST send events asynchronously and avoid blocking application execution on network failures. [inferred]
- **FR-057**: A panic the Go SDK's `RecoverMiddleware` reports MUST carry the `release` and `environment` the SDK was initialised with, like any other capture. The Python SDK MUST retry a check-in the ingest answers with 429 or a 5xx, and MUST NOT retry a permanent refusal. Tests: `sdks/go/envelope_test.go::TestBuildPanicEnvelopeCarriesReleaseAndEnvironment`, `sdks/python/tests/test_check_in_retry_status.py`.
- **FR-028**: CI MUST run tests, linting, builds, and container image checks. Issues: none found. Gate: `.woodpecker/ci.yaml`.
- **FR-029**: CI/CD MUST support testing and staging namespaces in the homelab K3S cluster. Issues: none found. Gate: `.woodpecker/build-and-test.yaml` (testing) and `.woodpecker/release.yaml` (staging).
- **FR-030**: The system MUST support release or notable-event markers so regressions can be correlated with recent deploys or operational changes. Issues: [#223](https://github.com/webwiebe/bugbarn/issues/223). Tests: `internal/storage/events_releases_test.go::TestIssueReleases`.
- **FR-031**: Release markers SHOULD be linkable from issue/event timelines and SHOULD carry at least name, environment, observed time, optional commit/version, and optional URL. Issues: [#223](https://github.com/webwiebe/bugbarn/issues/223), [#224](https://github.com/webwiebe/bugbarn/issues/224). Tests: `internal/alert/payload_first_release_test.go::TestGenericPayloadCarriesFirstRelease`.
- **FR-031a**: Release rows MUST stay bounded: each project keeps its newest 1000 by insertion order, removed by the writer's hourly retention sweep, and the release list returns the newest 200. Issues: [#235](https://github.com/webwiebe/bugbarn/issues/235). Tests: `internal/storage/release_retention_test.go::TestPruneReleasesKeepsTheNewestRowsOfEachProject`, `internal/retention/releases_test.go::TestSweepReleasesPrunesTheExcessInBatches`, `internal/service/releases/service_test.go::TestListAsksForTheNewestReleasesOnly`.
- **FR-032**: The TypeScript SDK MUST allow release and dist metadata to be attached to captured events, defaulting from SDK configuration and/or environment variables. [inferred]
- **FR-033**: The system MUST provide a source map upload endpoint that accepts multipart artifact uploads keyed by release, dist, and bundle URL. Issues: [#12](https://github.com/webwiebe/bugbarn/issues/12).
- **FR-034**: The web UI MUST expose releases, alerts, and settings views backed by same-origin API routes. [inferred]
- **FR-035**: The web UI MUST support resolving and reopening an issue from the issue detail view. Issues: none found. Tests: `internal/storage/storage_test.go::TestResolveIssueReopensOnRegressionAndLiveEventsAreWindowed`.
- **FR-036**: The web UI MUST display fingerprint material and concise traceback source details when the backend provides them. [inferred]
- **FR-037**: The web UI SHOULD keep issue event lists scrollable and place them after the exception, context, and stacktrace sections. [inferred]
- **FR-038**: The log reads (`GET /api/v1/logs`, `/histogram`, `/facets`) MUST accept an `environment` parameter that keeps only the entries whose `environment` attribute equals it, and `bb logs --env` MUST send it. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `cmd/bb/cmds_logs_test.go::TestLogsEnvFilter`.
- **FR-054**: An NDJSON log line MAY be as long as the body cap; a line past the cap is a 413. The API key listing MUST omit `lastUsedAt` for a key that was never used. Tests: `internal/api/logs_ingest_longline_test.go::TestServeLogsIngestNDJSONLongLine`, `internal/api/apikeys_lastused_test.go::TestSafeKeyOmitsZeroLastUsedAt`.
- **FR-053**: Two events that name the same new project at once MUST both succeed: the one that loses the insert reads the project the other created. An issue title and its normalized form MUST be cut to 512 bytes on a character boundary and stay valid UTF-8. Tests: `internal/storage/small_fixes_test.go::TestEnsureReturnsTheProjectAConcurrentCallCreated`, `::TestIssueTitleIsCutOnARuneBoundary`.
- **FR-039**: `GET /api/v1/releases` MUST accept an `environment` parameter that keeps only the releases whose environment equals it. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/api/releases_env_test.go::TestListReleasesFiltersByEnvironment`.
- **FR-040**: `GET /api/v1/environments` MUST list the environments the scoped project has issues for (the `environment` attribute or the `deployment.environment` attribute, an issue counted once), newest activity first, each with its issue count, open count and newest last-seen time, and `bb environments` MUST print that list. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/storage/facets_environment_test.go`, `internal/api/environments_test.go`, `cmd/bb/environments_test.go`.
- **FR-041**: The analytics reads (`/api/v1/analytics/overview`, `pages`, `timeline`, `referrers`, `segments`, `flow`, `scroll`, `dropout`) MUST take an optional `environment` and count only page views whose environment equals it; a malformed value is a 400. The collect endpoint MUST store the environment from its `environment` field or `props.environment` and drop an invalid one. An environment-filtered read uses raw page views, so it covers the raw retention window and not the daily rollups. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/storage/analytics_env_test.go`, `internal/api/analytics_test.go::TestCollectPageViewStoresTheEnvironment`, `internal/api/analytics_query_test.go::TestAnalyticsEnvironmentParameter`.
- **FR-058**: The weekly analytics timeline MUST zero-fill with the keys the store groups by: SQLite `%Y-W%W` of each day (Monday-based weeks, days before the first Monday are week 00, a week that spans New Year is two buckets). Tests: `internal/api/analytics_weeks_test.go::TestSQLiteWeekKeyMatchesStrftime`, `::TestZeroFillTimelineWeeksUseTheStoreKeys`.
- **FR-059**: An Alertmanager notice whose status is `resolved` MUST close the open issue of the same project and fingerprint (`alertmanager:<fp>`) and store no event: it is no occurrence, and storing it reopened a resolved issue as a regression. A muted or already resolved issue stays as it is, and a notice with no matching issue is accepted and does nothing. A later `firing` notice with that fingerprint reopens the issue as a regression through the normal event path. Tests: `internal/ingestproc/alertmanager_resolved_test.go`, `internal/storage/issue_resolve_fingerprint_test.go`.
- **FR-060**: The dashboard release and alert forms MUST start with every field empty and show their examples as placeholders. `POST /api/v1/releases` MUST answer 400 when `commitSha` or `url` holds the form example (`abc123`, `https://example.com/release-notes`), and `POST /api/v1/alerts` MUST answer 400 when `email_to` or `webhook_url` holds one (`you@example.com`, `https://hooks.slack.com/…`), so no marker or alert is stored with example data. Tests: `internal/api/sample_values_test.go::TestFormExampleValuesAreRefused`, `web/scripts/app-releases.test.mjs`.
- **FR-061**: The dashboard navigation MUST give System its own page (`#/system`), put the volume controls on Settings > Projects, show each project's environments inline on its row, and offer source map upload on the Releases page. The old links `#/settings/system` and `#/settings/volume` MUST redirect to `#/system` and `#/settings/projects`. The Recent events rail MUST appear only on issue and project views, scoped to the selected project. Every sidebar item MUST be a distinct icon with a title and an aria-label. Tests: `web/scripts/app-settings.test.mjs`, `web/scripts/app-r18-web.test.mjs`, `web/scripts/app-environments.test.mjs`, `web/scripts/app-tour.test.mjs`.
- **FR-062**: The API keys page (Settings > API keys) MUST let a signed-in admin create a key (`POST /api/v1/apikeys` with `name` of at most 80 characters, `project` slug and `scope` full, ingest or read, the same scopes as `bugbarn apikey create`), show its value once in the response and the page with a copy button, store only the SHA-256 hash, never log the value, never list it, and revoke a key after a confirmation. A key bound to one project and a key of read or ingest scope cannot create keys. Tests: `internal/api/apikeys_create_test.go::TestCreateAPIKeyShowsValueOnce`, `web/scripts/app-api-keys.test.mjs`.
- **FR-063**: A browser that meets a failure on the sign-in callback or at the start of sign-in MUST end on the dashboard sign-in page (`/app/?oidc_error=<code>`), never on plain text or JSON. The code is one of `expired`, `failed`, `unavailable`, `access_denied` or `wrong_organization`; the page maps each to a fixed message with a "Sign in again" button, and any other code gets the general message. Text from the URL or the provider is never shown. A stale or mismatched state restarts sign-in once and keeps the wanted page (the `bugbarn_oidc_retry` cookie stops a second restart); with a live session the browser goes to the wanted page without an error. Requests that do not accept `text/html` keep the plain status answers, state, nonce and PKCE checks stay as strict, the return path stays a same-site path, and the reason of each failure is logged. Tests: `internal/api/oidc_signin_page_test.go`, `internal/api/oidc_callback_errors_test.go`, `web/scripts/oidc-denied.test.mjs`, `web/scripts/app-auth.test.mjs`.
- **FR-064**: The issue status counts MAY be served from a per-process cache that is at most 30 seconds old. A new, resolved, reopened, muted, regressed or removed issue MUST clear it for every process that reads the database. Issues: [#315](https://github.com/webwiebe/bugbarn/issues/315). Tests: `internal/storage/issues_counts_cache_test.go`.
- **FR-065**: An issue's events and the logs MUST be filterable by attribute value (`attr=key=value`) in the API, the dashboard and `bb` (`bb events <id> --attr`, `bb logs --attr`). The issue page MUST count events per value of `source` and `kind`, most frequent first, and MUST say when the issue stores a sample of its events. Tests: `internal/api/issue_attributes_test.go::TestIssueEventsByAttribute`, `internal/storage/issue_attributes_test.go::TestIssueAttributesAndFilter`, `cmd/bb/attr_test.go::TestAttrFlagReachesTheAPI`, `web/scripts/app-issue-attributes.test.mjs`.
- **FR-042**: An issue write by display id (resolve, reopen, mute, unmute) that names a project in `X-BugBarn-Project` MUST look the issue up inside that project, so a display id held by another project is never the one changed. Without the header the lookup is unchanged. Issues: [#285](https://github.com/webwiebe/bugbarn/issues/285). Tests: `internal/storage/issue_numbers_test.go::TestIssueRowIDByDisplayIDHonoursTheIssueProject`, `internal/api/issues_mutate_test.go::TestMutateIssueConfinesTheLookupToTheNamedProject`.
- **FR-043**: `POST /api/v1/events` MUST answer 400 with reason `empty_event` and a `detail` naming `message`, `body`, `exception.type` and `exception.message`, and store nothing, when the body is a JSON object (or `null`) with none of `body`, `message`, `exception.type`/`name`/`message`/`value` or `properties.message`. A body with only `body` is accepted with 202. Readers and the single process apply the same rule, and the drop is counted in `bugbarn.ingest.received` with outcome `empty_event`. Issues: [#289](https://github.com/webwiebe/bugbarn/issues/289). Tests: `internal/normalize/normalize_test.go::TestValidate`, `internal/ingest/handler_test.go::TestServeHTTPRefusesAnEmptyEventBody`, `internal/writeforward/spool_forwarder_test.go::TestSpoolForwarder_RefusesAnEmptyEventBody`.
- **FR-044**: When the live event stream drops, the web UI MUST check the session before reconnecting, and MUST stop reconnecting once `/api/v1/me` answers 401. Issues: [#237](https://github.com/webwiebe/bugbarn/issues/237). Tests: `web/scripts/app-live.test.mjs` ("a retry after the session expired stops asking for the stream").
- **FR-045**: `bb issue`, `events`, `resolve`, `reopen`, `mute` and `unmute` MUST read their flags on either side of the issue id, print help for `-h` and `--help`, and refuse a second id. Tests: `cmd/bb/issue_args_test.go`.
- **FR-046**: `bb` MUST report to BugBarn only faults of BugBarn or of itself (a 5xx answer, a failed transport, an unreadable or contradictory answer), and MUST NOT report usage mistakes, unknown projects, 4xx answers or expired key requests. Tests: `cmd/bb/telemetry_test.go`.
- **FR-047**: Resolving or reopening an issue MUST end its mute, so a "forever" mute does not survive a resolve and keep the issue from regressing when the error returns. Tests: `internal/storage/issues_resolve_mute_test.go::TestResolveAndReopenEndAForeverMute`.
- **FR-056**: A key bound to one project and not full-scope MUST be refused (403) the install-level routes: the infrastructure telemetry reads (`/api/v1/telemetry/security`, `/hosts`, `/hosts/{host}/metrics`, `/hosts/{host}/series`) and the detection rule routes. Full-scope keys and sessions keep them. Tests: `internal/api/keybind_installlevel_test.go::TestBoundKeysAreRefusedInstallLevelRoutes`.
- **FR-050**: `bb logs -f` MUST keep the stream open until the user interrupts it or the server closes it; the 30 s request timeout of the other commands MUST NOT apply to it. Tests: `cmd/bb/stream_timeout_test.go::TestOpenStreamIsNotCutByTheRequestTimeout`.
- **FR-048**: A read that names a project through `X-BugBarn-Project` or `project_slug` MUST look the slug up (aliases included) and never create the project. A slug no project has is answered 404 `project not found`, except on the routes that restore a stale selection (`/api/v1/projects`, `groups`, `aliases`, `me`, `version`). A failed lookup is a retryable 503, never a fall back to the default project or to every project. A write finds or creates the project, and a failed lookup in the writer is 503. Tests: `internal/api/unknown_project_test.go::TestUnknownProjectSlugAnswers404OnReads`.
- **FR-049**: A direct ingest request carrying a project-bound key and no `X-BugBarn-Project` header files its events under the key's project, not the default project. A failed project lookup answers the retryable 503. Tests: `internal/ingest/key_project_slug_test.go::TestBoundKeyWithoutAHeaderFilesUnderItsProject`.

### Non-Functional Requirements

- **NFR-001**: Ingest p95 response time under local durable enqueue SHOULD stay below 10 ms on modest hardware during normal operation. [inferred] No gate measures latency.
- **NFR-002**: A single-node deployment SHOULD tolerate bursts of at least 1,000 small events per second on development hardware, with exact targets refined through benchmarks. [inferred]
- **NFR-003**: The default deployment MUST run within resource budgets suitable for Raspberry Pi-class hardware. [inferred]
- **NFR-004**: The system MUST degrade through explicit backpressure rather than unbounded memory growth. Issues: none found. Tests: `internal/ingesthealth/monitor_test.go::TestSampleStalledIngest`.
- **NFR-005**: The system MUST be operable without external SaaS dependencies. [inferred]
- **NFR-006**: Stored payloads MUST be scrubbed of known PII and secrets by default. Tests: `internal/privacy/scrub_test.go::TestScrubRedactsSensitiveKeysAndStringPatterns`.
- **NFR-007**: The product MUST prefer simple, inspectable operational components over distributed-system complexity. [inferred]

### Key Entities

- **User**: Human who logs into the web UI and administers projects/API keys.
- **Project/Application**: Source system that owns API keys and groups incoming events.
- **API Key**: Secret token used by applications to authenticate ingest requests.
- **Raw Ingest Record**: Durably queued accepted payload before worker processing.
- **Event**: One occurrence of an error or signal after normalization and scrubbing.
- **Issue**: Deduplicated error grouping that aggregates many events sharing a fingerprint.
- **Fingerprint**: Stable hash input derived from normalized exception and context.
- **Facet Key**: Queryable context field discovered from event attributes.
- **Facet Value**: Normalized value for a facet key linked to events/issues.
- **Live Event Cursor**: Stream position used by UI clients to receive recent events.
- **Release Marker**: Operator- or CI-created deploy/notable-event record used to correlate regressions with recent changes.

## Success Criteria

- **SC-001**: A local sample app can send 100,000 authenticated events without request-path database inserts.
- **SC-002**: Duplicate events with volatile tokens collapse into one issue in fixture tests.
- **SC-003**: PII scrubbing tests prove representative emails, raw IPs, tokens, cookies, authorization headers, and session identifiers are not persisted in cleartext.
- **SC-004**: The web UI lets a user find an issue, inspect linked events, and watch live events from a seeded local environment.
- **SC-005**: TypeScript and Python sample apps capture uncaught errors through SDK default handlers.
- **SC-006**: Docker Compose starts a usable single-node deployment with one command and documented environment variables.
- **SC-007**: GitHub Actions can build and test the project on self-hosted runners and deploy to testing/staging K3S namespaces.

## Assumptions

- The project is single-tenant for early releases.
- Personal-use authentication can be simple but must not store plaintext passwords or API keys.
- The canonical event model should be compatible with OpenTelemetry concepts without requiring every SDK to send native OTLP immediately.
- Exact storage choices may evolve, but the request path must remain storage-decoupled.
- Production deployment and multi-user roles remain out of scope for the first foundation spec unless added later.
- Advanced browser-side symbolication remains a later backend concern.
- Browser-side scripting source should be authored in TypeScript; generated JavaScript is acceptable as build output, but not as the preferred source format.
- A future PHP SDK is desired, but it remains out of scope for the foundation release and is tracked in the backlog only.


## Drift

| Claim | Source | Tree |
|---|---|---|
| Status Draft | Header | The ingest, worker, grouping, API and web UI described here run in production |
| A PHP SDK is out of scope | Assumptions | `sdks/php/` ships alongside TypeScript, Python and Go (spec 002 FR-112, FR-115) |
| Single-tenant, production deployment and multi-user roles out of scope | Assumptions | Projects, multiple users, OIDC and a production cluster deployment exist (`internal/auth/`, `deploy/`) |
| Storage choices may evolve | Assumptions | SQLite with one writer and read-only readers behind a Redis write queue (specs 006, 007) |
| Raspberry Pi-class resource budget | NFR-003 | No budget or gate measures it; production runs on a cluster. Not established |
| A source map upload carries release, dist, bundle URL and the map (User Story acceptance 2) | Success scenarios | The web upload form posted `files`, `environment` and `urlPrefix`, which `POST /api/v1/source-maps` does not read, so every submit got 400. It now sends one request per file with `release`, `dist`, `bundle_url` (URL prefix plus the file name without `.map`), `source_map_name` and `source_map` |
| Ingest latency target | NFR-001 | No gate measures latency. Not established |
| `bb environments` and `bb monitors` scope to the project the other commands use | FR-040, docs/cli.md | They resolve the project from `--project`, then `.bugbarn.json`, then the global config (`newProjectClient`); before, only the flag set it and an unflagged call carried no project. Test: `cmd/bb/project_scope_test.go::TestProjectCommandsResolveTheProjectLikeTheOthers` |

## Proof contract

- [ ] An event posted to ingest with a valid key is accepted and spooled without a database insert in the request.
- [ ] Two events with the same exception type and message differing only in volatile identifiers land in one issue.
- [ ] Sensitive keys and values are redacted before persistence.
- [ ] A resolved issue reopens when a new event arrives.

## Sources

- `internal/ingest/`, `internal/worker/`, `internal/fingerprint/`, `internal/storage/`
- `internal/privacy/`, `internal/normalize/`, `internal/auth/`
- `.woodpecker/ci.yaml`, `.woodpecker/build-and-test.yaml`, `.woodpecker/release.yaml`
