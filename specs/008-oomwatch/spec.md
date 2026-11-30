# Feature Specification: OOMKilled reporting (oomwatch)

**Feature Branch**: `feat/oomwatch`
**Created**: 2026-11-07
**Spec**: 008-oomwatch
**Status**: Partial
**Last verified against the tree**: 2026-11-30
**Issues**: bugbarn#266
**Principles touched**: I
**Input**: Containers killed for exceeding their memory limit leave no event in BugBarn. The kubelet records the kill in pod status only.

## Purpose

A small in-cluster watcher lists pods through the Kubernetes API and reports every container terminated with reason `OOMKilled` as an event to BugBarn. One watcher runs per cluster (k3s1 and layer7). It runs as `bugbarn oomwatch` from the BugBarn image.

## Requirements

- **FR-001**: The watcher reads pods cluster-wide (`get`, `list` only) and finds containers and init containers whose current or last terminated state has reason `OOMKilled`. Test: `internal/oomwatch/oomwatch_test.go` (kills).
- **FR-002**: Each termination is reported once, keyed by pod UID, container and finish time. Terminations older than the start-up lookback (10 minutes) are skipped. A failed report is retried on the next scan. Test: tracker and retry tests.
- **FR-003**: The event carries the fingerprint `oomkilled:<namespace>/<container>`, so repeats group into one issue. Attributes: cluster, namespace, pod, container, memory limit, restart count, exit code, terminated time.
- **FR-004**: Events go to the `cluster` project (`OOMWATCH_DEFAULT_PROJECT`) with a project-bound ingest key from `bb key-request`. `OOMWATCH_PROJECTS` can map namespaces to other projects but needs a full-scope key, so the overlays leave it unset. The namespace is in the fingerprint and attributes.
- **FR-005**: Each cluster deploys through `.woodpecker/oomwatch-deploy.yaml` on a version tag after `release`, by image digest. A cluster whose `deploy/oomwatch/k8s/<overlay>/secret.yaml` is not committed is skipped with a log line, so no release fails while the ingest key is pending.
- **FR-006**: The watcher holds no write verbs on the cluster. `.woodpecker/oomwatch.yaml` rejects write verbs in the ClusterRole.

## Open items

- [gap] The SOPS secrets `deploy/oomwatch/k8s/{k3s1,layer7}/secret.yaml` need an ingest key for `cluster` approved by the owner (bugbarn#267).
- [gap] The kill test on testing (acceptance criterion 4) runs after the first deploy.

## Drift

None.

## Proof contract

- [ ] A container with reason `OOMKilled` in its state or last state yields one kill, and other reasons yield none: `internal/oomwatch/oomwatch_test.go::TestKillsReadsStateAndLastStateAndIgnoresOtherReasons`.
- [ ] A termination is reported once, one older than the start-up lookback is skipped, and a failed report is retried on the next scan: `internal/oomwatch/oomwatch_test.go::TestTrackerReportsOnceSkipsHistoryAndRetriesFailures`, `::TestScanRetriesAReportThatFailed`.
- [ ] Each kill reaches the project of its namespace (or the default project) and repeats share one fingerprint: `internal/oomwatch/oomwatch_test.go::TestScanReportsEachKillToTheNamespaceProjectAndGroupsRepeats`.
- [ ] The event names the memory limit, or says it is missing: `internal/oomwatch/oomwatch_run_test.go::TestPayloadNamesAMissingMemoryLimit`.
- [ ] Pod listing follows `continue` and surfaces API errors, and a list failure does not stop the watcher: `internal/oomwatch/oomwatch_test.go::TestListPodsFollowsContinueAndSurfacesAPIErrors`, `internal/oomwatch/oomwatch_run_test.go::TestScanLogsAListFailureAndKeepsGoing`.
- [ ] The configuration comes from the `OOMWATCH_*` variables and a bad one stops the watcher: `internal/oomwatch/oomwatch_test.go::TestLoadConfig`, `internal/oomwatch/oomwatch_run_test.go::TestRunRejectsABadConfigAndStopsOnCancel`.
- [ ] A ClusterRole with a write verb fails the pipeline: the render step of `.woodpecker/oomwatch.yaml` (`grep` for `create|update|patch|delete|deletecollection|watch` over `kubectl kustomize deploy/oomwatch/k8s/<overlay>`).
- [ ] An OOMKilled container on testing appears as an issue in the `cluster` project. Not run yet (open item above).

## Sources

- `internal/oomwatch/`, `cmd/bugbarn/oomwatch.go`, `deploy/oomwatch/`, `.woodpecker/oomwatch*.yaml`
