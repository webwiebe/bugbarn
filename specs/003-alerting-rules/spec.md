# Feature Specification: Alerting Rules — event_count_exceeds

**Feature Branch**: `003-alerting-rules`
**Created**: 2026-04-22
**Spec**: 003-alerting-rules
**Status**: Shipped
**Last verified against the tree**: 2026-10-17 at 70a663f
**Issues**: none found
**Principles touched**: VII (BugBarn reports its own failures)
**Input**: Phase 2 spec (002) defined the alert schema and delivery pipeline but left the `event_count_exceeds` condition unimplemented. This spec closes that gap.

---

## Background

BugBarn's alert infrastructure (schema, CRUD, webhook delivery, Slack/Discord payloads) shipped in Phase 2 and the `new_issue` and `regression` conditions are fully wired. The `event_count_exceeds` condition exists in the database but the evaluator ignores it. Without it, operators cannot be notified when a known issue spikes — they can only be notified the first time it appears or when a resolved issue regresses.

---

## User Story — Operators Are Notified When an Issue Exceeds a Volume Threshold

As a homelab operator, I want to define an alert rule that fires when an issue accumulates more than N events, so I know when a low-severity issue has become high-volume without it needing to be new or regressed.

**Why this priority**: The `new_issue` and `regression` conditions cover introduction and recurrence but not sustained spikes. A background error that fires 500 times overnight needs attention even if it was first seen weeks ago.

**Independent Test**: Create an alert rule with `condition: event_count_exceeds` and `threshold: 5`. Send 6 events with the same fingerprint. Verify an HTTP POST is received at the webhook URL. Send 3 more events. Verify no duplicate POST is received within the cooldown window.

**Acceptance Scenarios**:

1. **Given** an enabled alert rule with `condition: event_count_exceeds` and `threshold: N`, **When** an issue's total event count exceeds N, **Then** BugBarn sends a webhook within 30 seconds of the event being processed.
2. **Given** the alert fired for an issue, **When** further events arrive within the cooldown window, **Then** no duplicate POST is sent.
3. **Given** the cooldown has expired, **When** another event arrives for the same issue, **Then** the alert fires again (because the issue still exceeds the threshold).
4. **Given** an alert rule with `event_count_exceeds` and `threshold: 0`, **Then** the rule is treated as effectively disabled for this condition (threshold must be > 0 to fire).

---

## Implementation

### New domain event

```go
// IssueEventRecorded is published for every successfully persisted event,
// regardless of whether the issue is new or regressed. Used to evaluate
// event_count_exceeds alert conditions.
type IssueEventRecorded struct {
    Issue     domain.Issue
    ProjectID int64
}
```

### Evaluator change

`evaluator.HandleEvent` gains a new case:

```go
case domainevents.IssueEventRecorded:
    e.evaluate(ctx, v.ProjectID, v.Issue, "event_count_exceeds")
```

`evaluate` already handles cooldown checking. For `event_count_exceeds` the threshold guard is added:

```go
if conditionType == "event_count_exceeds" && (rule.Threshold <= 0 || int(issue.EventCount) <= rule.Threshold) {
    continue
}
```

### Service change

`service.PublishIssueEvent` already publishes `IssueCreated` and `IssueRegressed`. It additionally publishes `IssueEventRecorded` for every event (whether new, regressed, or routine):

```go
bus.Publish(domainevents.IssueEventRecorded{Issue: issue, ProjectID: projectID})
```

---

## Requirements

### Functional Requirements

- **FR-301**: Alert rules with `condition: event_count_exceeds` MUST fire when the issue's `event_count` exceeds `threshold`. Issues: none found. Tests: `internal/alert/evaluator_test.go::TestEvaluator_ConditionMatching`.
- **FR-302**: A threshold of 0 or less MUST NOT trigger a firing. [inferred] `internal/alert/evaluator.go` skips a threshold of 0 or less; no test names it.
- **FR-303**: Cooldown enforcement from Phase 2 (per alert/issue pair, configurable `cooldown_minutes`) MUST apply to `event_count_exceeds` identically to other conditions. Issues: none found. Tests: `internal/alert/evaluator_test.go::TestEvaluator_CooldownPreventsDoubleFire`, `::TestEvaluator_CooldownExpiredAllowsFire`.
- **FR-304**: The alert payload MUST include `event_count` in the `issue` block so the receiver can display the current volume. Issues: none found. Tests: `internal/alert/deliverer_test.go::TestDeliverer_GenericPayload`.
- **FR-305**: Issue mail MUST be capped per project and Europe/Amsterdam day: 2 about new issues and, separately, 2 about returned ones (admin mail and project rules with an email address alike), counted from the database. New-issue mails MUST leave 2 of the day's budget (FR-306) for returned issues, so a regression goes before a new issue. Webhook-only rules are not capped. The subject MUST read `<project> production new:` or `<project> production returned:` before the title. Tests: `internal/mailbudget/project_test.go`, `internal/alert/production_mail_test.go`, `internal/alert/email_render_test.go::TestAlertSubject`.

- **FR-306**: All mail paths MUST share one budget of `BUGBARN_MAIL_DAILY_LIMIT` (default 10) mails per Europe/Amsterdam day, counted from the database so a restart keeps the count. One slot is kept for the ingest-stall alarm, plus one for the weekly digest on its day. A mail over the budget MUST NOT be sent. It is a safety net; FR-307 and FR-308 decide what is mail at all. Tests: `internal/mailbudget/budget_test.go`.
- **FR-307**: Mail about an issue, from the admin address or a project rule, MUST be sent only for a new or regressed production issue (or one naming no environment) at level error or fatal. Everything else, event-count milestones and `event_count_exceeds` included, gets no mail in any form and stays an open issue. Webhook rules are unaffected. Tests: `internal/alert/mail_budget_test.go::TestUrgent`, `::TestEvaluator_OnlyUrgentIssuesAreMailed`.
- **FR-308**: A quiet error stream MUST NOT be mailed. The owner is mailed that a project stopped sending only when the log silence rule fires (at least 150 log rows in 72 hours, then none for over 6 hours and over three times the longest earlier gap) and the project's ingest key has not been used since the last row. One mail per stop, kept across a restart, from the production instance only; `BUGBARN_SILENCE_RULES=off` turns it off. A project that sends errors only cannot be told from a healthy quiet one; a check-in monitor is its heartbeat. Tests: `internal/silence/broken_test.go`, `internal/alert/silence_test.go`; the production restriction is in `cmd/bugbarn/mail.go` and has no test.
- **FR-309**: Mails held back (FR-305, FR-306) MUST be reported once, from 07:00 Europe/Amsterdam, in one mail with the number per project over the 24 hours up to then, from the production instance only. With nothing held there is no mail. The weekly digest is retried and not counted. Issues filed by `BUGBARN_SILENCE_RULES=file` are warnings, so they add no mail. Tests: `internal/mailbudget/project_test.go::TestHeldMailIsReportedOnceTheNextMorning`, `internal/silence/file_mode_test.go`.
- **FR-310**: A mail MUST count as delivered once the server accepts it with its reply to the end of DATA. An error from QUIT after that MUST NOT fail the send or trigger a retry. Tests: `internal/mail/quit_failure_test.go::TestAQuitErrorAfterDataIsNoFailedDelivery`.

### Non-Functional Requirements

- **NFR-301**: Publishing `IssueEventRecorded` MUST add no observable latency to the worker loop (synchronous publish to in-process bus handlers; handlers spawn their own goroutines for network I/O). [inferred]

---

## Success Criteria

- **SC-301**: An alert with `event_count_exceeds / threshold: 5` fires after the 6th event for a given issue and does not fire again until the cooldown expires.
- **SC-302**: Setting `threshold: 0` produces no firings.
- **SC-303**: The Slack payload for an `event_count_exceeds` firing includes the current event count in the fields block.

---

## Drift

| Claim | Source | Tree |
|---|---|---|
| Status Draft | Header | `event_count_exceeds` is evaluated in `internal/alert/evaluator.go` and offered in the web alert form (`web/src/components/alerts.ts`) |
| Conditions are `new_issue`, `regression`, `event_count_exceeds` | Background | `internal/alert/types.go` also lists `message_contains` |
| `IssueEventRecorded` is published synchronously | NFR-301 | `internal/domainevents/events.go` defines the event; handler goroutine behaviour not established |
| A rule mail dropped by the budget (FR-306) is the same as a sent one | none | It records the firing, so the rule's cooldown applies. Webhooks are not budgeted |
| A sender whose requests are refused (401 or 403) is not mailed | none | FR-308 sees only log-shipping projects; refused requests are logged by readers and raise nothing |
| Issues filed by `BUGBARN_SILENCE_RULES=file` (FR-309) exist in production | none | Staging and production writer manifests set `file` since #252. Testing keeps the `dry-run` default. Dry run in production, 11-14 to 12-06: 479 sweeps over 40 projects, one project would have fired (events rule, then it reported again) |
| SC-303 shows the count in the Slack fields block | Success Criteria | `TestDeliverer_SlackPayload` covers the Slack shape; a test of the count field specifically does not exist |
| The stopped-sender mail is production only | FR-308 | `stoppedSenderNotifier` matches the environment with `Config.IsProduction` (case-insensitive), so `BUGBARN_ENVIRONMENT=Production` mails the owner like `production` does. Test: `cmd/bugbarn/mail_environment_test.go::TestStoppedSenderNotifierIsProductionOnly` |
| Deleting an alert removes it | none | `DELETE /api/v1/alerts/{id}` answers 404 when no alert with that id exists in the project of the request. Until this change it answered 200 and deleted nothing, and the web client sent no project header on DELETE, so deleting an alert of a non-default project reported success |

## Proof contract

- [ ] A rule with `event_count_exceeds` and `threshold: 5` fires on the 6th event and stays quiet until the cooldown ends.
- [ ] A rule with `threshold: 0` never fires.

## Sources

- `internal/alert/evaluator.go`, `deliverer.go`, `types.go`
- `internal/domainevents/events.go`
