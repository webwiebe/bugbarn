// The Settings projects page lists the environments of the selected project.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, defaultRoutes, go, q, qa, text, win } from "./support/app-harness.mjs";

win.localStorage.setItem("bugbarn_project", "web");
const routes = defaultRoutes({
  "GET /api/v1/environments": { environments: [
    { environment: "production", issues: 12, open: 4, last_seen: new Date().toISOString() },
    { environment: "staging", issues: 1, open: 1 },
  ] },
});
const fetchStub = await boot(routes, "#/settings/projects");

test("a project row shows its environments inline with the open issue count", async () => {
  await go("#/settings/projects");
  const production = qa("[data-environment=production]");
  assert.ok(production.length >= 1, "every project row lists its environments");
  assert.match(production[0].textContent, /production\s+4 open/);
  assert.match(production[0].getAttribute("title"), /4 open of 12 issues/);
  assert.match(qa("[data-environment=staging]")[0].getAttribute("title"), /1 open of 1 issue(?!s)/);
  assert.ok(fetchStub.calls.some((c) => c.url.includes("/api/v1/environments")));
});
