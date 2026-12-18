import { escapeHtml } from "../format.js";
import type { IngestHealth, SystemHealth } from "../types.js";

// spoolBacklogLabel shows the writer spool's unprocessed bytes, or "n/a" when
// this instance cannot see the writer's spool.
function spoolBacklogLabel(ingest: IngestHealth | null, fmtBytes: (n: number) => string): string {
  if (!ingest || !ingest.spoolBacklogKnown) return "n/a";
  return fmtBytes(ingest.spoolBacklogBytes ?? 0);
}

export function renderSystemViewMarkup(health: SystemHealth | null): string {
  if (!health) {
    return `<div class="section"><h3>System health</h3><p class="muted">Loading…</p></div>`;
  }

  const ingest = health.ingest ?? null;
  const ok = ingest ? ingest.healthy : health.status === "ok";
  const statusChip = ok
    ? `<span class="chip">healthy</span>`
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

  const reasons = ingest && ingest.reasons && ingest.reasons.length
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
      <p class="muted">Liveness of the write path that turns received events into stored issues. A stall here is what caused the 5-day silent outage; this panel and the <code>/api/v1/health?detail=true</code> probe now surface it.</p>
      ${reasons}
      ${stats}
    </div>`;
}
