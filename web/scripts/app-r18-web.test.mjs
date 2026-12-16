// Groups load outside Settings, a settings reload leaves the Volume tab alone,
// and a late environment response does not apply to another project's scope.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, click, defaultRoutes, go, text, win } from "./support/app-harness.mjs";

win.localStorage.setItem("bugbarn_project", "web");
await boot(defaultRoutes(), "#/issues");
const id = (name) => win.document.getElementById(name);

test("the project picker lists groups without a visit to Settings", () => {
  click(id("project-picker-btn"));
  assert.match(id("project-picker-list").textContent, /Frontend/);
});

test("a settings reload while the Volume tab is open keeps the Volume view", async () => {
  await go("#/settings/volume");
  assert.equal(text("#detail-title"), "Volume");
  const { loadSettings } = await import("../src/views-settings.ts");
  await loadSettings();
  assert.equal(text("#detail-title"), "Volume");
});

test("an environment response for another project is dropped", async () => {
  const { loadEnvironments } = await import("../src/views-projects.ts");
  const { state } = await import("../src/core.ts");
  await go("#/issues");
  const inner = win.fetch;
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  const held = async (url, init) => {
    if (String(url).includes("/api/v1/facets/attributes.environment")) {
      await gate;
      return new Response(JSON.stringify({ values: ["qa-only"] }), { status: 200, headers: { "Content-Type": "application/json" } });
    }
    return inner(url, init);
  };
  win.fetch = held;
  globalThis.fetch = held;
  state.currentEnv = "";
  const pending = loadEnvironments();
  state.currentProject = "api";
  release();
  await pending;
  win.fetch = inner;
  globalThis.fetch = inner;
  assert.equal(state.currentEnv, "", "the late answer for web must not pick production for api");
  const options = [...id("env-select").options].map((o) => o.value);
  assert.ok(!options.includes("qa-only"), `the switcher took the late answer: ${options}`);
});
