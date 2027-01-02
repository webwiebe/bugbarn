// The error timeline follows the selected environment.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, defaultRoutes, settleAll, win } from "./support/app-harness.mjs";

win.localStorage.setItem("bugbarn_project", "web");
win.localStorage.setItem("bugbarn_env", "staging");
const fetchStub = await boot(defaultRoutes(), "#/issues");
await settleAll();

test("the timeline is asked for the selected environment only", () => {
  const asked = fetchStub.calls.filter((c) => c.url.includes("/events/timeline"));
  assert.match(asked.at(-1).url, /range=24h&environment=staging$/);
});

test("the surfaces panel is asked for the selected environment only", () => {
  const asked = fetchStub.calls.filter((c) => c.url.includes("/api/v1/surfaces"));
  assert.match(asked.at(-1).url, /surfaces\?environment=staging(&project_slug=web)?$/);
});
