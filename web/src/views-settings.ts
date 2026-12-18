// Settings view: settings/projects/groups/aliases/keys/system loading,
// rendering and action wiring. The mutations live in views-settings-actions.ts.
import { restoreProjectList, snapshotProjectList, wireProjectList, type ProjectListSnapshot } from "./project-filter.js";
import { renderSettingsViewMarkup, type SettingsViewModel } from "./components.js";
import { normalizeList, normalizeObject } from "./records.js";
import { errorMessage, escapeHtml } from "./format.js";
import type { ApiAlias, ApiApiKey, ApiEnvironment, ApiKeyRequest, ApiProject, ApiProjectGroup, ApiSettings, VolumeDefaults } from "./types.js";
import { elements, liveWindowMinutes, setActiveView, setStatus, state } from "./core.js";
import { isPending, projectSlug } from "./records.js";
import { fetchJson, fetchProjectJson, logout, postJson } from "./http.js";
import { DEFAULT_LIMITS, wireVolumeActions } from "./views-volume.js";
import { renderProjectSwitcher } from "./views-projects.js";
import {
  addProjectToGroup, approveProject, createAlias, createApiKey, revokeApiKey, createGroup, deleteAlias, deleteGroup, deleteProject,
  removeProjectFromGroup, resolveKeyRequest, saveFunnelbarnUrl, setSettingsReload,
} from "./views-settings-actions.js";

// listField reads payload[key] as a list, or an empty list when the fetch
// failed or the key is absent.
function listField<T>(payload: unknown, key: string): T[] {
  return payload ? ((payload as Record<string, unknown>)[key] as T[] ?? []) : [];
}

export async function loadSettings(): Promise<void> {
  try {
    const [settingsPayload, keysPayload, projectsPayload, groupsPayload, aliasesPayload, keyRequestsPayload] = await Promise.all([
      fetchJson("/api/v1/settings", true),
      fetchJson("/api/v1/apikeys", true).catch(() => null),
      // ?usage=true: the settings screen is the only view that renders the
      // per-project counts, and computing them is expensive enough that every
      // other caller opts out.
      fetchJson("/api/v1/projects?usage=true", true).catch(() => null),
      fetchJson("/api/v1/groups", true).catch(() => null),
      fetchJson("/api/v1/aliases", true).catch(() => null),
      fetchJson("/api/v1/key-requests", true).catch(() => null),
    ]);
    state.settings = settingsPayload ? normalizeObject<ApiSettings>(settingsPayload, "settings") : null;
    state.apiKeys = keysPayload ? normalizeList<ApiApiKey>(keysPayload as Record<string, unknown>, "apiKeys") : [];
    if (projectsPayload) {
      state.projects = normalizeList<ApiProject>(projectsPayload, "projects");
      const defaults = (projectsPayload as Record<string, unknown>)["defaults"];
      state.volumeDefaults = defaults ? (defaults as VolumeDefaults) : DEFAULT_LIMITS;
    }
    state.groups = listField<ApiProjectGroup>(groupsPayload, "groups");
    state.aliases = listField<ApiAlias>(aliasesPayload, "aliases");
    state.keyRequests = keyRequestsPayload ? normalizeList<ApiKeyRequest>(keyRequestsPayload as Record<string, unknown>, "keyRequests") : [];
    renderProjectSwitcher();
    if (onSettings()) renderSettingsView();
    if (state.settingsTab === "projects") void loadProjectEnvironments();
  } catch (error) {
    state.settings = null;
    if (onSettings()) renderSettingsView(error);
  }
}

function onSettings(): boolean {
  return state.currentRoute === "settings";
}

// The API lists environments per project, so each active project is asked
// for its own; the rows then show them inline. A failed project shows none.
async function loadProjectEnvironments(): Promise<void> {
  const active = state.projects.filter((p) => !isPending(p));
  const entries = await Promise.all(active.map(async (p) => {
    const slug = projectSlug(p);
    const payload = await fetchProjectJson("/api/v1/environments", slug).catch(() => null);
    return [slug, listField<ApiEnvironment>(payload, "environments")] as const;
  }));
  state.projectEnvironments = Object.fromEntries(entries);
  if (onSettings() && state.settingsTab === "projects") renderSettingsView();
}

setSettingsReload(loadSettings);

export async function loadSdkInfo(): Promise<void> {
  const el = document.getElementById("sdk-info");
  if (!el) return;
  try {
    const res = await fetch("/packages/typescript/latest.json");
    if (!res.ok) throw new Error(`${res.status}`);
    const info = await res.json() as { version: string; filename: string; url: string };
    const absUrl = `${window.location.origin}${info.url}`;
    el.innerHTML = `
      <div class="kv"><span>Version</span><span>${escapeHtml(info.version)}</span></div>
      <div class="kv"><span>Tarball URL</span><code class="sdk-url">${escapeHtml(absUrl)}</code></div>
      <div class="kv"><span>Install</span><code class="sdk-url">pnpm add ${escapeHtml(absUrl)}</code></div>
    `;
  } catch {
    el.innerHTML = `<div class="kv"><span>Status</span><span>Package not yet published — deploy the web container first.</span></div>`;
  }
}

export function renderSettingsView(error: unknown = null): void {
  setActiveView("overview");
  elements.detailTitle.textContent = "Settings";
  elements.detailBody.innerHTML = "";
  renderSettingsBody(error);
}

// renderSettingsBody replaces the Settings markup and keeps what the user set on
// the project controls. The router renders Settings from cached state, and
// loadSettings renders it again when its fetches land.
function renderSettingsBody(error: unknown): void {
  const kept = snapshotProjectList(elements.overviewView);
  elements.overviewView.innerHTML = renderSettingsViewMarkup(settingsViewModel(error));
  wireSettingsActions(kept);
}

// A reader can answer a moment behind the writer, so a key just created may be
// missing from the listing and a key just revoked may still be in it.
function visibleApiKeys(): ApiApiKey[] {
  const keys = state.apiKeys.filter((k) => !state.revokedKeyIds.has(String(k["id"] ?? k["ID"])));
  const created = state.newApiKey?.row;
  if (created && !keys.some((k) => String(k["id"]) === String(created["id"]))) keys.push(created);
  return keys;
}

function settingsViewModel(error: unknown): SettingsViewModel {
  return {
    settings: state.settings,
    username: state.username,
    apiKeys: visibleApiKeys(),
    newApiKey: state.newApiKey,
    error,
    projects: state.projects,
    groups: state.groups,
    aliases: state.aliases,
    tab: state.settingsTab,
    keyRequests: state.keyRequests,
    environments: state.projectEnvironments,
    volumeDefaults: state.volumeDefaults ?? DEFAULT_LIMITS,
  };
}

// The value of a new key is held in memory only while the keys page is open.
window.addEventListener("hashchange", () => {
  if (!location.hash.startsWith("#/settings/keys")) state.newApiKey = null;
});

function wireApiKeys(): void {
  const form = elements.overviewView.querySelector<HTMLFormElement>("#create-key-form");
  form?.addEventListener("submit", (event) => {
    event.preventDefault();
    void createApiKey(form);
  });
  const copy = elements.overviewView.querySelector<HTMLButtonElement>("#copy-new-key");
  copy?.addEventListener("click", () => {
    void navigator.clipboard.writeText(state.newApiKey?.key ?? "");
    copy.textContent = "Copied";
  });
  elements.overviewView.querySelector<HTMLButtonElement>("#dismiss-new-key")?.addEventListener("click", () => {
    state.newApiKey = null;
    renderSettingsBody(null);
  });
}

function wireSettingsActions(kept: ProjectListSnapshot | null): void {
  const settingsForm = elements.overviewView.querySelector<HTMLFormElement>("#settings-form");

  settingsForm?.addEventListener("submit", (event) => {
    event.preventDefault();
    void submitSettingsForm(settingsForm);
  });

  const copySetupBtn = elements.overviewView.querySelector<HTMLButtonElement>("#copy-setup-url");
  copySetupBtn?.addEventListener("click", () => {
    const urlEl = elements.overviewView.querySelector<HTMLElement>("#setup-url");
    if (urlEl) {
      void navigator.clipboard.writeText(urlEl.textContent || "");
      copySetupBtn.textContent = "✓";
      setTimeout(() => { copySetupBtn.textContent = "⧉"; }, 1500);
    }
  });

  const logoutBtn = elements.overviewView.querySelector<HTMLButtonElement>("#settings-logout");
  logoutBtn?.addEventListener("click", () => { void logout(); });

  wireProjectListControls(kept);
  wireVolumeActions(elements.overviewView, loadSettings);

  bindClicks(elements.overviewView, clickActions);
  bindSubmits(elements.overviewView, submitActions);

  wireApiKeys();

  // Group actions
  const createGroupForm = elements.overviewView.querySelector<HTMLFormElement>("#create-group-form");
  createGroupForm?.addEventListener("submit", (e) => {
    e.preventDefault();
    const data = new FormData(createGroupForm);
    const name = String(data.get("name") || "").trim();
    if (name) void createGroup(name);
  });

  // Alias actions
  const createAliasForm = elements.overviewView.querySelector<HTMLFormElement>("#create-alias-form");
  createAliasForm?.addEventListener("submit", (e) => {
    e.preventDefault();
    const data = new FormData(createAliasForm);
    const alias = String(data.get("alias") || "").trim();
    const project = String(data.get("project") || "").trim();
    if (alias && project) void createAlias(alias, project);
  });
}

// An action table pairs a data attribute with the handler that gets its value.
// "approve-project" binds every [data-approve-project] element and hands the
// handler dataset.approveProject, skipping elements whose value is empty.
type ActionTable<T extends HTMLElement> = ReadonlyArray<readonly [attr: string, handler: (value: string, el: T) => void]>;

const clickActions: ActionTable<HTMLButtonElement> = [
  ["approve-project", (slug, btn) => void approveProject(slug, btn)],
  ["approve-key-request", (id, btn) => void resolveKeyRequest(id, "approve", btn)],
  ["deny-key-request", (id, btn) => void resolveKeyRequest(id, "deny", btn)],
  ["delete-project", (slug, btn) => void deleteProject(slug, btn)],
  ["revoke-key", (id, btn) => void revokeApiKey(id, btn.dataset["keyName"] ?? "", btn)],
  ["delete-group", (slug) => void deleteGroup(slug)],
  ["remove-from-group", (slug) => void removeProjectFromGroup(slug)],
  ["delete-alias", (slug) => void deleteAlias(slug)],
];

const submitActions: ActionTable<HTMLFormElement> = [
  ["funnelbarn-form", (slug, form) => void saveFunnelbarnUrl(slug, form)],
  ["add-to-group", (groupSlug, form) => {
    const slug = form.querySelector<HTMLSelectElement>("select")?.value;
    if (slug) void addProjectToGroup(groupSlug, slug);
  }],
];

function bindClicks(root: ParentNode, table: ActionTable<HTMLButtonElement>): void {
  bindActions(root, table, "click");
}

function bindSubmits(root: ParentNode, table: ActionTable<HTMLFormElement>): void {
  bindActions(root, table, "submit");
}

function bindActions<T extends HTMLElement>(root: ParentNode, table: ActionTable<T>, type: "click" | "submit"): void {
  for (const [attr, handler] of table) {
    const key = attr.replace(/-([a-z])/g, (_, c: string) => c.toUpperCase());
    root.querySelectorAll<T>(`[data-${attr}]`).forEach((el) => {
      el.addEventListener(type, (event) => {
        if (type === "submit") event.preventDefault();
        const value = el.dataset[key];
        if (value) handler(value, el);
      });
    });
  }
}

function wireProjectListControls(kept: ProjectListSnapshot | null): void {
  const list = elements.overviewView.querySelector<HTMLElement>("#project-list");
  if (!list) return;
  const controls = {
    list,
    filter: elements.overviewView.querySelector<HTMLInputElement>("#project-filter"),
    sort: elements.overviewView.querySelector<HTMLSelectElement>("#project-sort"),
    status: elements.overviewView.querySelector<HTMLSelectElement>("#project-status-filter"),
  };
  wireProjectList(controls);
  restoreProjectList(controls, kept);
}


async function submitSettingsForm(form: HTMLFormElement): Promise<void> {
  const data = new FormData(form);
  try {
    await postJson("/api/v1/settings", {
      displayName: String(data.get("displayName") || ""),
      timezone: String(data.get("timezone") || ""),
      defaultEnvironment: String(data.get("defaultEnvironment") || ""),
      liveWindowMinutes: Number(data.get("liveWindowMinutes") || liveWindowMinutes),
      stacktraceContextLines: Number(data.get("stacktraceContextLines") || 3),
    });
    setStatus("Settings saved.");
    await loadSettings();
  } catch (error) {
    setStatus(`Settings unavailable: ${errorMessage(error)}`);
  }
}
