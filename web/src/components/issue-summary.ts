import type { IssueCounts, IssueStatus } from "../types.js";

interface CountItem {
  status: IssueStatus;
  label: string;
  key: keyof IssueCounts;
}

const TAB_ITEMS: CountItem[] = [
  { status: "all", label: "All", key: "all" },
  { status: "open", label: "Open", key: "open" },
  { status: "resolved", label: "Resolved", key: "resolved" },
  { status: "regressed", label: "Regressed", key: "regressed" },
  { status: "muted", label: "Muted", key: "muted" },
];

function formatCount(n: number): string {
  return n.toLocaleString("en-US");
}

function noun(n: number): string {
  return `issue${n === 1 ? "" : "s"}`;
}

/** "Showing 50 of 1,312 issues" while more exist, "1,312 issues" once all are loaded. */
export function issueHeading(loaded: number, total: number | null, approximate: boolean, hasMore: boolean): string {
  if (approximate) {
    return hasMore ? `${formatCount(loaded)}+ issues` : `${formatCount(loaded)} ${noun(loaded)}`;
  }
  if (total === null || total <= loaded) {
    return `${formatCount(loaded)} ${noun(loaded)}`;
  }
  return `Showing ${formatCount(loaded)} of ${formatCount(total)} ${noun(total)}`;
}

/** The status tabs, each carrying its cached count when one is known. */
export function renderIssueStatusTabs(counts: IssueCounts | null, active: IssueStatus): string {
  return TAB_ITEMS.map(({ status, label, key }) => {
    const count = counts ? ` <span class="tab-count">${formatCount(counts[key])}</span>` : "";
    return `<button class="tab${active === status ? " active" : ""}" data-status="${status}" role="tab">${label}${count}</button>`;
  }).join("");
}
