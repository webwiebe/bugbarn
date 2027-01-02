// Live event stream (SSE), the live-events list rendering, and regression
// desktop notifications.
import { renderLiveListMarkup } from "./components.js";
import type { ApiEvent } from "./types.js";
import {
  apiUrl,
  elements,
  httpUnauthorized,
  liveWindowMinutes,
  notifiedRegressionKey,
  setLiveStatus,
  state,
} from "./core.js";

// Counts stops, so a reconnect that was waiting for an answer can tell it was cancelled.
let stopCount = 0;
// The project and environment the current event list was gathered under; a change empties the list.
let streamScope = "";

export async function loadLiveEvents(): Promise<void> {
  startLiveStream();
}

function startLiveStream(): void {
  stopLiveStream();

  const since = new Date(Date.now() - liveWindowMinutes * 60 * 1000).toISOString();
  // EventSource cannot set headers, so the project scope goes in the query.
  const scoped = state.currentProject && state.currentProject !== "default" && state.currentProject !== "__all";
  const url = `/api/v1/events/stream?since=${encodeURIComponent(since)}${scoped ? `&project_slug=${encodeURIComponent(state.currentProject)}` : ""}${state.currentEnv ? `&environment=${encodeURIComponent(state.currentEnv)}` : ""}`;
  const scope = `${state.currentProject}\n${state.currentEnv}`;
  if (streamScope !== scope) {
    streamScope = scope;
    state.liveEvents = [];
  }

  const source = new EventSource(url);
  state.liveSource = source;

  source.onopen = () => {
    state.liveConnected = true;
    state.liveReconnectDelay = 3000;
    state.liveError = null;
    setLiveStatus("Connected", "ok");
    // Show the empty state until the first event arrives.
    renderLiveList();
  };

  source.onmessage = (ev: MessageEvent) => {
    try {
      const event = JSON.parse(ev.data as string) as ApiEvent;
      state.liveEvents = [event, ...state.liveEvents].slice(0, 200);
      state.liveError = null;
      renderLiveList();
      setLiveStatus(`Live ${state.liveEvents.length}`, "warn");
      notifyRegression(event);
    } catch {
      // malformed event data — skip
    }
  };

  source.onerror = () => {
    state.liveConnected = false;
    source.close();
    state.liveSource = null;
    renderLiveList();
    setLiveStatus("Reconnecting", "warn");

    const delay = state.liveReconnectDelay;
    state.liveReconnectDelay = Math.min(delay * 2, 30000);
    state.liveTimer = window.setTimeout(() => {
      state.liveTimer = null;
      void reconnectUnlessSignedOut();
    }, delay);
  };
}

/**
 * An EventSource error carries no status code, so ask the session first: with an
 * expired session the stream would otherwise retry, and get a 401, for as long as
 * the tab stays open (#237).
 */
async function reconnectUnlessSignedOut(): Promise<void> {
  const stopsBefore = stopCount;
  let status = 0;
  try {
    status = (await fetch(apiUrl("/api/v1/me"), { credentials: "include" })).status;
  } catch {
    // Offline or the server is restarting: keep retrying.
  }
  if (stopCount !== stopsBefore) return;
  if (status === httpUnauthorized) {
    setLiveStatus("Signed out", "warn");
    return;
  }
  startLiveStream();
}

export function stopLiveStream(): void {
  stopCount++;
  if (state.liveSource) {
    state.liveSource.close();
    state.liveSource = null;
  }
  if (state.liveTimer) {
    window.clearTimeout(state.liveTimer);
    state.liveTimer = null;
  }
  state.liveConnected = false;
}

/** Records issueId as notified; false when it already was. Keeps the newest 200. */
function markRegressionNotified(issueId: string): boolean {
  const notified: string[] = JSON.parse(localStorage.getItem(notifiedRegressionKey) || "[]");
  if (notified.includes(issueId)) return false;
  notified.push(issueId);
  if (notified.length > 200) notified.splice(0, notified.length - 200);
  localStorage.setItem(notifiedRegressionKey, JSON.stringify(notified));
  return true;
}

function notifyRegression(event: ApiEvent): void {
  const regressed = (event as Record<string, unknown>)["Regressed"] ?? (event as Record<string, unknown>)["regressed"];
  if (!regressed) return;
  if (!("Notification" in window) || Notification.permission !== "granted") return;

  const issueId = String(event.IssueID ?? event.issueId ?? event.issue_id ?? "");
  if (!issueId) return;

  if (!markRegressionNotified(issueId)) return;

  const title = String(event.Message ?? event.message ?? event.Title ?? event.title ?? "Issue regressed");
  showRegressionNotification(issueId, title);
}

function showRegressionNotification(issueId: string, title: string): void {
  if ("serviceWorker" in navigator && navigator.serviceWorker.controller) {
    navigator.serviceWorker.ready.then((reg) => {
      reg.showNotification("BugBarn: Issue Regressed", {
        body: title,
        icon: "/icons/icon-192.png",
        tag: `regressed-${issueId}`,
        data: { url: `${location.origin}/#/issues/${encodeURIComponent(issueId)}` },
      });
    });
  } else {
    new Notification("BugBarn: Issue Regressed", {
      body: title,
      icon: "/icons/icon-192.png",
      tag: `regressed-${issueId}`,
    });
  }
}

export function requestNotificationPermission(): void {
  if (!("Notification" in window)) return;
  if (Notification.permission !== "default") return;
  Notification.requestPermission();
}

function renderLiveList(): void {
  elements.liveList.innerHTML = renderLiveListMarkup(state.liveEvents, state.liveError, state.releases);
  elements.liveList.querySelectorAll("[data-live-event-id]").forEach((button) => {
    button.addEventListener("click", () => {
      const eventId = button.getAttribute("data-live-event-id");
      if (eventId) {
        location.hash = `#/events/${encodeURIComponent(eventId)}`;
      }
    });
  });
}
