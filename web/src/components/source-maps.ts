import { renderField } from "./event-detail.js";

export function renderSourceMapSection(): string {
  return `
    <div class="section">
      <h3>Source maps</h3>
      <p class="muted">Upload source maps so stack frames show original source instead of minified output. Each file is matched to the bundle at the URL prefix plus its name without <code>.map</code>.</p>
      <form class="form-grid" id="source-map-form" enctype="multipart/form-data">
        ${renderField("Release", "release", "text", "", "1.4.0", true)}
        ${renderField("Dist (optional)", "dist", "text", "")}
        ${renderField("URL prefix", "urlPrefix", "text", "", "https://app.example.com/static/")}
        <label class="field field-wide">
          <span>Source map files</span>
          <input name="files" type="file" accept=".map,.json" multiple />
        </label>
        <div class="link-row form-actions"><button type="submit">Upload source maps</button></div>
      </form>
    </div>`;
}
