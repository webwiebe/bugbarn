# Vector agents

A Vector DaemonSet on each cluster ships security logs and host metrics to
BugBarn's telemetry endpoints (`POST /api/v1/telemetry/security` and
`/api/v1/telemetry/metrics`, see `docs/api.md`). BugBarn parses everything in
Go (`internal/secnorm`, `internal/hostmetrics`); Vector only reads, tags each
record with `source` and `host`, batches and buffers.

```
k8s/base/      DaemonSet, RBAC, namespace and the shared pipeline (vector.yaml)
k8s/k3s1/      homelab cluster (k3s1 + k3s2), ships to testing and production
k8s/layer7/    production node: sinks.yaml, secret.yaml
host/          agents for hosts outside the clusters (macOS, Linux), see below
tests/         `vector test` cases for the transforms
check.sh       runs the tests and validates every overlay and host config
```

## Sources

| Source | Read from | `source` |
|---|---|---|
| sshd, sudo, su, account changes | `/var/log/auth.log` on the host | `syslog` |
| k8s audit log | `/var/lib/rancher/k3s/server/logs/audit.log` | `k8saudit` |
| Traefik access log, JSON lines only | `kubernetes_logs` for the kube-system Traefik pods | `traefik` |
| CPU, load, memory, filesystems, network | `host_metrics` every 60s | metrics |
| BugBarn's own writer and reader logs (layer7 only) | `kubernetes_logs` for `app.kubernetes.io/name=bugbarn` in `bugbarn-production`, container `bugbarn` | log store |

Traefik lines in the default CLF format are dropped: behind Cloudflare they
carry no client IP. Both the Traefik JSON access log and the k8s audit log are
switched on in the k3s configuration (the k3s-infra repo), and the agents pick
them up once they exist. The agents drop Traefik lines for their own
`/api/v1/telemetry/` POSTs.

## BugBarn's own logs

`k8s/layer7/bugbarn-logs.yaml` ships the production writer's and readers' log
lines to `POST /api/v1/logs` under project `bugbarn`, so
`bb logs --project bugbarn` shows them after a deploy has replaced the pod.
slog's JSON lines keep every field; `time` becomes epoch milliseconds, which is
the only form the log endpoint reads, and `pod` and `role` (writer or reader)
are added. A line that is no JSON, such as a panic trace, ships as its
text at `warn` from stderr and `info` from stdout. ERROR records also still
become issues through selflog. Testing and staging ship nothing here.

The service writes no log line per log ingest request, so shipping does not
feed itself. `logs_api_key` in the layer7 `secret.yaml` holds the same
ingest-only key as `BUGBARN_SELF_API_KEY` in
`deploy/k8s/production/secret.yaml`, which is bound to `bugbarn`. Rotating that
key means writing both files. The `api_key` there is bound to `infra` and would
get 403 for the `bugbarn` project.

## Failed and slow requests (layer7)

`k8s/layer7/traefik-failed.yaml` keeps proxy requests with status 499 or 5xx, or
longer than 5 s, for 7 days (at most 200 MB) in one file per UTC hour. No
visitor address, header or query string is kept; path segments that hold an
address or look like a token are `:masked` (a token under 20 characters is not
recognised). Search on layer7:

```
sudo grep -h '"host":"example.org"' /var/lib/vector/traefik-failed/2026-12-31-*.jsonl
sudo grep -h '"status":502' /var/lib/vector/traefik-failed/*.jsonl
```

## Overlays and keys

Each overlay names its BugBarn in `sinks.yaml` and carries a SOPS-encrypted
`secret.yaml` (Secret `vector-bugbarn`, key `api_key`). The key is an ingest-scoped
key of the `infra` project, created inside the BugBarn pod:

```
kubectl -n <namespace> exec deploy/<bugbarn or bugbarn-writer> -c bugbarn -- \
  bugbarn apikey create --project infra --name vector-<overlay> --scope ingest
```

Encrypt it straight into `secret.yaml` without writing plaintext to disk. Vector
0.58 reads the key with its `directory` secret backend (`SECRET[bugbarn.api_key]`),
which works in headers only, which is why each overlay spells out its URIs.

k3s1 ships to testing in-cluster (for the end-to-end checks) and to production
over `https://bugbarn.wiebe.xyz`, so k3s1 and k3s2 show up in the production
Hosts and Security views. Its secret carries a second key, `prod_api_key`, which
is the production `vector-hosts` key from `host/secret.yaml`.

## Hosts outside the clusters

`host/` holds agents for machines that run no DaemonSet: the macOS CI mac-minis
and laptop, and any plain Linux box. Both ship to production BugBarn with one
shared ingest key of the `infra` project (`vector-hosts`), SOPS-encrypted in
`host/secret.yaml`.

| File | Host | Security source | `source` |
|---|---|---|---|
| `host/macos/vector.yaml` | macOS, per-user LaunchAgent | `log stream` for sshd, sshd-session, sudo, su | `macos` |
| `host/linux/vector.yaml` | Linux with systemd | journald for sshd, sudo, account changes | `syslog` |

Both also run `host_metrics`. Every host in the `vector_hosts` inventory group
(the macOS runners, `mini.local` and `ssd.wiebe.xyz`) gets the agent from
Ansible (`infra/roles/bugbarn-vector-host`), which decrypts the key locally. On
macOS it writes the key and runs `install.sh` when the files change or the agent
is not loaded. A failed install prints the exit code and the steps it recognises,
and when it recognises none, the command to run the installer by hand in a terminal
on the host. The output goes to no file. On
Debian/Ubuntu it installs the pinned Vector deb, writes the key and config to
`/etc/vector`, adds the vector user to `systemd-journal` and enables the
systemd service. Add a host by listing it under `[vector_hosts]`:

```
cd infra && make setup-vector-host
```

By hand on a mac, from a checkout of this repo:

```
sops -d --extract '["stringData"]["api_key"]' deploy/vector/host/secret.yaml |
  deploy/vector/host/macos/install.sh
```

`install.sh` downloads the pinned Vector into `~/.vector`, writes the key to
`~/.vector/secrets/api_key` (0600), fills in the `__VECTOR_HOME__` placeholder
(Vector does not expand env vars), validates and (re)loads the LaunchAgent
`xyz.wiebe.bugbarn.vector`. Re-run it to upgrade. The Linux deb version is
`bugbarn_vector_version` in the role defaults; keep it in step with `VERSION` in
`install.sh`.

## Deploying

`.woodpecker/vector.yaml` runs `check.sh` on every PR that touches this directory,
and on main applies the secret and `kubectl apply -k` per cluster, then waits on
`rollout status daemonset/vector`. Run `./deploy/vector/check.sh` locally before
pushing; it needs docker.
