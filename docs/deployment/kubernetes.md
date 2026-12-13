# Kubernetes Deployment

## Overview

A full BugBarn deployment consists of the following Kubernetes resources:

| Resource | Name | Purpose |
|---|---|---|
| Deployment | `bugbarn-writer` | The single writer: ingest consumer, migrations, retention, every background loop. One replica, `Recreate` |
| Deployment | `bugbarn-reader` | Read-only API replicas on the same PVC; HPA 2 to 6; writes are forwarded to the writer |
| Deployment | `bugbarn-redis-queue` | Redis write queue between readers and writer |
| Deployment | `bugbarn-web` | Web frontend (static asset server) |
| PersistentVolumeClaim | `bugbarn-data-ssd2` | SQLite databases and spool (mounted by writer and readers) |
| PersistentVolumeClaim | `bugbarn-packages-ssd2` | Source-map packages for the web pod |
| Service | `bugbarn-writer`, `bugbarn-reader`, `bugbarn-redis-queue`, `bugbarn-web` | ClusterIPs |
| Ingress | `bugbarn`, ingest ingresses | Routes `/api/*` to the readers and `/` to the web pod |
| Secret | `bugbarn-secrets` | Core auth and DR snapshot credentials |
| CronJob | `bugbarn-settings-snapshot` | Hourly settings-only DR snapshot to R2 (production only) |
| Secret | `smtp-secret` | SMTP credentials and digest configuration |

**Placement (production).** The writer, the readers, the web pod and the redis queue run on ssd2: they select nodes with `topology.wiebe.xyz/link: wan` and tolerate `node-role.wiebe.xyz/remote`. The redis queue runs with an append-only file on a persistent volume (`bugbarn-redis-ssd2`), so replacing its pod keeps whatever is still queued. All probes tolerate a 5 s disk stall: `timeoutSeconds: 5` and at least three failures before a pod turns unready or restarts. Queue commands retry four times over 14 s before they report an error, and a process logs one ERROR an hour at most, which files a stall issue, when a command still fails after its fourth attempt or more than 10 attempts time out within an hour. A stall that a retry absorbs only counts. Testing runs the single-process monolith instead; see `deploy/CLAUDE.md` for the full chain.

All resources live in a dedicated namespace (e.g., `bugbarn-production`).

---

## Deployment Strategy

The writer uses `strategy.type: Recreate`; the readers roll (`RollingUpdate`) because they only read.

**Why Recreate and not RollingUpdate?** BugBarn uses SQLite as its database. SQLite allows only one writer at a time, and the database file is stored on a `ReadWriteOnce` PVC. Running two pods simultaneously — even briefly during a rolling update — would cause the second pod to fail to acquire the write lock on the database and the PVC mount. `Recreate` terminates the existing pod before starting the new one, ensuring clean single-writer semantics.

> Never change the strategy to `RollingUpdate` for the writer.

---

## Health Checks

Both probes target `GET /api/v1/health`, which returns `{"status":"ok"}` when the server is ready.

| Probe | Initial Delay | Period | Failure Threshold |
|---|---|---|---|
| Liveness | 30 s | 20 s | 3 |
| Readiness | 10 s | 10 s | 3 (default) |

The liveness probe has a longer initial delay to allow for schema migrations on a large database before BugBarn starts serving traffic. The readiness probe uses a shorter delay so the pod is marked ready as soon as the server accepts requests.

---

## Volume Setup

The `bugbarn-data-ssd2` PVC is mounted at `/var/lib/bugbarn` inside the writer and reader containers. It stores:

- **SQLite database** — at `/var/lib/bugbarn/bugbarn.db` (set via `BUGBARN_DB_PATH`).
- **Event spool** — at `/var/lib/bugbarn/spool` (set via `BUGBARN_SPOOL_DIR`).

The PVC is provisioned with `storageClassName: local-path` and `accessModes: [ReadWriteOnce]`, which is appropriate for a single-replica SQLite workload.

The web deployment mounts a separate `bugbarn-packages-ssd2` PVC (256 Mi) at `/srv/packages` for serving source-map packages.

---

## Secrets Management

Secrets are stored as SOPS-encrypted YAML files in the repository and decrypted during the CI/CD deployment workflow before being applied with `kubectl apply`.

### bugbarn-secrets

Contains core authentication and DR snapshot credentials:

- `BUGBARN_API_KEY`
- `BUGBARN_ADMIN_USERNAME`
- `BUGBARN_ADMIN_PASSWORD_BCRYPT`
- `BUGBARN_SESSION_SECRET`
- `BUGBARN_SNAPSHOT_ACCESS_KEY_ID` (production only — settings-snapshot CronJob)
- `BUGBARN_SNAPSHOT_SECRET_ACCESS_KEY` (production only — settings-snapshot CronJob)

Disaster recovery is the hourly settings-only snapshot, not continuous
replication. See [disaster-recovery.md](disaster-recovery.md) for what is kept,
what is lost, and how to restore.

### smtp-secret

Contains SMTP credentials and digest configuration:

- `SMTP_HOST`
- `SMTP_PORT`
- `SMTP_USER`
- `SMTP_PASS`
- `SMTP_FROM`
- `SMTP_REPLY_TO`
- `BUGBARN_DIGEST_ENABLED`
- `BUGBARN_DIGEST_TO`
- `BUGBARN_DIGEST_WEBHOOK_URL`

> After patching either secret, always run `kubectl rollout restart deployment/bugbarn-writer deployment/bugbarn-reader` so the pods pick up the new values.

---

## Image Registry and Tags

Images are published to the GitHub Container Registry:

| Image | GHCR path |
|---|---|
| Service (API + worker) | `ghcr.io/webwiebe/bugbarn/service:VERSION` |
| Web frontend | `ghcr.io/webwiebe/bugbarn/web:VERSION` |

`VERSION` follows semantic versioning (e.g., `v1.2.3`). The `kustomization.yaml` file controls which tag is deployed by overriding the image references. Image pulls require the `ghcr-secret` pull secret to be present in the namespace.

---

## Rolling Upgrades

Because the deployment strategy is `Recreate`, every upgrade causes a brief downtime while the old pod is terminated and the new pod starts. To minimise impact:

1. The liveness probe allows 30 seconds for startup before it begins checking, giving the service time to open its PVC-backed database and run migrations.
2. The readiness probe ensures traffic is not sent to the pod until `/api/v1/health` returns `200`.
3. `revisionHistoryLimit: 2` keeps two old ReplicaSets for rollback.

To roll back to a previous image tag, update the image reference in `kustomization.yaml` and re-apply.

---

## Resource Limits

| | CPU | Memory |
|---|---|---|
| Request | 100m | 128Mi |
| Limit | 500m | 256Mi |

These are the limits for the `bugbarn` service container. The `bugbarn-web` frontend container does not define resource limits in the base manifests. See the [configuration reference](configuration.md#resource-sizing-guidance) for guidance on when to adjust these values.

---

## Kustomize Image Override Pattern

The `kustomization.yaml` file in each environment directory uses Kustomize's `images` field to pin the deployed version without modifying the base deployment manifests directly.

```yaml
# deploy/k8s/production/kustomization.yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: bugbarn-production
resources:
  - namespace.yaml
  - pvc.yaml
  - writer-deployment.yaml
  - writer-service.yaml
  - reader-deployment.yaml
  - reader-service.yaml
  - reader-hpa.yaml
  - redis-queue-deployment.yaml
  - redis-queue-service.yaml
  - web-deployment.yaml
  - web-service.yaml
  - ingress.yaml
images:
  - name: bugbarn/service
    newName: ghcr.io/webwiebe/bugbarn/service
    newTag: v1.2.3
  - name: bugbarn/web
    newName: ghcr.io/webwiebe/bugbarn/web
    newTag: v1.2.3
```

To deploy a new version, update `newTag` in the relevant environment's `kustomization.yaml` and apply:

```sh
kubectl apply -k deploy/k8s/production/
```
