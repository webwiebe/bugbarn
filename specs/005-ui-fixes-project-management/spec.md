# Feature Specification: UI Fixes & Project Management

**Feature Branch**: `005-ui-fixes-project-management`
**Created**: 2026-05-05
**Spec**: 005-ui-fixes-project-management
**Status**: Partial
**Last verified against the tree**: 2026-10-17 at 70a663f
**Issues**: none found
**Principles touched**: none
**Input**: Layout bugs on narrow screens, empty issues list, missing project delete/reject, project merging/linking.

## User Scenarios & Testing

### User Story 1 — Settings Page Layout Breaks at 1120px (Priority: P1)

As a user on a narrow screen or resized browser, I want the settings page to remain usable, so I can configure BugBarn without content being clipped.

**Root cause**: At `@media (max-width: 1120px)`, `.app-frame` collapses to `grid-template-columns: 1fr` but sidebar content (form inputs, SDK install URLs, tarball paths) overflows its grid cell with no `overflow` or `min-width: 0` constraint.

**Acceptance Scenarios**:

1. **Given** a viewport width between 600px and 1120px, **When** the settings page is rendered, **Then** all form inputs, labels, and SDK install instructions are fully visible without horizontal clipping.
2. **Given** a viewport width below 600px, **When** the settings page is rendered, **Then** content wraps or stacks vertically and remains scrollable.

### User Story 2 — Issues List Returns Empty (Priority: P1)

As a user, I want to see my issues when I open the issues page, so I can triage errors.

**Likely causes**:
- API returns `"issues": null` instead of `"issues": []` (nil-slice serialization)
- Project filter context sends `project_id=0` after the recent middleware fix, or the "All projects" view doesn't omit the project filter

**Acceptance Scenarios**:

1. **Given** issues exist across projects, **When** the user selects "All projects" and views the issues list, **Then** all issues are returned.
2. **Given** a project with no issues, **When** the user views that project's issues, **Then** an empty list is shown (not an error or null).
3. **Given** the API is called with `?limit=50`, **When** issues exist, **Then** the response contains `"issues": [...]` (never `null`).

### User Story 3 — Delete or Reject Pending Projects (Priority: P2)

As an admin, I want to delete or reject pending projects (e.g. created by SDK typos like "funnelbarni"), so I can keep my project list clean.

**Acceptance Scenarios**:

1. **Given** a project with status "pending", **When** the admin clicks "Reject" in settings, **Then** the project and any associated data are deleted.
2. **Given** a project with status "active" and no issues/events, **When** the admin clicks "Delete", **Then** the project is removed.
3. **Given** a project with status "active" and existing issues, **When** the admin attempts to delete, **Then** a confirmation is required warning about data loss.

### User Story 4 — Merge or Link Related Projects (Priority: P3)

As a user with multiple projects representing the same application (e.g. `funnelbarn` + `funnelbarn-site`, or `bugbarn-service` + `bugbarn-site` + `bugbarn-web`), I want to group them so I can see a combined view.

**Decision**: Aliases + groups. No client-side config changes needed when renaming or merging.

- **Aliases**: When a project is renamed or merged, the old slug becomes an alias. SDKs sending to the old slug are transparently routed to the target project. Stored in a `project_aliases` table.
- **Merge**: Moves the source project's rows to the target: issues, events, facets, analytics pageviews, alerts, releases, source maps, API keys, logs, held events and aliases. Rows that would collide with the target's own (daily analytics, monitors) stay behind, and the target keeps its own settings; key requests and the remaining source rows go with the source. `projectTables` in `internal/storage/project_tables.go` is the one list that merge and delete both read (#270). A source issue whose fingerprint the target already holds folds into that target issue (events, regressions, facets and counts move; the target keeps its status) instead of failing the merge. Source slug becomes an alias. Source project is deleted.
- **Groups**: A parent entity (`project_groups`) that provides combined views across member projects. Example: a "bugbarn" group containing `bugbarn-service`, `bugbarn-web`, `bugbarn-site` — view all errors at a glance.

**Acceptance Scenarios**:

1. **Given** two active projects, **When** the admin merges them, **Then** issues and events from the source project are moved to the target, the source slug becomes an alias, and the source project is deleted.
2. **Given** a merged project, **When** an SDK sends events to the old slug, **Then** they are ingested into the target project transparently.
3. **Given** a project is renamed, **When** an SDK sends events to the old slug, **Then** they are routed to the renamed project via the alias.
4. **Given** a group containing three projects, **When** the admin views the group, **Then** issues from all member projects are shown in a combined list.
5. **Given** a group, **When** selected in the project dropdown, **Then** analytics, issues, and alerts aggregate across all member projects.

### User Story 5 — Issue Detail Page Content Cut Off Below 600px (Priority: P1)

As a mobile user, I want the issue detail page to be readable on small screens, so I can triage issues from my phone.

**Root cause**: The detail page has fixed-width elements (fingerprint hash, JSON blocks, action buttons) that overflow the viewport without wrapping or horizontal scroll.

**Acceptance Scenarios**:

1. **Given** a viewport width below 600px, **When** viewing an issue detail page, **Then** the fingerprint hash truncates with ellipsis, JSON blocks scroll horizontally, and action buttons wrap to remain accessible.
2. **Given** a viewport width below 600px, **When** viewing the event occurrence chart, **Then** the chart scales to fit the viewport.

---

## Requirements

### Functional Requirements

- **FR-501**: The settings page MUST stay readable between 375px and 1120px viewport width without clipped inputs, install URLs or tarball paths. Issues: none found. [inferred] Styles live in `web/styles.css`; no test covers layout.
- **FR-502**: The issues API MUST return `"issues": []` for an empty result. Issues: none found. Tests: `internal/api/issues_test.go::TestListIssuesPagination`.
- **FR-503**: The "All projects" view MUST list issues from every project. [inferred]
- **FR-504**: An admin MUST be able to delete a project with its related data through `DELETE /api/v1/projects/:slug`. Issues: none found. Tests: `internal/storage/projects_test.go::TestDeleteProjectWithRelatedData`.
- **FR-505**: A pending project MUST be rejectable. Rejecting is `DELETE /api/v1/projects/:slug`; there is no `/reject` route (#228). Issues: [#228](https://github.com/webwiebe/bugbarn/issues/228). Tests: `internal/storage/project_reject_test.go::TestDeletePendingProjectRejectsIt`.
- **FR-506**: Renaming a project MUST keep the old slug as an alias that routes events to the renamed project. Issues: none found. Tests: `internal/storage/projects_test.go::TestRenameProjectCreatesAlias`, `::TestEnsureProjectResolvesAlias`.
- **FR-507**: Merging a project MUST move its data to the target, turn the source slug into an alias and delete the source. Issues: none found. Tests: `internal/storage/projects_test.go::TestMergeProjectsMovesDataAndCreatesAlias`, `internal/storage/project_merge_test.go::TestMergeProjectsMovesAPIKeysAndReleases`, `internal/storage/project_tables_test.go`.
- **FR-508**: Project groups MUST exist as a parent entity with member projects. Issues: none found. Tests: `internal/storage/projects_test.go::TestGroupCRUD`.
- **FR-509**: Selecting a group in the project dropdown MUST aggregate issues, analytics and alerts across its members. [inferred]
- **FR-510**: The issue detail page MUST stay readable below 600px: the fingerprint truncates, JSON blocks scroll horizontally and action buttons wrap. [inferred]
- **FR-511**: A project MUST be able to carry a FunnelBarn URL, set in Settings through `PUT /api/v1/projects/:slug/funnelbarn`. The value is empty or an absolute http(s) URL without credentials; `{surface}` in it is replaced per row. The "By surface" table on the Issues page links each row to it and shows no link column when the setting is empty. BugBarn never calls FunnelBarn. Issues: [#222](https://github.com/webwiebe/bugbarn/issues/222). Tests: `internal/api/project_funnelbarn_test.go::TestProjectFunnelBarnURLIsSetListedAndCleared`, `::TestProjectFunnelBarnURLRejectsUnsafeValues`, `internal/service/projects/funnelbarn_test.go`, `web/scripts/surfaces.test.mjs`.
- **FR-512**: The project, group and alias endpoints MUST be ServeMux patterns (`DELETE /api/v1/projects/{slug}`, `POST /api/v1/projects/{slug}/merge`, ...) registered in `internal/api/routes_protected.go`. A method a path does not offer answers 405 with an `Allow` header once the caller is authenticated, and an unauthenticated request to any protected path answers 401 first, so an anonymous caller learns nothing about which paths exist. Routing errors are plain text. Issues: none found. Tests: `internal/api/routes_characterization_test.go::TestRoutesCharacterization`, `internal/api/openapi_routes_test.go::TestServedOperationsAreInOpenAPISpec`.
- **FR-513**: Creating a project whose name or slug ends in an environment word (`prod`, `production`, `staging`, `test`, `testing`, `dev`, `e2e`, after `-`, `_`, `.` or a space) MUST be refused as invalid input with a message that points at the event's environment field. Projects created by ingest are not checked. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/service/projects/environment_name_test.go::TestCreateRefusesAnEnvironmentName`.
- **FR-514**: A merge MAY carry an `environment` (`POST /api/v1/projects/{slug}/merge`, `bb projects --merge SRC --into TARGET --env ENV`). It stamps the environment on the source issues, releases and log entries that name none before the rows move, and binds the source's unbound API keys to it (FR-519); rows and keys that name one keep it, and a name that is not 1 to 64 letters, digits, dots, underscores or hyphens is refused. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/storage/project_stamp_test.go`, `internal/api/project_merge_env_test.go`, `internal/service/projects/rename_merge_env_test.go`, `cmd/bb/environments_test.go::TestProjectsMergeStampsTheEnvironment`. Colliding fingerprints fold: `internal/storage/project_merge_fold_test.go`. Moved issues take numbers after the target's counter so a display id names one issue; `bugbarn project renumber --slug S --environment E` repairs merges made before that (`internal/storage/issue_numbers_test.go`).
- **FR-515**: A project that received no event, log line or page view for 7 days MAY be archived (`POST /api/v1/projects/{slug}/archive`, `bb projects --archive SLUG`); a busier project is refused with 409. The response and the service log carry the time of its last activity. An archived project keeps its data and stays readable by slug, drops out of `GET /api/v1/projects` unless `include_archived=true`, and returns to active with `unarchive`. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/storage/project_archive_test.go`, `internal/api/project_archive_test.go`, `internal/service/projects/archive_test.go`, `cmd/bb/environments_test.go::TestProjectsArchiveAndUnarchive`.
- **FR-518**: A merge MAY run as a dry run (`POST /api/v1/projects/{slug}/merge?dry_run=true`, `bb projects --merge SRC --into TARGET --dry-run`). It runs every step in a transaction, rolls back, and returns a report with the source row count per project-owned table, the folded issue count, the issue number shift and the target issue count after. The merge response carries the same `report`. A re-run whose source slug already is an alias of the target returns `already_merged` with zero counts instead of 404. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/storage/project_merge_report_test.go`, `internal/api/project_merge_env_test.go`, `internal/service/projects/rename_merge_env_test.go`, `cmd/bb/environments_test.go::TestProjectsMergeDryRunChangesNothing`.
- **FR-519**: An API key MAY be bound to an environment (`PUT /api/v1/apikeys/{id}/environment`, `bb apikeys env <id> <environment>`; a session or a full-scope key, the empty string releases it). Events, Alertmanager alerts and log entries sent with a bound key are stored with the key's environment, whatever the payload names; the payload's environment applies only when the key has none. The binding is applied where the key is checked (the ingest handler, and the reader before it publishes to the Redis queue). Releases and page views keep what they send. `GET /api/v1/apikeys` shows the binding. A reader that runs before the column exists treats every key as unbound. The SDKs in this repo take the environment from their configuration. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/api/apikey_environment_test.go`, `internal/storage/apikey_environment_test.go`, `internal/writeforward/key_environment_test.go`, `internal/normalize/environment_test.go`, `internal/logparse/environment_test.go`, `cmd/bb/keyadmin_test.go::TestAPIKeysEnvironment`.
- **FR-520**: This repo's own senders name their environment. The server sends `BUGBARN_ENVIRONMENT`. The writer and the readers hand the dashboard the self-report key, project and environment through `/api/v1/runtime-config`, and only for a known ingest-scope key; one page sends at most 20 reports. `bb` sends `BUGBARN_ENVIRONMENT`, else `production` for a released binary and `dev` for a local build. The marketing site sends `production`. Issues: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `cmd/bugbarn/selfreport_test.go`, `web/scripts/app-integrations.test.mjs`, `cmd/bb/telemetry_test.go::TestTelemetryEnvironment`, `site/tests/tracking.test.mjs`. Drift: no pipeline sets `PUBLIC_BUGBARN_SITE_KEY`, so the published marketing site reports nothing.
- **FR-521**: The `site/` build is served from two places: the web image at the root of `bugbarn.wiebe.xyz`, and GitHub Pages under `/bugbarn/`. The build takes the base from `SITE_BASE` (default `/`), and every link and asset resolves under it, including links between docs markdown files. Issues: [#304](https://github.com/webwiebe/bugbarn/issues/304). Tests: `site/tests/base-path.test.mjs`, run by `ci` for both bases. Drift: BrandTrace refuses the Pages origin until `webwiebe.github.io` is allowed on the site key, which takes the BrandTrace project owner.
- **FR-522**: An operator on the writer host MUST be able to approve without an admin session: `bugbarn project approve --slug SLUG` activates the project and replays its held events, and `bugbarn key-request approve ID` approves a pending key request, which the requester then claims by polling. Neither prints a key value. Each writes an `audit:` line naming the actor `admin-cli` to the command's own output. An unknown command prints the usage and exits with an error, and a start that finds the listen address taken does the same before opening the database. Issues: [#314](https://github.com/webwiebe/bugbarn/issues/314). Tests: `cmd/bugbarn/admin_cli_test.go`.
- **FR-523**: The live events reads (`GET /api/v1/events/stream`, `GET /api/v1/live/events`) MUST accept `environment` and then return only events with that `environment` attribute; without it they return every environment. The dashboard sends the selected environment. Issue: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/api/live_environment_test.go::TestLiveEventsByEnvironment`, `web/scripts/app-live-environment.test.mjs`.
- **FR-524**: The status counts and the total of `GET /api/v1/issues` MUST cover the environment named by `attributes.environment`, with the same issues as the list; an issue seen in several environments counts in each. Issue: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/api/issue_totals_environment_test.go::TestIssueTotalsByEnvironment`, `internal/storage/issues_status_counts_environment_test.go::TestIssueStatusCountsByEnvironment`.
- **FR-525**: `GET /api/v1/events/timeline` MUST accept `environment` and then count only events that named it, plus events stored before migration 00040, which have no recorded environment. The dashboard sends the selected environment. Both the filtered and the unfiltered query are answered from an index alone. Issue: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/storage/events_timeline_environment_test.go`, `internal/api/timeline_environment_test.go`.
- **FR-526**: `GET /api/v1/surfaces` MUST accept `environment` and then count only issues seen in it; the dashboard sends the selected environment. Issue: [#282](https://github.com/webwiebe/bugbarn/issues/282). Tests: `internal/storage/facets_surface_environment_test.go`, `internal/api/surfaces_environment_test.go`, `web/scripts/app-timeline-environment.test.mjs`.

---
- **FR-516**: Every `<select>` in the SPA lists its options alphabetically by label, case-insensitive and in the browser's language, through `web/src/components/select-options.ts`; leading "All ..." options stay first. A select whose options have a natural order keeps it and says which in a comment at its call site: the time ranges (Logs, Security) and the log level ladder. Owner rule of 2026-11-21. Tests: `web/scripts/select-options.test.mjs`.
- **FR-517**: The project switcher (desktop picker and mobile scope sheet) lists projects and groups alphabetically by name with `Intl.Collator`, filters on name and slug as the user types, and answers "No projects match" for an empty result. A star on each project row moves it to a Favourites group that is alphabetical too. Enter in the search field picks the first match and Esc closes the picker. The picker list scrolls inside a menu of at most 60vh. Favourites are stored in the browser (`bugbarn_favourite_projects` in localStorage), because BugBarn's settings belong to a project and not to a user. Tests: `web/scripts/project-order.test.mjs`, `web/scripts/app-scope.test.mjs`.

## Drift

| Claim | Source | Tree |
|---|---|---|
| Status Draft; every task in `tasks.md` unchecked | Header, tasks.md | Delete, rename, merge, aliases and groups ship (`internal/api/routes_protected.go`, `internal/storage/projects.go`, `groups.go`) |
| `POST /api/v1/projects/:slug/reject` | tasks.md T008 | Retired in #228. `DELETE` removes the project row, its held ingest payloads and its key requests, and the settings Reject button calls it. A reject route would add no record, because nothing reads one. Ingest for the same slug afterwards creates a new pending project |
| Delete of an active project with issues requires confirmation | Story 3, scenario 3 | Confirmation is a UI concern; not established from the API |
| Project, group and alias routes matched by path prefix and an in-handler method check (`dispatchProtected`) | Earlier routing in `routes_protected.go` | Replaced by ServeMux patterns with `r.PathValue`. A wrong method on a known path answers 405 with `Allow` where it answered 404, ServeMux redirects unclean paths, and `/api/v1/projects/{slug}/` still serves DELETE. Behavior otherwise unchanged; `routes_characterization.tsv` pins it |
| Layout fixes verified at 375, 600, 1120 and 1440px | tasks.md T003 | Not established |
| Ensuring a slug creates the project when it is missing | FR-506 | Only a not-found lookup (slug, then alias) leads to the create; any other lookup failure, such as a busy database or a canceled context, is returned as it is. Test: `internal/storage/projects_ensure_error_test.go::TestEnsureProjectReturnsALookupFailureInsteadOfCreating` |
| `bugbarn` with no command prints the usage | [#314](https://github.com/webwiebe/bugbarn/issues/314) | With the listen address free it starts the server, because the container entrypoint, the deb package and self-hosted installs start it that way. The audit lines of FR-522 are not stored: they reach only the terminal that ran the command |

## Proof contract

- [ ] Deleting a project removes its issues, events and keys.
- [ ] Events sent to a renamed or merged slug land in the target project.
- [ ] The issues list for an empty project returns `[]`.

## Sources

- `internal/api/routes_protected.go`, `internal/api/projects.go`
- `internal/storage/projects.go`, `internal/storage/groups.go`
- `web/styles.css`
