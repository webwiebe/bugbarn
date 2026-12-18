// HTTP layer: authenticated fetch helpers (CSRF retry, project/group headers),
// session bootstrap, login/logout, and the login screen / OIDC redirect flow.
import { normalizeObject, readString } from "./records.js";
import { errorMessage } from "./format.js";
import { oidcDeniedLinks, oidcDeniedMessage } from "./oidc-denied.js";
import type { RawRecord } from "./types.js";
import {
  apiUrl,
  appFrame,
  httpUnauthorized,
  loginError,
  loginForm,
  loginScreen,
  setStatus,
  state,
  updateBBMenuUser,
  type OIDCRuntime,
} from "./core.js";
import { loadProjects, refreshAll } from "./app-actions.js";
import { stopLiveStream } from "./live.js";

export async function loadSession(): Promise<void> {
  try {
    const response = await fetch(apiUrl("/api/v1/me"), {
      credentials: "include",
      headers: { Accept: "application/json" },
    });
    state.authChecked = true;
    if (response.status === httpUnauthorized) {
      state.authRequired = true;
      state.authenticated = false;
      return;
    }
    if (!response.ok) {
      state.authRequired = false;
      state.authenticated = true;
      return;
    }
    const payload = normalizeObject<RawRecord>(await response.json());
    state.authRequired = Boolean(payload.authEnabled);
    state.authenticated = Boolean(payload.authenticated);
    state.username = readString(payload, ["username"]);
  } catch {
    state.authChecked = true;
    state.authRequired = false;
    state.authenticated = true;
  }
}

export async function logout(): Promise<void> {
  // Snapshot before /api/v1/logout clears the hint cookie — if this session
  // came from iambarn we must also end the IdP session, otherwise the SPA's
  // login screen would auto-redirect back into iambarn, iambarn would reuse
  // its still-valid session, and the user would bounce straight back in.
  const wasOIDC = document.cookie.split("; ").some((c) => c.startsWith("bugbarn_auth_method=oidc"));
  let serverLogoutURL = "";
  try {
    const res = await fetch(apiUrl("/api/v1/logout"), { method: "POST", credentials: "include" });
    if (res.ok) {
      const payload = normalizeObject<RawRecord>(await res.json());
      serverLogoutURL = readString(payload, ["logout_url"]);
    }
  } catch {
    // ignore network errors on logout
  }
  window.funnelbarn?.track("logout", state.username ? { username: state.username } : undefined);
  state.authenticated = false;
  state.username = "";
  stopLiveStream();
  // Server-driven RP-initiated logout: the backend revoked our tokens and
  // built the end-session URL (with id_token_hint) — follow it so the
  // iambarn session ends too, without any confirmation prompt.
  if (serverLogoutURL) {
    window.location.assign(serverLogoutURL);
    return;
  }
  if (wasOIDC) {
    // Fallback for older servers that don't return logout_url.
    const endURL = await fetchIAMBarnEndSessionURL();
    if (endURL) {
      window.location.assign(endURL);
      return;
    }
  }
  renderLogin();
}

async function fetchIAMBarnEndSessionURL(): Promise<string> {
  try {
    const res = await fetch("/api/v1/runtime-config");
    if (!res.ok) return "";
    const cfg = await res.json() as { oidc?: OIDCRuntime };
    return cfg?.oidc?.endSessionURL ?? "";
  } catch {
    return "";
  }
}

/** `unscoped` leaves out the project and group headers, for views that span all projects. */
export async function fetchJson(path: string, allowMissing = false, unscoped = false): Promise<unknown> {
  const url = apiUrl(path);
  const scope = unscoped ? {} : scopeHeaders();
  // The scope is part of the key: the same URL under another project or group is another request.
  const key = `${url}#${unscoped ? "unscoped" : JSON.stringify(scope)}`;
  const existing = state.inFlight.get(key);
  if (existing) {
    return existing;
  }

  const headers: Record<string, string> = { Accept: "application/json", ...scope };
  const request = fetch(url, { credentials: "include", headers }).then(async (response) => {
    if (response.status === httpUnauthorized) {
      state.authRequired = true;
      state.authenticated = false;
      renderLogin();
    }
    if (allowMissing && response.status === 404) {
      return null;
    }
    if (!response.ok) {
      throw new Error(`${response.status} ${response.statusText}`.trim());
    }

    const text = await response.text();
    if (!text) {
      return null;
    }

    try {
      return JSON.parse(text) as unknown;
    } catch {
      return text;
    }
  });

  state.inFlight.set(key, request);
  try {
    return await request;
  } finally {
    state.inFlight.delete(key);
  }
}

/** Reads one project's data whatever the current scope is, for views that list every project. */
export async function fetchProjectJson(path: string, slug: string): Promise<unknown> {
  const response = await fetch(apiUrl(path), {
    credentials: "include",
    headers: { Accept: "application/json", "X-BugBarn-Project": slug },
  });
  if (!response.ok) return null;
  const text = await response.text();
  return text ? JSON.parse(text) as unknown : null;
}

function getCSRFToken(): string {
  const match = document.cookie.match(/(?:^|;\s*)bugbarn_csrf=([^;]*)/);
  return match ? decodeURIComponent(match[1]) : "";
}

async function refreshCSRFToken(): Promise<void> {
  await fetch(apiUrl("/api/v1/me"), { credentials: "include", headers: { Accept: "application/json" } });
}

/** Scope headers of the current view: a group wins over a project; the default and all-projects views send none. */
function scopeHeaders(): Record<string, string> {
  if (state.currentGroup) return { "X-BugBarn-Group": state.currentGroup };
  if (state.currentProject && state.currentProject !== "default" && state.currentProject !== "__all") {
    return { "X-BugBarn-Project": state.currentProject };
  }
  return {};
}

/**
 * One request path for every verb that changes data: Accept, CSRF and scope
 * headers, a single CSRF refresh and retry, the login screen on a 401, and an
 * error that carries the status and the start of the body.
 */
async function sendRequest(path: string, init: RequestInit, extraHeaders: Record<string, string> = {}, retried = false): Promise<unknown> {
  const headers: Record<string, string> = { Accept: "application/json", ...extraHeaders, ...scopeHeaders() };
  const csrf = getCSRFToken();
  if (csrf) {
    headers["X-BugBarn-CSRF"] = csrf;
  }
  const response = await fetch(apiUrl(path), { ...init, credentials: "include", headers });
  if (response.status === httpUnauthorized) {
    state.authRequired = true;
    state.authenticated = false;
    renderLogin();
  }
  if (!response.ok) {
    const text = await response.text().catch(() => "");
    if (response.status === 403 && !retried && text.includes("CSRF")) {
      await refreshCSRFToken();
      return sendRequest(path, init, extraHeaders, true);
    }
    const detail = text ? `: ${text.slice(0, 200).trim()}` : "";
    throw new Error(`${response.status} ${response.statusText}${detail}`.trim());
  }
  const text = await response.text();
  return text ? JSON.parse(text) as unknown : null;
}

export function postJson(path: string, body: unknown): Promise<unknown> {
  return sendRequest(path, { method: "POST", body: JSON.stringify(body) }, { "Content-Type": "application/json" });
}

export function deleteJson(path: string): Promise<unknown> {
  return sendRequest(path, { method: "DELETE" });
}

export function postFormData(path: string, formData: FormData): Promise<unknown> {
  return sendRequest(path, { method: "POST", body: formData });
}

export async function apiFetch(path: string, init: RequestInit = {}, _retried = false): Promise<Response> {
  const csrf = getCSRFToken();
  const headers: Record<string, string> = {
    Accept: "application/json",
    "Content-Type": "application/json",
    ...(init.headers as Record<string, string> | undefined),
  };
  if (csrf) {
    headers["X-BugBarn-CSRF"] = csrf;
  }
  Object.assign(headers, scopeHeaders());
  const res = await fetch(apiUrl(path), { credentials: "include", ...init, headers });
  if (res.status === 403 && !_retried) {
    const text = await res.clone().text().catch(() => "");
    if (text.includes("CSRF")) {
      await refreshCSRFToken();
      return apiFetch(path, init, true);
    }
  }
  return res;
}

export async function login(username: string, password: string): Promise<void> {
  try {
    const response = await fetch(apiUrl("/api/v1/login"), {
      method: "POST",
      credentials: "include",
      headers: {
        Accept: "application/json",
        "Content-Type": "application/json",
      },
      body: JSON.stringify({ username, password }),
    });
    if (!response.ok) {
      window.funnelbarn?.track("login_failed", { reason: "invalid_credentials" });
      renderLogin("Invalid username or password.");
      return;
    }
    const payload = normalizeObject<RawRecord>(await response.json());
    state.authRequired = Boolean(payload.authEnabled);
    state.authenticated = Boolean(payload.authenticated);
    state.username = readString(payload, ["username"]);
    if (loginScreen) loginScreen.hidden = true;
    if (appFrame) appFrame.hidden = false;
    updateBBMenuUser();
    window.funnelbarn?.track("login", state.username ? { username: state.username } : undefined);
    setStatus(state.username ? `Logged in as ${state.username}.` : "Logged in.");
    await Promise.all([loadProjects(), refreshAll()]);
  } catch (error) {
    window.funnelbarn?.track("login_failed", { reason: errorMessage(error) });
    renderLogin(errorMessage(error));
  }
}

export function renderLogin(error = ""): void {
  stopLiveStream();
  // If the OIDC callback bounced us here with ?oidc_error=…, show an inline
  // error card with switch/sign-out actions instead of silently looping the
  // user back into the IdP (which would just re-reject the same identity).
  const oidcErr = readOIDCErrorFromURL();
  if (oidcErr) {
    void renderOIDCAccessDenied(oidcErr);
  } else {
    void maybeRedirectToOIDC();
  }
  if (loginScreen) loginScreen.hidden = false;
  if (appFrame) appFrame.hidden = true;
  if (loginError) {
    loginError.hidden = !error;
    loginError.textContent = error;
  }
  (loginForm?.querySelector('input[name="username"]') as HTMLInputElement | null)?.focus();
}

function readOIDCErrorFromURL(): { code: string; identity: string } | null {
  const params = new URLSearchParams(window.location.search);
  const code = params.get("oidc_error");
  if (!code) return null;
  return { code, identity: params.get("identity") ?? "" };
}

async function renderOIDCAccessDenied(err: { code: string; identity: string }): Promise<void> {
  let oc: OIDCRuntime | undefined;
  let iambarnURL = "";
  try {
    const res = await fetch("/api/v1/runtime-config");
    if (res.ok) {
      const cfg = await res.json() as { oidc?: OIDCRuntime; iambarn?: { serverURL?: string } };
      oc = cfg?.oidc;
      iambarnURL = cfg?.iambarn?.serverURL ?? "";
    }
  } catch {
    // Best-effort — we still render a useful message even without runtime config.
  }
  if (loginError) {
    loginError.hidden = false;
    loginError.textContent = "";
    const msg = document.createElement("div");
    msg.textContent = oidcDeniedMessage(err.code, err.identity);
    loginError.appendChild(msg);
    const actions = document.createElement("div");
    actions.className = "login-error-actions";
    for (const link of oidcDeniedLinks(err.code, oc, iambarnURL, window.location.origin)) {
      const a = document.createElement("a");
      a.href = link.href;
      a.textContent = link.label;
      actions.appendChild(a);
    }
    if (actions.children.length) loginError.appendChild(actions);
  }
  // Strip the query string so a reload doesn't re-show the error (and doesn't
  // leak the identity into browser history beyond this view).
  history.replaceState(null, "", window.location.pathname + window.location.hash);
}

let oidcRedirectStarted = false;
async function maybeRedirectToOIDC(): Promise<void> {
  if (oidcRedirectStarted) return;
  try {
    const res = await fetch("/api/v1/runtime-config");
    if (!res.ok) return;
    const cfg = await res.json() as { oidc?: OIDCRuntime };
    const oc = cfg?.oidc;
    if (oc?.enabled && oc.loginURL) {
      oidcRedirectStarted = true;
      window.location.assign(oc.loginURL);
    }
  } catch {
    // Network error — fall back to the local login form silently.
  }
}
