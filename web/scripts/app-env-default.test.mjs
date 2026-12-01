// A project's first view is scoped to production when that environment exists.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, defaultRoutes, settleAll, win } from "./support/app-harness.mjs";

win.localStorage.setItem("bugbarn_project", "web");
const fetchStub = await boot(defaultRoutes(), "#/issues");
await settleAll();

test("the issues list is asked for production first, and the choice is kept", () => {
  const issueCalls = fetchStub.calls.filter((c) => /\/api\/v1\/issues\?/.test(c.url));
  assert.ok(issueCalls.some((c) => c.url.includes("attributes.environment=production")), "an issues request names production");
  assert.equal(win.localStorage.getItem("bugbarn_env"), "production");
});
