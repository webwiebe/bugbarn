// Settings mutations: every approve, delete, create and save the Settings view
// offers, run through runSettingsAction (busy button, flash, reload, error flash).
import { errorMessage } from "./format.js";
import { state, showFlash, projectKey, groupKey } from "./core.js";
import { apiFetch, postJson } from "./http.js";
import { projectSlug } from "./records.js";
import { checkPendingProjects } from "./views-projects.js";

// views-settings.ts owns loadSettings and registers it here, so this module
// does not import the view that imports it.
let reloadSettings: () => Promise<void> = async () => {};

export function setSettingsReload(reload: () => Promise<void>): void {
  reloadSettings = reload;
}

interface SettingsAction {
  /** The button that started the action; it shows the busy state. */
  btn?: HTMLButtonElement | null;
  request: () => Promise<unknown>;
  /** The success flash; empty for an action whose page already confirms it. */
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
    if (success) showFlash(success, "success");
    await reloadSettings();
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

export function approveProject(slug: string, btn?: HTMLButtonElement): Promise<void> {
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

export async function createApiKey(form: HTMLFormElement): Promise<void> {
  const data = new FormData(form);
  const name = String(data.get("name") || "").trim();
  const project = String(data.get("project") || "");
  const scope = String(data.get("scope") || "full");
  if (!name || !project) return;
  await runSettingsAction({
    btn: form.querySelector<HTMLButtonElement>("button[type=submit]"),
    request: async () => {
      const { key, ...row } = await postJson("/api/v1/apikeys", { name, project, scope }) as { key?: string };
      if (!key) throw new Error("the server returned no key");
      state.newApiKey = { name, project, key, row };
      window.funnelbarn?.track("api_key_created", { scope });
    },
    success: "",
    failure: "Creating the key failed",
  });
}

export async function revokeApiKey(id: string, name: string, btn?: HTMLButtonElement): Promise<void> {
  if (!confirm(`Revoke key "${name}"? Anything using it stops working.`)) return;
  await runSettingsAction({
    btn,
    request: async () => {
      await sendDelete(`/api/v1/apikeys/${encodeURIComponent(id)}`);
      state.revokedKeyIds.add(id);
      window.funnelbarn?.track("api_key_revoked", { id });
    },
    success: `Key "${name}" revoked.`,
    failure: "Revoking the key failed",
  });
}

export function resolveKeyRequest(id: string, action: "approve" | "deny", btn: HTMLButtonElement): Promise<void> {
  return runSettingsAction({
    btn,
    request: () => postJson(`/api/v1/key-requests/${encodeURIComponent(id)}/${action}`, {}),
    success: action === "approve" ? "Key request approved. The agent can now collect its key." : "Key request denied.",
    failure: `Key request ${action} failed`,
  });
}

export async function saveFunnelbarnUrl(slug: string, form: HTMLFormElement): Promise<void> {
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

export async function deleteProject(slug: string, btn?: HTMLButtonElement): Promise<void> {
  if (!confirm(`Delete project "${slug}"? This will remove all its issues and events.`)) return;
  await runSettingsAction({
    btn,
    request: async () => {
      await sendDelete(`/api/v1/projects/${encodeURIComponent(slug)}`, async (res) => {
        const body = await res.json().catch(() => ({})) as Record<string, string>;
        return body.error ?? "";
      });
      // A deleted project left selected would scope every request to a slug no
      // project has, and the next load would restore it from localStorage.
      if (state.currentProject === slug) {
        state.currentProject = "__all";
        localStorage.removeItem(projectKey);
      }
      window.funnelbarn?.track("project_deleted", { slug });
    },
    success: `Project "${slug}" deleted.`,
    failure: "Delete failed",
    afterReload: () => void checkPendingProjects(),
  });
}

export function createGroup(name: string): Promise<void> {
  return runSettingsAction({
    request: async () => {
      await postJson("/api/v1/groups", { name });
      window.funnelbarn?.track("project_group_created", { name });
    },
    success: `Group "${name}" created.`,
    failure: "Create group failed",
  });
}

export async function deleteGroup(slug: string): Promise<void> {
  if (!confirm(`Delete group "${slug}"? Projects will be ungrouped but not deleted.`)) return;
  await runSettingsAction({
    request: async () => {
      await sendDelete(`/api/v1/groups/${encodeURIComponent(slug)}`);
      if (state.currentGroup === slug) {
        state.currentGroup = null;
        localStorage.removeItem(groupKey);
      }
    },
    success: `Group "${slug}" deleted.`,
    failure: "Delete group failed",
  });
}

export function addProjectToGroup(groupSlug: string, slug: string): Promise<void> {
  return runSettingsAction({
    request: () => postJson(`/api/v1/groups/${encodeURIComponent(groupSlug)}/projects`, { project: slug }),
    success: `"${slug}" added to group.`,
    failure: "Add to group failed",
  });
}

export function removeProjectFromGroup(slug: string): Promise<void> {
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

export function createAlias(alias: string, project: string): Promise<void> {
  return runSettingsAction({
    request: async () => {
      await postJson("/api/v1/aliases", { alias, project });
      window.funnelbarn?.track("project_alias_created", { alias, project });
    },
    success: `Alias "${alias}" → "${project}" created.`,
    failure: "Create alias failed",
  });
}

export function deleteAlias(aliasSlug: string): Promise<void> {
  return runSettingsAction({
    request: () => sendDelete(`/api/v1/aliases/${encodeURIComponent(aliasSlug)}`),
    success: `Alias "${aliasSlug}" deleted.`,
    failure: "Delete alias failed",
  });
}
