// The API keys page: create a key, see the value once, list and revoke keys.
import { escapeAttr, escapeHtml, formatAge } from "../format.js";
import { isPending, projectName, projectSlug, readFirst } from "../records.js";
import type { ApiApiKey, ApiProject, NewApiKey } from "../types.js";

const SCOPES: ReadonlyArray<readonly [value: string, label: string, help: string]> = [
  ["ingest", "ingest", "can only send events and release markers; safe in a browser bundle"],
  ["read", "read", "can read issues, logs and releases; no changes"],
  ["full", "full", "has full API access; keep it server-side"],
];

export function renderSettingsKeys(apiKeys: ApiApiKey[], projects: ApiProject[], created: NewApiKey | null): string {
  const active = projects.filter((p) => !isPending(p));
  return `
    <div class="section">
      <h3>API keys</h3>
      <p class="muted">
        ${SCOPES.map(([, label, help]) => `<strong>${label}</strong> ${help}.`).join(" ")}
        BugBarn stores only a hash of each key.
      </p>
      ${created ? renderCreatedKey(created) : ""}
      ${renderKeyForm(active)}
      ${renderKeyList(apiKeys, projects)}
    </div>`;
}

function renderCreatedKey(created: NewApiKey): string {
  return `
    <div class="callout callout-info key-created" role="status">
      <strong>Key "${escapeHtml(created.name)}" created for ${escapeHtml(created.project)}.</strong>
      <p class="muted">Copy it now. It is shown once and cannot be retrieved later.</p>
      <div class="key-value">
        <code id="new-key-value">${escapeHtml(created.key)}</code>
        <button type="button" class="btn-sm" id="copy-new-key">Copy</button>
        <button type="button" class="btn-sm" id="dismiss-new-key">Done</button>
      </div>
    </div>`;
}

function renderKeyForm(projects: ApiProject[]): string {
  if (!projects.length) return `<p class="muted">Create a project first, then add a key for it.</p>`;
  const projectOptions = projects
    .map((p) => `<option value="${escapeAttr(projectSlug(p))}">${escapeHtml(projectName(p))}</option>`)
    .join("");
  const scopeOptions = SCOPES.map(([value, label]) => `<option value="${value}">${label}</option>`).join("");
  return `
    <form id="create-key-form" class="key-form">
      <label>Name<input name="name" type="text" maxlength="80" required placeholder="my-frontend"></label>
      <label>Project<select name="project">${projectOptions}</select></label>
      <label>Scope<select name="scope">${scopeOptions}</select></label>
      <button type="submit" class="btn">Create key</button>
    </form>`;
}

function formatDay(value: unknown): string {
  const date = new Date(value as string);
  return Number.isNaN(date.getTime()) ? "" : new Intl.DateTimeFormat(undefined, { dateStyle: "medium" }).format(date);
}

function renderKeyList(keys: ApiApiKey[], projects: ApiProject[]): string {
  if (!keys.length) return `<p class="muted">No API keys yet.</p>`;
  const slugById = new Map(projects.map((p) => [String(readFirst(p, ["id", "ID"]) ?? ""), projectSlug(p)]));
  const rows = keys.map((k) => {
    const id = String(readFirst(k, ["id", "ID"]) ?? "");
    const name = String(readFirst(k, ["name", "Name"]) ?? "—");
    const scope = String(readFirst(k, ["scope", "Scope"]) || "full");
    const project = slugById.get(String(readFirst(k, ["projectId", "ProjectID"]) ?? "")) ?? "";
    const hint = String(readFirst(k, ["hint"]) ?? "");
    const created = formatDay(readFirst(k, ["createdAt", "CreatedAt"]));
    const lastUsed = readFirst(k, ["lastUsedAt", "LastUsedAt"]);
    return `<div class="key-row">
      <span class="key-name">${escapeHtml(name)}</span>
      <span class="key-meta">
        <span class="chip chip-${escapeAttr(scope)}">${escapeHtml(scope)}</span>
        <span class="key-project">${escapeHtml(project)}</span>
        <code class="key-hint">${hint ? escapeHtml(hint) : "—"}</code>
        <span class="key-created-at">${escapeHtml(created)}</span>
        <span class="key-used">${lastUsed ? `${escapeHtml(formatAge(lastUsed))} ago` : "never"}</span>
      </span>
      <button type="button" class="btn-sm btn-danger" data-revoke-key="${escapeAttr(id)}" data-key-name="${escapeAttr(name)}">Revoke</button>
    </div>`;
  });
  return `<div class="key-list">
    <div class="key-row key-head" aria-hidden="true">
      <span>Name</span>
      <span class="key-meta"><span>Scope</span><span>Project</span><span>Key</span><span>Created</span><span>Last used</span></span>
      <span></span>
    </div>
    ${rows.join("")}
  </div>`;
}
