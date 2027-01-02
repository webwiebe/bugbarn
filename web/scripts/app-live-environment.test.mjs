// The live stream follows the selected environment.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, defaultRoutes, go, settleAll, win } from "./support/app-harness.mjs";

win.localStorage.setItem("bugbarn_project", "web");
win.localStorage.setItem("bugbarn_env", "staging");
await boot(defaultRoutes(), "#/issues");
await settleAll();

test("the stream is asked for the selected environment only", async () => {
  assert.match(win.EventSource.instances.at(-1).url, /&project_slug=web&environment=staging$/);
  await go("#/issues");
  assert.match(win.EventSource.instances.at(-1).url, /environment=staging$/);
});
