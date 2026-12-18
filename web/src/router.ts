// Hash routing: parses the location hash into the current route/selection,
// drives the immediate cached render, the network refresh, and the status line.
import type { SettingsTab } from "./types.js";
import {
  setActiveNav,
  setLoadingBar,
  setPageTitle,
  setRouteChip,
  setStatus,
  state,
} from "./core.js";
import { renderLogin } from "./http.js";
import { loadLiveEvents } from "./live.js";
import { loadIssues, renderIssuesView } from "./views-issues.js";
import { loadEventDetail, loadIssueDetail, setDetailLoading } from "./views-issue-detail.js";
import { loadReleaseDetail, loadReleases, renderReleasesView } from "./views-releases.js";
import { loadAlerts, renderAlertsView } from "./views-alerts.js";
import { connectLogSSE, disconnectLogSSE, loadLogs, renderLogsView } from "./views-logs.js";
import { loadSdkInfo, loadSettings, renderSettingsView } from "./views-settings.js";
import { loadSystem, renderSystemView, systemStatus } from "./views-system.js";
import { renderAccountView } from "./views-account.js";
import { loadSecurity, renderSecurityView, securityStatus } from "./views-security.js";
import { hostsStatus, loadHosts, renderHostsView, setSelectedHost } from "./views-hosts.js";
import { loadRules, renderRulesView, rulesStatus } from "./views-rules.js";
import { loadMonitors, monitorsStatus, renderMonitorsView } from "./views-monitors.js";

type Route = typeof state.currentRoute;

// Routes that are one view with no selection: the hash kind, its title, and
// (for the telemetry views) how to render, load and describe them.
const simpleRoutes: Partial<Record<string, { route: Route; title: string }>> = {
  releases: { route: "releases", title: "Releases" },
  alerts: { route: "alerts", title: "Alerts" },
  logs: { route: "logs", title: "Logs" },
  account: { route: "account", title: "Account" },
  security: { route: "security", title: "Security" },
  rules: { route: "rules", title: "Detection rules" },
  monitors: { route: "monitors", title: "Monitors" },
  system: { route: "system", title: "System" },
};

interface ViewHandlers { render: () => void; load: () => Promise<void>; status: () => string }

const telemetryViews: Partial<Record<Route, ViewHandlers>> = {
  security: { render: renderSecurityView, load: loadSecurity, status: securityStatus },
  hosts: { render: renderHostsView, load: loadHosts, status: hostsStatus },
  rules: { render: renderRulesView, load: loadRules, status: rulesStatus },
  monitors: { render: renderMonitorsView, load: loadMonitors, status: monitorsStatus },
  system: { render: renderSystemView, load: loadSystem, status: systemStatus },
};

let lastRouteKind: string | undefined;

// resetScroll puts a newly opened page at its top; a phone keeps the previous
// page's scroll offset otherwise and the new page opens mid-way or blank.
function resetScroll(kind: string | undefined): void {
  if (kind === lastRouteKind) return;
  lastRouteKind = kind;
  if (document.scrollingElement) document.scrollingElement.scrollTop = 0;
  document.querySelectorAll<HTMLElement>(".panel-main, .workspace, .view").forEach((el) => { el.scrollTop = 0; });
}

export function route(): void {
  const parts = location.hash.replace(/^#\/?/, "").split("?")[0].split("/").filter(Boolean);
  const [kind, id] = parts;
  resetScroll(kind);
  state.selectedIssueId = null;
  state.selectedEventId = null;
  state.selectedReleaseId = null;

  if (kind === "issues" && id) {
    state.currentRoute = "issues";
    state.selectedIssueId = decodeURIComponent(id);
    setPageTitle("Issues");
    setRouteChip(`Issue ${state.selectedIssueId}`);
  } else if (kind === "events" && id) {
    state.currentRoute = "issues";
    state.selectedEventId = decodeURIComponent(id);
    setPageTitle("Issues");
    setRouteChip(`Event ${state.selectedEventId}`);
  } else if (kind === "releases" && id) {
    state.currentRoute = "releases";
    state.selectedReleaseId = decodeURIComponent(id);
    setPageTitle("Releases");
    setRouteChip("Release detail");
  } else if (kind === "hosts") {
    routeHosts(id);
  } else if (kind && simpleRoutes[kind]) {
    const simple = simpleRoutes[kind];
    state.currentRoute = simple.route;
    setPageTitle(simple.title);
    setRouteChip(simple.title);
  } else if (kind === "settings") {
    routeSettings(id);
  } else {
    state.currentRoute = "issues";
    setPageTitle("Issues");
    setRouteChip("Issues");
  }

  setActiveNav();
  // Render immediately with cached state so the view switches without waiting for the network.
  renderCurrentRoute();
}

function routeHosts(id: string | undefined): void {
  const host = id ? decodeURIComponent(id) : null;
  state.currentRoute = "hosts";
  setSelectedHost(host);
  setPageTitle("Hosts");
  setRouteChip(host ?? "Hosts");
}

function routeSettings(id: string | undefined): void {
  state.currentRoute = "settings";
  // Volume moved into Projects and System became its own page; old links land there.
  if (id === "system") { location.replace("#/system"); return; }
  if (id === "volume") { location.replace("#/settings/projects"); return; }
  const tab = id;
  const validTabs: SettingsTab[] = ["overview", "projects", "preferences", "keys"];
  state.settingsTab = (validTabs.includes(tab as SettingsTab) ? tab : "overview") as SettingsTab;
  const subPageTitles: Record<string, string> = { projects: "Projects", preferences: "Preferences", keys: "API Keys" };
  const subTitle = subPageTitles[state.settingsTab];
  setPageTitle(subTitle ? `Settings — ${subTitle}` : "Settings", "Settings");
  setRouteChip(subTitle ?? "Settings");
}

export function setRouteStatus(): void {
  const telemetry = telemetryViews[state.currentRoute];
  if (telemetry) {
    setStatus(telemetry.status());
  } else if (state.currentRoute === "issues") {
    setStatus(`${state.issues.length} issue${state.issues.length === 1 ? "" : "s"} loaded.`);
  } else if (state.currentRoute === "releases") {
    setStatus(`${state.releases.length} release${state.releases.length === 1 ? "" : "s"} loaded.`);
  } else if (state.currentRoute === "alerts") {
    setStatus(`${state.alerts.length} alert${state.alerts.length === 1 ? "" : "s"} configured.`);
  } else if (state.currentRoute === "logs") {
    setStatus("Log stream connected.");
  } else if (state.currentRoute === "settings") {
    setStatus("Settings loaded.");
  } else if (state.currentRoute === "account") {
    setStatus("Account.");
  }
}

function renderCurrentRoute(): void {
  setRouteStatus();
  const telemetry = telemetryViews[state.currentRoute];
  if (telemetry) {
    telemetry.render();
  } else if (state.currentRoute === "releases") {
    renderReleasesView();
    if (state.selectedReleaseId && state.releases.length) {
      void loadReleaseDetail(state.selectedReleaseId);
    }
  } else if (state.currentRoute === "alerts") {
    renderAlertsView();
  } else if (state.currentRoute === "logs") {
    renderLogsView();
  } else if (state.currentRoute === "settings") {
    renderSettingsView();
  } else if (state.currentRoute === "account") {
    renderAccountView();
  } else if (state.selectedEventId) {
    setDetailLoading(`Event ${state.selectedEventId}`);
  } else if (state.selectedIssueId) {
    setDetailLoading(`Issue ${state.selectedIssueId}`);
  } else {
    renderIssuesView();
  }
}

export async function refreshAll(): Promise<void> {
  if (state.authRequired && !state.authenticated) {
    renderLogin();
    return;
  }

  setLoadingBar(true);
  try {
    const tasks: Promise<void>[] = [loadIssues(), loadCurrentRouteData()];
    if (!state.selectedIssueId && !state.selectedEventId) {
      tasks.push(loadLiveEvents());
    }
    await Promise.all(tasks);
  } finally {
    setLoadingBar(false);
  }
}

async function loadCurrentRouteData(): Promise<void> {
  if (state.currentRoute !== "logs") {
    disconnectLogSSE();
  }
  setStatus("Refreshing…");
  const telemetry = telemetryViews[state.currentRoute];
  if (telemetry) {
    await telemetry.load();
    setRouteStatus();
    return;
  }
  if (state.currentRoute === "releases") {
    await loadReleases();
    if (state.selectedReleaseId) {
      await loadReleaseDetail(state.selectedReleaseId);
    }
    setRouteStatus();
    return;
  }
  if (state.currentRoute === "alerts") {
    await loadAlerts();
    setRouteStatus();
    return;
  }
  if (state.currentRoute === "logs") {
    await loadLogs();
    connectLogSSE();
    setRouteStatus();
    return;
  }
  if (state.currentRoute === "settings") {
    await loadSettings();
    loadSdkInfo();
    setRouteStatus();
    return;
  }
  if (state.currentRoute === "account") {
    // The hosted <iambarn-profile> element loads its own data; nothing to fetch.
    setRouteStatus();
    return;
  }
  if (state.selectedEventId) {
    await loadEventDetail(state.selectedEventId);
    return;
  }
  if (state.selectedIssueId) {
    await loadIssueDetail(state.selectedIssueId);
    return;
  }
  renderIssuesView();
}
