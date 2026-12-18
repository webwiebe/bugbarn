// The API keys page: create a key, see its value once with a copy button,
// revoke a key after a confirmation.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, click, defaultRoutes, q, qa, settleAll, text, win } from "./support/app-harness.mjs";

const routes = defaultRoutes({
  "POST /api/v1/apikeys": { id: 2, name: "web", scope: "ingest", projectId: 1, key: "k".repeat(64), hint: "kkkk…kkkk", createdAt: "2026-12-18T10:00:00Z" },
  "DELETE /api/v1/apikeys/1": { deleted: true },
});
const fetchStub = await boot(routes, "#/settings/keys");
const callsTo = (method, part) => fetchStub.calls.filter((c) => c.method === method && c.url.includes(part));
const submit = (form) => form.dispatchEvent(new win.Event("submit", { bubbles: true, cancelable: true }));
const copied = [];
Object.defineProperty(win.navigator, "clipboard", { value: { writeText: async (v) => copied.push(v) }, configurable: true });

test("the form offers every scope and lists the existing keys with revoke", () => {
  const scopes = [...qa("#create-key-form [name=scope] option")].map((o) => o.value);
  assert.deepEqual(scopes, ["ingest", "read", "full"]);
  assert.ok(q("#create-key-form [name=name]").required);
  assert.match(text(".key-list"), /ci/);
  assert.equal(qa("[data-revoke-key]").length, 1);
});

test("creating a key sends name, project and scope, and shows the value once", async () => {
  const form = q("#create-key-form");
  form.querySelector("[name=name]").value = "web";
  form.querySelector("[name=scope]").value = "ingest";
  submit(form);
  await settleAll();
  const body = JSON.parse(callsTo("POST", "/api/v1/apikeys").at(-1).init.body);
  assert.equal(body.name, "web");
  assert.equal(body.scope, "ingest");
  assert.ok(body.project);
  assert.equal(text("#new-key-value"), "k".repeat(64));
  // The stubbed listing lags, as a reader can: the new key still shows in the list.
  assert.equal(qa(".key-row:not(.key-head)").length, 2);
  assert.match(text(".key-list"), /kkkk…kkkk/);
  assert.equal(q(".key-head") !== null, true);
  assert.equal(q("#status-text").textContent.includes("created"), false);
  assert.match(text(".key-list"), /web/);
  click(q("#copy-new-key"));
  assert.deepEqual(copied, ["k".repeat(64)]);
  click(q("#dismiss-new-key"));
  assert.equal(q("#new-key-value"), null);
  assert.ok(!text("body").includes("k".repeat(64)));
});

test("a rejected create is reported and shows no key", async () => {
  routes["POST /api/v1/apikeys"] = { status: 400, body: "bad scope" };
  const form = q("#create-key-form");
  form.querySelector("[name=name]").value = "x";
  submit(form);
  await settleAll();
  assert.match(text("#status-text") + text("body"), /Creating the key failed/);
  assert.equal(q("#new-key-value"), null);
});

test("revoking asks first, then deletes the key", async () => {
  win.confirm = () => false;
  globalThis.confirm = win.confirm;
  click(q("[data-revoke-key]"));
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/apikeys/1").length, 0);
  win.confirm = () => true;
  globalThis.confirm = win.confirm;
  click(q("[data-revoke-key]"));
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/apikeys/1").length, 1);
  assert.match(text("body"), /revoked/);
  // The stubbed listing still returns the key; the page hides it.
  assert.equal(qa("[data-revoke-key=\"1\"]").length, 0);
});
