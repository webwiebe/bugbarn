// Settings view: settings/projects/groups/aliases/keys/system loading,
// rendering, action wiring, and all the project/group/alias mutations.
import { restoreProjectList, snapshotProjectList, wireProjectList, type ProjectListSnapshot } from "./project-filter.js";
import { renderSettingsViewMarkup, type SettingsViewModel } from "./components.js";
import { fetchSystemHealth } from "./health-api.js";
import { normalizeList, normalizeObject, projectSlug } from "./records.js";
import { errorMessage, escapeHtml } from "./format.js";
import type { ApiAlias, ApiApiKey, ApiEnvironment, ApiKeyRequest, ApiProject, ApiProjectGroup, ApiSettings } from "./types.js";
import { elements, liveWindowMinutes, setActiveView, setStatus, showFlash, state } from "./core.js";
import { apiFetch, fetchJson, logout, postFormData, postJson } from "./http.js";
import { checkPendingProjects, renderProjectSwitcher } from "./views-projects.js";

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
    if (state.currentRoute === "settings") renderSettingsView();
  } catch (error) {
    state.settings = null;
    if (state.currentRoute === "settings") renderSettingsView(error);
  }
}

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

interface SettingsAction {
  /** The button that started the action; it shows the busy state. */
  btn?: HTMLButtonElement | null;
  request: () => Promise<unknown>;
  success: string;
  /** The error flash reads "<failure>: <reason>". */
  failure: string;
  /** Runs after the settings have been reloaded. */
  afterReload?: () => void;
}

// runSettingsAction owns what every settings mutation shares: the busy button,
// the success flash, the reload, and the error flash that restores the button.
async function runSettingsAction({ btn, request, success, failure, afterReload }: SettingsAction): Promise<void> {
  const label = btn?.textContent ?? "";
  if (btn) { btn.disabled = true; btn.textContent = "…"; }
  try {
    await request();
    showFlash(success, "success");
    await loadSettings();
    afterReload?.();
  } catch (error) {
    if (btn) { btn.disabled = false; btn.textContent = label; }
    showFlash(`${failure}: ${errorMessage(error)}`, "error", 8000);
  }
}

// requireOk throws for a failed response, with the detail the server sent or
// the status text.
async function requireOk(res: Response, detail: (res: Response) => Promise<string> = async () => ""): Promise<void> {
  if (!res.ok) throw new Error((await detail(res)) || res.statusText);
}

async function sendDelete(path: string, detail?: (res: Response) => Promise<string>): Promise<void> {
  await requireOk(await apiFetch(path, { method: "DELETE" }), detail);
}

function approveProject(slug: string, btn?: HTMLButtonElement): Promise<void> {
  return runSettingsAction({
    btn,
    request: async () => {
      await postJson(`/api/v1/projects/${encodeURIComponent(slug)}/approve`, {});
      window.funnelbarn?.track("project_approved", { slug });
    },
    success: `Project "${slug}" approved.`,
    failure: "Approve failed",
    afterReload: () => void checkPendingProjects(),
  });
}

function resolveKeyRequest(id: string, action: "approve" | "deny", btn: HTMLButtonElement): Promise<void> {
  return runSettingsAction({
    btn,
    request: () => postJson(`/api/v1/key-requests/${encodeURIComponent(id)}/${action}`, {}),
    success: action === "approve" ? "Key request approved. The agent can now collect its key." : "Key request denied.",
    failure: `Key request ${action} failed`,
  });
}

async function saveFunnelbarnUrl(slug: string, form: HTMLFormElement): Promise<void> {
  const input = form.querySelector<HTMLInputElement>("input[name=funnelbarn_url]");
  if (!input) return;
  const url = input.value.trim();
  await runSettingsAction({
    btn: form.querySelector<HTMLButtonElement>("button[type=submit]"),
    request: async () => {
      const res = await apiFetch(`/api/v1/projects/${encodeURIComponent(slug)}/funnelbarn`, {
        method: "PUT",
        body: JSON.stringify({ funnelbarn_url: url }),
      });
      await requireOk(res, async (r) => (await r.text().catch(() => "")).trim());
    },
    success: url === "" ? `FunnelBarn link cleared for ${slug}.` : `FunnelBarn link saved for ${slug}.`,
    failure: "Saving the FunnelBarn link failed",
  });
}

async function deleteProject(slug: string, btn?: HTMLButtonElement): Promise<void> {
  if (!confirm(`Delete project "${slug}"? This will remove all its issues and events.`)) return;
  await runSettingsAction({
    btn,
    request: async () => {
      await sendDelete(`/api/v1/projects/${encodeURIComponent(slug)}`, async (res) => {
        const body = await res.json().catch(() => ({})) as Record<string, string>;
        return body.error ?? "";
      });
      window.funnelbarn?.track("project_deleted", { slug });
    },
    success: `Project "${slug}" deleted.`,
    failure: "Delete failed",
    afterReload: () => void checkPendingProjects(),
  });
}

function createGroup(name: string): Promise<void> {
  return runSettingsAction({
    request: async () => {
      await postJson("/api/v1/groups", { name });
      window.funnelbarn?.track("project_group_created", { name });
    },
    success: `Group "${name}" created.`,
    failure: "Create group failed",
  });
}

async function deleteGroup(slug: string): Promise<void> {
  if (!confirm(`Delete group "${slug}"? Projects will be ungrouped but not deleted.`)) return;
  await runSettingsAction({
    request: () => sendDelete(`/api/v1/groups/${encodeURIComponent(slug)}`),
    success: `Group "${slug}" deleted.`,
    failure: "Delete group failed",
  });
}

function addProjectToGroup(groupSlug: string, slug: string): Promise<void> {
  return runSettingsAction({
    request: () => postJson(`/api/v1/groups/${encodeURIComponent(groupSlug)}/projects`, { project: slug }),
    success: `"${slug}" added to group.`,
    failure: "Add to group failed",
  });
}

function removeProjectFromGroup(slug: string): Promise<void> {
  return runSettingsAction({
    request: () => {
      const group = state.groups.find(g => state.projects.find(p => projectSlug(p) === slug && p.group_id === g.id));
      if (!group) throw new Error("project not in a group");
      return sendDelete(`/api/v1/groups/${encodeURIComponent(group.slug)}/projects/${encodeURIComponent(slug)}`);
    },
    success: `"${slug}" removed from group.`,
    failure: "Remove from group failed",
  });
}

function createAlias(alias: string, project: string): Promise<void> {
  return runSettingsAction({
    request: async () => {
      await postJson("/api/v1/aliases", { alias, project });
      window.funnelbarn?.track("project_alias_created", { alias, project });
    },
    success: `Alias "${alias}" → "${project}" created.`,
    failure: "Create alias failed",
  });
}

function deleteAlias(aliasSlug: string): Promise<void> {
  return runSettingsAction({
    request: () => sendDelete(`/api/v1/aliases/${encodeURIComponent(aliasSlug)}`),
    success: `Alias "${aliasSlug}" deleted.`,
    failure: "Delete alias failed",
  });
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

async function submitSourceMapsForm(form: HTMLFormElement): Promise<void> {
  const data = new FormData(form);
  try {
    await postFormData("/api/v1/source-maps", data);
    window.funnelbarn?.track("sourcemaps_uploaded");
    setStatus("Source maps uploaded.");
  } catch (error) {
    setStatus(`Source map upload unavailable: ${errorMessage(error)}`);
  }
}
