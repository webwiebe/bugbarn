// Volume controls on the Projects settings page: per-project retention window and event sampling.
import { errorMessage } from "./format.js";
import type { VolumeDefaults } from "./types.js";
import { elements, setStatus, showFlash } from "./core.js";
import { apiFetch } from "./http.js";

export const DEFAULT_LIMITS: VolumeDefaults = { retention_days: 30, sample_after: 1000 };

/** wireVolumeActions attaches the row handlers of the retention table inside
 * the Projects settings page; it runs after every render because assigning
 * innerHTML discarded the previous ones. reload refreshes the page after a save. */
export function wireVolumeActions(root: ParentNode, reload: () => Promise<void>): void {
  root.querySelectorAll<HTMLButtonElement>("[data-volume-save]").forEach(btn => {
    btn.addEventListener("click", () => {
      const slug = btn.getAttribute("data-volume-save");
      if (slug) void saveVolume(slug, btn, reload);
    });
  });
}

/** readRow pulls the two controls for a project out of the DOM. A blank
 * retention field means "inherit", which the API models as null. */
function readRow(slug: string): { retention_days: number | null; sampling_mode: string } | null {
  const days = elements.overviewView.querySelector<HTMLInputElement>(
    `[data-volume-days="${CSS.escape(slug)}"]`);
  const sampling = elements.overviewView.querySelector<HTMLSelectElement>(
    `[data-volume-sampling="${CSS.escape(slug)}"]`);
  if (!days || !sampling) return null;

  const raw = days.value.trim();
  if (raw === "") return { retention_days: null, sampling_mode: sampling.value };

  const parsed = Number(raw);
  if (!Number.isFinite(parsed) || parsed < 1) return null;
  return { retention_days: Math.floor(parsed), sampling_mode: sampling.value };
}

async function saveVolume(slug: string, btn: HTMLButtonElement, reload: () => Promise<void>): Promise<void> {
  const body = readRow(slug);
  if (!body) {
    showFlash("Keep-for must be a whole number of days, or blank to inherit.", "error", 8000);
    return;
  }

  const label = btn.textContent ?? "Save";
  btn.disabled = true;
  btn.textContent = "…";
  try {
    const res = await apiFetch(`/api/v1/projects/${encodeURIComponent(slug)}/limits`, {
      method: "PUT",
      body: JSON.stringify(body),
    });
    if (!res.ok) throw new Error(`${res.status} ${res.statusText}`.trim());
    const payload = await res.json().catch(() => ({})) as { clamped?: boolean; retention_days?: number | null };
    window.funnelbarn?.track("project_volume_updated", { slug, sampling: body.sampling_mode });
    if (payload.clamped) {
      showFlash(
        `Kept ${slug} at ${payload.retention_days} days — the deployment window is the maximum.`,
        "info", 8000);
    } else {
      setStatus(`Volume settings saved for ${slug}.`);
    }
    await reload();
  } catch (error) {
    btn.disabled = false;
    btn.textContent = label;
    showFlash(`Save failed: ${errorMessage(error)}`, "error", 8000);
  }
}
