// System: pipeline health of this install (ingest, spool, writer). Reached from
// its own nav item; it used to be a Settings tab.
import { elements, setActiveView, state } from "./core.js";
import { fetchSystemHealth } from "./health-api.js";
import { renderSystemViewMarkup } from "./components/system.js";

let loading = false;

export function systemStatus(): string {
  return state.systemHealth ? "System health loaded." : "Loading system health…";
}

// loadSystem fetches the detailed health endpoint and re-renders. A failed fetch
// leaves the last good snapshot in place.
export async function loadSystem(): Promise<void> {
  if (loading) return;
  loading = true;
  try {
    state.systemHealth = await fetchSystemHealth();
  } catch {
    // keep the last snapshot
  } finally {
    loading = false;
  }
  if (state.currentRoute === "system") renderSystemView();
}

export function renderSystemView(): void {
  setActiveView("overview");
  elements.detailTitle.textContent = "System";
  elements.detailBody.innerHTML = "";
  elements.overviewView.innerHTML = `
    <div class="view-head"><h2>System</h2></div>
    ${renderSystemViewMarkup(state.systemHealth)}`;
}
