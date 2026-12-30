# Deployment

Plain Kustomize, one directory per environment under `deploy/k8s/`. No Helm. Each
`kustomization.yaml` maps images to `ghcr.io/webwiebe/bugbarn/{service,web}` with the
placeholder tag `local`. Testing and staging replace it after `apply -k` with
`kubectl set image` (by digest on staging). Production pins the digests into the
kustomization before `apply -k` (`deploy/scripts/pin-images.sh`) and refuses to apply a
render that still holds `:local`, so the hourly snapshot CronJob never creates a run on
the placeholder (#262). `deploy/README.md` predates the reader/writer split; trust the
manifests and this file.

## Topology

| | testing | staging | production |
|---|---|---|---|
| Host | k3s1 | k3s1 | ssd2 for all pods, layer7 (`layer7-prod`) for ingress |
| Shape | monolith `deployment/bugbarn` | writer + readers + Redis | writer + readers + Redis |
| Readers | none | 2, HPA to 5 | 2, HPA to 6 |
| Reader spool | none | none (synchronous proxy) | `emptyDir` 512Mi at `BUGBARN_SPOOL_DIR` |
| Extra | | | ingest-only `bb.<domain>` ingresses, hourly settings snapshot CronJob |

The role comes from `BUGBARN_MODE` (`writer`, `reader`, unset for the monolith); see
`internal/ingest/CLAUDE.md` for what each role runs.

- **Writer** (`writer-deployment.yaml`): `replicas: 1`, `strategy: Recreate`, mounts PVC
  `bugbarn-data-ssd2` read-write. SQLite allows one writer and the PVC is `ReadWriteOnce`;
  a RollingUpdate would start a second writer against the same file. Keep it at 1 and
  Recreate. The startupProbe allows 600s because migrations on the production database
  (over 10 GB) take minutes, and the pipelines wait 600s on the writer rollout to match.
- **Production volumes** (k3s-infra#213): the writer, readers, web and the settings-snapshot
  CronJob mount `bugbarn-data-ssd2` and `bugbarn-packages-ssd2` (StorageClass `ssd2-local`,
  Retain). k3s-infra owns the claims, so `kustomization.yaml` has no `pvc.yaml`. Every pod that
  mounts them carries the toleration `node-role.wiebe.xyz/remote=true:NoSchedule` and the
  selector `topology.wiebe.xyz/link: wan`; a pod without both stays Pending. The old
  `bugbarn-data` and `bugbarn-packages` claims on layer7 stay untouched until the owner
  deletes them. Redis carries the same toleration and selector, so the queue sits next to its
  writer and readers.
- **Reader** (`reader-deployment.yaml`): RollingUpdate with `maxUnavailable: 0`, mounts
  the same PVC `readOnly`, forwards writes to `http://bugbarn-writer:8080`. The HPA
  scales on 60m average CPU per pod, an absolute value, so the request
  does not move the scaling point (#297). In production `terminationGracePeriodSeconds: 75` must stay above
  the reader's 45s spool drain on shutdown.
- **CPU limits** in production are 2 for the writer and 1 per reader (staging and testing
  keep 500m and 250m). The lower limits throttled both on normal traffic (#300).
  Redis has a limit of 1 in production and 100m in staging; at 100m production Redis was
  throttled in 41% of its CPU periods.
- **CPU requests** in production are 500m (writer), 250m (reader) and 100m (Redis), kept
  by the pod label `resources.wiebe.xyz/keep-requests: "allow"`. CI agents share the node,
  and under contention CPU time follows the requests. Web, staging and testing are
  rewritten to 10m.
- **Redis** (`redis-queue-deployment.yaml`): the write queue between readers and the
  writer. `noeviction` on purpose: a full Redis rejects publishes and the reader spools
  keep the events. It runs with `appendonly yes` (`everysec`) on a volume: claim
  `bugbarn-redis-ssd2` in production (k3s-infra owns it, PV `ssd2-bugbarn-redis`), `bugbarn-redis`
  in staging (`staging/pvc.yaml`). The strategy is `Recreate`, so a rollout that replaces the pod
  keeps the queue, and the pod stays Pending until the claim exists. The queue's first rollout onto
  the volume starts with an empty AOF; merge it with a queue depth of 0.
- **Probes** tolerate a 5 s stall of the node's disk (the ssd2 node is cheap, spec 007 FR-720):
  every probe has `timeoutSeconds: 5` and `failureThreshold` 3 or more (Redis liveness 6). Keep
  both when you add or change a probe; `scripts/infracheck` does not check them.
- **Services**: `bugbarn` selects reader pods only, `bugbarn-writer` the writer. Ingress
  sends `/api` to `bugbarn` and `/` to `bugbarn-web`.

Staging and production have no `deployment.yaml`/`service.yaml`. The pipelines still run
`kubectl delete deployment/bugbarn --ignore-not-found` to clear the pre-split Deployment.
A new `service.yaml` named `bugbarn` would collide with `reader-service.yaml`.

## Secrets

SOPS with age (`.sops.yaml`), applied by the pipelines with
`sops -d ... | kubectl apply -f -`, never through Kustomize:

- `k8s/<env>/secret.yaml`: `bugbarn-secrets`
- `k8s/production/smtp-secret.yaml`: SMTP and digest settings, production only (other
  envs reference it `optional: true`)
- `ci-secrets.yaml`, `woodpecker-secrets.yaml`: CI credentials (`make woodpecker-secrets-sync`)

Pods do not restart on a Secret change; the deploy restarts them.

## Cloudflare poller

`internal/cfpoller` pulls Cloudflare firewall events (`firewallEventsAdaptive` from the
GraphQL Analytics API) into `security.db`, where detections see them. It runs on the
writer (and the testing monolith) and starts only when both of these are set:

| Env var | Source | Notes |
|---|---|---|
| `BUGBARN_CLOUDFLARE_API_TOKEN` | `bugbarn-secrets` key `cloudflare-api-token`, `optional: true` | API token with **Zone > Analytics > Read** on each zone |
| `BUGBARN_CLOUDFLARE_ZONE_IDS` | plain env in `writer-deployment.yaml` | comma-separated zone tags (zone IDs) |
| `BUGBARN_CLOUDFLARE_POLL_INTERVAL` | optional | Go duration or seconds; default `60s`, minimum `10s` |

Production polls every zone on the account (#192); staging wires both variables but
leaves the zone list empty, so the shared token's rate-limit budget goes to production
alone. The token lives only in the production `secret.yaml`. Each zone keeps a cursor in `security.db`'s `meta` table
(`cloudflare.cursor.<zone>`). The poller reads up to 2 minutes behind now, and after an
outage it starts at most 24 hours back. On HTTP 429 or a GraphQL error it waits longer
before the next poll, doubling up to 15 minutes.

## Pipeline chain (Woodpecker, `.woodpecker/`)

1. Push to `main`: `ci` (tests and quality gates). `build-images` waits for `ci`;
   `build-and-test` waits for `ci` and `build-images`; `version-and-tag` waits for `ci`
   and `build-and-test`. A red `ci` ships nothing.
2. `build-images` (`type: ssd2`) builds `:$CI_COMMIT_SHA` images; `build-and-test`
   deploys **testing**. ssd2 agents cannot reach k3s1 (k3s-infra#229), so
   deploy-testing stays on `type: build`.
3. `version-and-tag` (`type: ssd2`) bumps the patch version from `git describe` and
   pushes a **lightweight** tag to Gitea and GitHub. An annotated tag makes Woodpecker
   report the tag-object sha as `CI_COMMIT_SHA` and breaks the retag. Workflows do not
   share a workspace, so nothing but the tag crosses over. `binary-release` runs in the
   tag pipeline (it reads `CI_COMMIT_TAG`) and builds the debs, tarballs and Homebrew
   formula; it used to sit in the push pipeline, where the next merge cancelled it
   before the Mac agent started it (v0.236.458 to .461 had no binaries).
4. The tag runs `release`: wait for the `:SHA` images, retag to semver, deploy
   **staging** by digest.
5. `deploy-production` (`depends_on: release`): preflight checks the semver images in
   GHCR, saves the running images, deploys **production** by digest. On failure
   `rollback-on-failure` restores the saved images, and exits without doing anything
   when no snapshot was saved. `kubectl rollout undo` can land on a `:local`
   revision that `apply -k` left behind before #262, which is why the rollback sets
   images explicitly.

Two release runs can overlap. Each deploy uses its own directory on the host and
applies under a per-namespace `flock`, and `deploy/scripts/assert-not-older.sh`
fails a staging or production deploy of a tag older than the running one (the
rollback skips too when a newer release is running). To go back to an earlier
version on purpose, revert on main and release.

`vector` deploys the Vector agents (`deploy/vector/`, namespace `vector`) to k3s1 and
layer7 when `deploy/vector/**` changes on main, outside the release chain; see
`deploy/vector/README.md`.

After each staging and production deploy, the `page-check` step runs
`deploy/scripts/check-pages.sh` over the public host: root page, sign-in form, and the
bundle answering as JavaScript (Caddy answers 200 with `index.html` for a missing file
under `/app/`). A failure on staging stops production; a failure on production fires the
rollback. It runs no JavaScript and signs in nowhere.

`e2e-nightly` is a cron (`0 1 * * *`, Woodpecker reads it as UTC) that runs the `web/e2e`
specs against testing, and never on a PR. A red run shows as a failed `cron/e2e-nightly`
status on main's head commit; fix a failure, no skips and no quarantine. Its Chromium is kept in the agent
user's `~/Library/Caches/bugbarn-ci/playwright` (not `/tmp`, which macOS cleans), and the
install is cut off after five minutes by `scripts/run-bounded.sh`. It signs in as the e2e login (`BUGBARN_SMOKE_*` in the testing secret, password in the
cron-only `e2e_testing_password`). A cron entry named `revocation-check` may remain from a
one-off run: it matches no workflow and starts no pipeline.

`secret-scan-nightly` is a cron that runs `scripts/secret-scan.sh history` over every commit on main. The
`secret-scan` step in `ci.yaml` scans only the commits a push added (`push <before>`; a full scan took 10 to
19 minutes per merge, all of it inside gitleaks) and the commits of a PR. A red nightly run is a leak or a
scan that could not run; fix it like the ci step, no skips.

`ghcr-prune` is a daily cron. `.github/workflows/` still holds mirrors; only `ci.yml` and
`deploy-site.yml` are enabled on GitHub, and the deploy chain there is disabled.

## Changing a manifest

- An env var or volume added to the writer usually belongs on the reader too, and in all
  three environments (the testing monolith is `testing/deployment.yaml`).
- Check `kubectl kustomize deploy/k8s/<env>` renders before pushing; there is no other
  local check.
