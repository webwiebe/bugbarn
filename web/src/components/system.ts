import { escapeHtml } from "../format.js";
import type { IngestHealth, SystemHealth } from "../types.js";

// spoolBacklogLabel shows the writer spool's unprocessed bytes, or "n/a" when
// this instance cannot see the writer's spool.
function spoolBacklogLabel(ingest: IngestHealth | null, fmtBytes: (n: number) => string): string {
  if (!ingest || !ingest.spoolBacklogKnown) return "n/a";
  return fmtBytes(ingest.spoolBacklogBytes ?? 0);
}

type Verdict = "healthy" | "idle" | "unhealthy";

// A quiet instance is idle. Without a queue to consult, the monitor can only
// report "no event persisted for ..."; with the spool empty and nothing failed
// that is no traffic, and red stays for a backlog, a stalled spool or a write
// error.
function ingestVerdict(ingest: IngestHealth | null, statusOk: boolean): Verdict {
  if (!ingest) return statusOk ? "healthy" : "unhealthy";
  if (ingest.healthy) return "healthy";
  const reasons = ingest.reasons ?? [];
  const onlyQuiet = reasons.length > 0 && reasons.every((r) => r.startsWith("no event persisted for"));
  const spoolEmpty = !ingest.spoolBacklogKnown || (ingest.spoolBacklogBytes ?? 0) === 0;
  const queueEmpty = !ingest.queueDepthKnown || ingest.queueDepth === 0;
  return onlyQuiet && spoolEmpty && queueEmpty ? "idle" : "unhealthy";
}

export function renderSystemViewMarkup(health: SystemHealth | null): string {
  if (!health) {
    return `<div class="section"><h3>System health</h3><p class="muted">Loading…</p></div>`;
  }

  const ingest = health.ingest ?? null;
  const verdict = ingestVerdict(ingest, health.status === "ok");
  const statusChip = verdict === "healthy"
    ? `<span class="chip">healthy</span>`
    : verdict === "idle"
      ? `<span class="chip">idle</span>`
      : `<span class="chip bad">unhealthy</span>`;

  const fmtAge = (secs: number): string => {
    if (!isFinite(secs) || secs < 0) return "—";
    if (secs < 90) return `${Math.round(secs)}s ago`;
    if (secs < 5400) return `${Math.round(secs / 60)}m ago`;
    if (secs < 172800) return `${Math.round(secs / 3600)}h ago`;
    return `${Math.round(secs / 86400)}d ago`;
  };
  const fmtBytes = (n: number): string => {
    if (!n) return "0 B";
    const units = ["B", "KB", "MB", "GB"];
    let v = n; let i = 0;
    while (v >= 1024 && i < units.length - 1) { v /= 1024; i++; }
    return `${v.toFixed(v >= 10 || i === 0 ? 0 : 1)} ${units[i]}`;
  };

  const reasons = verdict === "unhealthy" && ingest && ingest.reasons && ingest.reasons.length
    ? `<div class="callout callout-warn"><strong>Pipeline degraded</strong>${ingest.reasons.map(r => `<span>${escapeHtml(r)}</span>`).join("")}</div>`
    : "";

  const lastEvent = ingest
    ? (ingest.hasEvents ? fmtAge(ingest.lastEventAgeSeconds) : "no events yet")
    : "—";
  const backlog = ingest && ingest.queueDepthKnown ? String(ingest.queueDepth) : "n/a";
  const wal = ingest ? fmtBytes(ingest.walSizeBytes) : "—";
  const spool = spoolBacklogLabel(ingest, fmtBytes);

  const stats = ingest ? `
    <div class="stats-bar">
      <div class="stat"><span class="stat-value">${escapeHtml(lastEvent)}</span><span class="stat-label">Last event ingested</span></div>
      <div class="stat"><span class="stat-value">${escapeHtml(backlog)}</span><span class="stat-label">Write-queue backlog</span></div>
      <div class="stat"><span class="stat-value">${escapeHtml(spool)}</span><span class="stat-label">Spool backlog</span></div>
      <div class="stat"><span class="stat-value">${escapeHtml(wal)}</span><span class="stat-label">WAL size</span></div>
    </div>` : `<p class="muted">Ingest health is reported by reader and writer instances; no data available.</p>`;

  return `
    <div class="section">
      <h3>Ingest pipeline ${statusChip}</h3>
      <p class="muted">Whether received events are being turned into stored issues: when the last one was ingested, what waits in the write queue and the spool, and the size of the database log. Idle means the instance is quiet and nothing is waiting.</p>
      ${reasons}
      ${stats}
    </div>`;
}
