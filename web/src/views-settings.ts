// Settings view: settings/projects/groups/aliases/keys/system loading,
// rendering and action wiring. The mutations live in views-settings-actions.ts.
import { restoreProjectList, snapshotProjectList, wireProjectList, type ProjectListSnapshot } from "./project-filter.js";
import { renderSettingsViewMarkup, type SettingsViewModel } from "./components.js";
import { fetchSystemHealth } from "./health-api.js";
import { normalizeList, normalizeObject } from "./records.js";
import { errorMessage, escapeHtml } from "./format.js";
import type { ApiAlias, ApiApiKey, ApiEnvironment, ApiKeyRequest, ApiProject, ApiProjectGroup, ApiSettings } from "./types.js";
import { elements, liveWindowMinutes, setActiveView, setStatus, state } from "./core.js";
import { fetchJson, logout, postFormData, postJson } from "./http.js";
import { renderProjectSwitcher } from "./views-projects.js";
import {
  addProjectToGroup, approveProject, createAlias, createGroup, deleteAlias, deleteGroup, deleteProject,
  removeProjectFromGroup, resolveKeyRequest, saveFunnelbarnUrl, setSettingsReload,
} from "./views-settings-actions.js";

// listField reads payload[key] as a list, or an empty list when the fetch
// failed or the key is absent.
function listField<T>(payload: unknown, key: string): T[] {
  return payload ? ((payload as Record<string, unknown>)[key] as T[] ?? []) : [];
}

export async function loadSettings(): Promise<void> {
  try {
    const [settingsPayload, keysPayload, projectsPayload, groupsPayload, aliasesPayload, keyRequestsPayload, environmentsPayload] = await Promise.all([
      fetchJson("/api/v1/settings", true),
      fetchJson("/api/v1/apikeys", true).catch(() => null),
      // ?usage=true: the settings screen is the only view that renders the
      // per-project counts, and computing them is expensive enough that every
      // other caller opts out.
      fetchJson("/api/v1/projects?usage=true", true).catch(() => null),
      fetchJson("/api/v1/groups", true).catch(() => null),
      fetchJson("/api/v1/aliases", true).catch(() => null),
      fetchJson("/api/v1/key-requests", true).catch(() => null),
      // The environments of the selected project; the API has no all-projects form.
      state.currentProject === "__all" ? Promise.resolve(null) : fetchJson("/api/v1/environments", true).catch(() => null),
    ]);
    state.environments = listField<ApiEnvironment>(environmentsPayload, "environments");
    state.settings = settingsPayload ? normalizeObject<ApiSettings>(settingsPayload, "settings") : null;
    state.apiKeys = keysPayload ? normalizeList<ApiApiKey>(keysPayload as Record<string, unknown>, "apiKeys") : [];
    if (projectsPayload) state.projects = normalizeList<ApiProject>(projectsPayload, "projects");
    state.groups = listField<ApiProjectGroup>(groupsPayload, "groups");
    state.aliases = listField<ApiAlias>(aliasesPayload, "aliases");
    state.keyRequests = keyRequestsPayload ? normalizeList<ApiKeyRequest>(keyRequestsPayload as Record<string, unknown>, "keyRequests") : [];
    renderProjectSwitcher();
    if (onSettingsOverview()) renderSettingsView();
  } catch (error) {
    state.settings = null;
    if (onSettingsOverview()) renderSettingsView(error);
  }
}

// The Volume tab renders itself (loadVolume); a settings reload must not draw
// the overview over it.
function onSettingsOverview(): boolean {
  return state.currentRoute === "settings" && state.settingsTab !== "volume";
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

let systemHealthLoading = false;

export function renderSettingsView(error: unknown = null): void {
  setActiveView("overview");
  elements.detailTitle.textContent = "Settings";
  elements.detailBody.innerHTML = "";
  renderSettingsBody(error);
  if (state.settingsTab === "system") {
    void loadSystemHealth();
  }
}

// loadSystemHealth fetches the detailed health endpoint and re-renders the
// System tab. It is best-effort: a fetch failure leaves the existing snapshot in
// place rather than blanking the panel.
async function loadSystemHealth(): Promise<void> {
  if (systemHealthLoading) return;
  systemHealthLoading = true;
  try {
    state.systemHealth = await fetchSystemHealth();
  } catch {
    // Leave state.systemHealth as-is; the panel shows the last good value.
  } finally {
    systemHealthLoading = false;
  }
  if (state.currentRoute === "settings" && state.settingsTab === "system") {
    renderSettingsBody(null);
  }
}

// renderSettingsBody replaces the Settings markup and keeps what the user set on
// the project controls. The router renders Settings from cached state, and
// loadSettings renders it again when its fetches land.
function renderSettingsBody(error: unknown): void {
  const kept = snapshotProjectList(elements.overviewView);
  elements.overviewView.innerHTML = renderSettingsViewMarkup(settingsViewModel(error));
  wireSettingsActions(kept);
}

function settingsViewModel(error: unknown): SettingsViewModel {
  return {
    settings: state.settings,
    username: state.username,
    apiKeys: state.apiKeys,
    error,
    projects: state.projects,
    groups: state.groups,
    aliases: state.aliases,
    tab: state.settingsTab,
    systemHealth: state.systemHealth,
    keyRequests: state.keyRequests,
    environments: state.environments,
    currentProject: state.currentProject,
  };
}

function wireSettingsActions(kept: ProjectListSnapshot | null): void {
  const settingsForm = elements.overviewView.querySelector<HTMLFormElement>("#settings-form");
  const sourceMapForm = elements.overviewView.querySelector<HTMLFormElement>("#source-map-form");

  settingsForm?.addEventListener("submit", (event) => {
    event.preventDefault();
    void submitSettingsForm(settingsForm);
  });

  sourceMapForm?.addEventListener("submit", (event) => {
    event.preventDefault();
    void submitSourceMapsForm(sourceMapForm);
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

  bindClicks(elements.overviewView, clickActions);
  bindSubmits(elements.overviewView, submitActions);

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

/** The bundle a source map belongs to: the URL prefix plus the file name without `.map`. */
function bundleUrlFor(urlPrefix: string, fileName: string): string {
  const prefix = urlPrefix.trim();
  const base = fileName.replace(/\.map$/, "");
  if (!prefix || prefix.endsWith("/")) return prefix + base;
  return `${prefix}/${base}`;
}

async function submitSourceMapsForm(form: HTMLFormElement): Promise<void> {
  const data = new FormData(form);
  const files = Array.from(form.querySelector<HTMLInputElement>("input[name='files']")?.files ?? []);
  if (files.length === 0) {
    setStatus("Choose at least one source map file.");
    return;
  }
  let uploaded = 0;
  for (const file of files) {
    // The server takes one map per request: release, dist, bundle_url, source_map_name and source_map.
    const upload = new FormData();
    upload.set("release", String(data.get("release") || "").trim());
    const dist = String(data.get("dist") || "").trim();
    if (dist) upload.set("dist", dist);
    upload.set("bundle_url", bundleUrlFor(String(data.get("urlPrefix") || ""), file.name));
    upload.set("source_map_name", file.name);
    upload.set("source_map", file, file.name);
    try {
      await postFormData("/api/v1/source-maps", upload);
      uploaded += 1;
    } catch (error) {
      setStatus(`Source map upload unavailable: ${file.name}: ${errorMessage(error)}`);
      return;
    }
  }
  window.funnelbarn?.track("sourcemaps_uploaded", { files: uploaded });
  setStatus(uploaded === 1 ? "1 source map uploaded." : `${uploaded} source maps uploaded.`);
}
