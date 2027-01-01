import { escapeAttr, escapeHtml, formatTime } from "../format.js";

export interface IssueAttribute {
  key: string;
  distinct: number;
  values: { value: string; events: number; last_seen: string }[];
}

export interface IssueAttributeSummary {
  attributes: IssueAttribute[];
  sampled: boolean;
}

/** The hash of an issue page showing only the events with these attributes. */
export function issueHash(issueId: string, attrs: string[]): string {
  const query = attrs.map((a) => `attr=${encodeURIComponent(a)}`).join("&");
  return `#/issues/${encodeURIComponent(issueId)}${query ? `?${query}` : ""}`;
}

function attributeTable(issueId: string, attribute: IssueAttribute): string {
  const rows = attribute.values
    .map(
      (v) => `<tr>
        <td><a href="${escapeAttr(issueHash(issueId, [`${attribute.key}=${v.value}`]))}"><code>${escapeHtml(v.value)}</code></a></td>
        <td>${escapeHtml(String(v.events))}</td>
        <td>${escapeHtml(formatTime(v.last_seen))}</td>
      </tr>`,
    )
    .join("");
  const more = attribute.distinct > attribute.values.length
    ? `<p class="muted">${escapeHtml(`${attribute.values.length} of ${attribute.distinct} values shown.`)}</p>`
    : "";
  return `<table class="releases-table">
      <thead><tr><th>${escapeHtml(attribute.key)}</th><th>Events</th><th>Last seen</th></tr></thead>
      <tbody>${rows}</tbody>
    </table>${more}`;
}

/**
 * "By attribute" block of the issue page: events per source and kind, and the
 * filter on the event list. Empty when the events carry neither and no filter is set.
 */
export function renderIssueAttributesMarkup(issueId: string, summary: IssueAttributeSummary | null, active: string[]): string {
  const attributes = (summary?.attributes ?? []).filter((a) => a.values.length > 0);
  if (attributes.length === 0 && active.length === 0) return "";
  const filter = active.length > 0
    ? `<p>Events below: <code>${escapeHtml(active.join(" and "))}</code> <a href="${escapeAttr(issueHash(issueId, []))}">Show all</a></p>`
    : "";
  const sampled = summary?.sampled
    ? `<p class="muted">This issue stores a sample of its events, so a value can be missing here. The application's logs hold every occurrence.</p>`
    : "";
  return `
    <div class="section" data-issue-attributes>
      <h3>By attribute</h3>
      ${filter}
      <form data-attr-filter>
        <input name="attr" placeholder="source=name" aria-label="Filter events by attribute, key=value" pattern="[^=]+=.*" required>
        <button type="submit">Filter events</button>
      </form>
      ${attributes.map((a) => attributeTable(issueId, a)).join("")}
      ${sampled}
    </div>`;
}
