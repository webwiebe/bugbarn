// Source map upload, on the Releases page: one request per file, each matched to the bundle it maps.
import { errorMessage } from "./format.js";
import { setStatus } from "./core.js";
import { postFormData } from "./http.js";

/** wireSourceMapForm attaches the upload handler to the form inside root, if the page has one. */
export function wireSourceMapForm(root: ParentNode): void {
  const form = root.querySelector<HTMLFormElement>("#source-map-form");
  form?.addEventListener("submit", (event) => {
    event.preventDefault();
    void submitSourceMapsForm(form);
  });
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
