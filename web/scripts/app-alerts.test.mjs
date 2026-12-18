// The alerts view: the create form starts empty, sends what was typed, and a
// saved alert can be deleted.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, click, defaultRoutes, go, q, qa, settleAll, text, win } from "./support/app-harness.mjs";

const tracked = [];
win.funnelbarn = { init() {}, page() {}, track: (n, p) => tracked.push([n, p]) };
const routes = defaultRoutes({
  "POST /api/v1/alerts": { id: "a2" },
  "DELETE /api/v1/alerts/a1": {},
});
const fetchStub = await boot(routes, "#/alerts");
const callsTo = (method, part) => fetchStub.calls.filter((c) => c.method === method && c.url.includes(part));
const submit = (form) => form.dispatchEvent(new win.Event("submit", { bubbles: true, cancelable: true }));

test("the create form starts empty and shows its examples as placeholders", () => {
  const form = q("#alert-form");
  assert.equal(form.querySelector("[name=name]").value, "");
  assert.equal(form.querySelector("[name=webhook_url]").value, "");
  assert.equal(form.querySelector("[name=email_to]").value, "");
  assert.equal(form.querySelector("[name=name]").placeholder, "New errors on checkout");
  assert.ok(form.querySelector("[name=name]").required);
});

test("the form sends what was typed, with a 60 minute cooldown when left empty", async () => {
  const form = q("#alert-form");
  form.querySelector("[name=name]").value = "Checkout errors";
  form.querySelector("[name=email_to]").value = "ops@example.org";
  submit(form);
  await settleAll();
  const body = JSON.parse(callsTo("POST", "/api/v1/alerts").at(-1).init.body);
  assert.equal(body.name, "Checkout errors");
  assert.equal(body.email_to, "ops@example.org");
  assert.equal(body.cooldown_minutes, 60);
  assert.equal(body.enabled, true);
  assert.match(text("#status-text"), /Alert saved/);
  assert.deepEqual(tracked.at(-1)[0], "alert_created");
});

test("choosing a condition shows its extra field", () => {
  const select = q("#alert-condition-select");
  select.value = "event_count_exceeds";
  select.dispatchEvent(new win.Event("change"));
  assert.equal(q(".alert-threshold-field").hidden, false);
  assert.equal(q(".alert-param-field").hidden, true);
  select.value = "message_contains";
  select.dispatchEvent(new win.Event("change"));
  assert.equal(q(".alert-param-field").hidden, false);
});

test("a rejected save is reported", async () => {
  routes["POST /api/v1/alerts"] = { status: 400, body: "bad alert" };
  submit(q("#alert-form"));
  await settleAll();
  assert.match(text("#status-text"), /Alert unavailable: .*bad alert/);
});

test("deleting an alert calls the API and reloads", async () => {
  click(qa("[data-action=delete-alert]")[0]);
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/alerts/a1").length, 1);
  assert.match(text("#status-text"), /Alert deleted/);
});

test("a failing delete is reported", async () => {
  routes["DELETE /api/v1/alerts/a1"] = { status: 500, body: "nope" };
  click(qa("[data-action=delete-alert]")[0]);
  await settleAll();
  assert.match(text("#status-text"), /Failed to delete alert/);
});
