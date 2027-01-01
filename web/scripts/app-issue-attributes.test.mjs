// The issue page counts events per source and kind and filters the list to one value.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, defaultRoutes, go, q, qa, click, settleAll, text, win } from "./support/app-harness.mjs";

const at = new Date().toISOString();
const ev = (n) => ({ id: `event-${n}`, issueId: "issue-1", title: `Event ${n}`, timestamp: at, severityText: "warn" });
const routes = defaultRoutes({
  "GET /api/v1/issues/issue-1/attributes": {
    attributes: [
      { key: "source", distinct: 40, values: [{ value: "a&b", events: 7, last_seen: at }] },
      { key: "kind", distinct: 0, values: [] },
    ],
    sampled: true,
  },
  "GET /api/v1/issues/issue-1/events": ({ url }) => ({ events: url.includes("attr=") ? [ev(1)] : [ev(1), ev(2)], hasMore: true }),
  "GET /api/v1/issues/issue-1": { issue: { id: "issue-1", title: "source timed out", status: "unresolved", event_count: 1200 } },
});
const fetchStub = await boot(routes, "#/issues/issue-1");
const eventCalls = () => fetchStub.calls.filter((c) => c.url.includes("/issues/issue-1/events")).map((c) => c.url);

test("the block counts the values and says the events are sampled", () => {
  const block = text("[data-issue-attributes]");
  assert.match(block, /a&b/);
  assert.match(block, /1 of 40 values shown/);
  assert.match(block, /stores a sample/);
  assert.doesNotMatch(block, /kind/);
});

test("a value filters the event list, paging keeps the filter, and it can be cleared", async () => {
  const link = q("[data-issue-attributes] td a");
  await go(link.getAttribute("href"));
  assert.match(eventCalls().at(-1), /attr=source%3Da%26b/);
  assert.equal(qa("#detail-body [data-event-id]").length, 1);
  assert.match(text("[data-issue-attributes]"), /Events below: source=a&b/);
  click(q("#detail-body [data-load-older]"));
  await settleAll();
  assert.match(eventCalls().at(-1), /before=.*attr=source%3Da%26b/);
  await go("#/issues/issue-1");
  assert.doesNotMatch(eventCalls().at(-1), /attr=/);
});

test("any value can be typed into the filter", async () => {
  q("[data-attr-filter] input").value = " source=other ";
  q("[data-attr-filter]").dispatchEvent(new win.Event("submit", { bubbles: true, cancelable: true }));
  await settleAll();
  assert.equal(win.location.hash, "#/issues/issue-1?attr=source%3Dother");
});
