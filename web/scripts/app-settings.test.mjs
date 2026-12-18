// Settings: preferences, source maps, projects, groups, aliases, key requests and the system tab.
import test from "node:test";
import assert from "node:assert/strict";
import { boot, defaultRoutes, go, q, click, settleAll, text, win, flash } from "./support/app-harness.mjs";

const tracked = [];
win.funnelbarn = { init() {}, page() {}, track: (n, p) => tracked.push([n, p]) };
const routes = defaultRoutes({
  "GET /packages/typescript/latest.json": { version: "1.2.3", filename: "x.tgz", url: "/packages/typescript/x.tgz" },
});
const fetchStub = await boot(routes, "#/settings");
const tabs = ["#/settings", "#/settings/projects", "#/settings/preferences", "#/settings/keys", "#/releases"];
const callsTo = (method, part) => fetchStub.calls.filter((c) => c.method === method && c.url.includes(part));
const submit = (form) => form.dispatchEvent(new win.Event("submit", { bubbles: true, cancelable: true }));

/** Opens the settings tab that renders the selector. */
async function open(selector) {
  for (const hash of tabs) {
    await go(hash);
    if (q(selector)) return q(selector);
  }
  assert.fail(`no settings tab renders ${selector}`);
}

test("saving preferences posts the form values and confirms", async () => {
  const form = await open("#settings-form");
  form.querySelector("[name=displayName]").value = "Ada";
  submit(form);
  await settleAll();
  const body = JSON.parse(callsTo("POST", "/api/v1/settings").at(-1).init.body);
  assert.equal(body.displayName, "Ada");
  assert.equal(typeof body.liveWindowMinutes, "number");
  assert.equal(typeof body.stacktraceContextLines, "number");
  assert.match(text("#status-text"), /Settings saved/);
});

test("a failing preferences save reports it", async () => {
  routes["POST /api/v1/settings"] = { status: 500, body: "disk full" };
  submit(await open("#settings-form"));
  await settleAll();
  assert.match(text("#status-text"), /Settings unavailable: .*disk full/);
  delete routes["POST /api/v1/settings"];
});

/** Puts files into the form's file input, as a browser does after the user picks them. */
function chooseFiles(form, ...files) {
  Object.defineProperty(form.querySelector("[name=files]"), "files", { value: files, configurable: true });
}

test("uploading source maps sends one request per file in the shape the server reads", async () => {
  const form = await open("#source-map-form");
  form.querySelector("[name=release]").value = "1.4.0";
  form.querySelector("[name=dist]").value = "web";
  form.querySelector("[name=urlPrefix]").value = "https://app.example.com/static";
  chooseFiles(form, new win.File(["{}"], "app.js.map"), new win.File(["{}"], "vendor.js.map"));
  const before = callsTo("POST", "/api/v1/source-maps").length;
  submit(form);
  await settleAll();
  const sent = callsTo("POST", "/api/v1/source-maps").slice(before).map((c) => c.init.body);
  assert.equal(sent.length, 2);
  assert.deepEqual(
    sent.map((b) => [b.get("release"), b.get("dist"), b.get("bundle_url"), b.get("source_map_name"), b.get("source_map")?.name, b.has("files")]),
    [
      ["1.4.0", "web", "https://app.example.com/static/app.js", "app.js.map", "app.js.map", false],
      ["1.4.0", "web", "https://app.example.com/static/vendor.js", "vendor.js.map", "vendor.js.map", false],
    ],
  );
  assert.match(text("#status-text"), /2 source maps uploaded/);
  assert.ok(tracked.some((t) => t[0] === "sourcemaps_uploaded"));
});

test("uploading source maps without a file sends nothing and says so", async () => {
  const form = await open("#source-map-form");
  chooseFiles(form);
  const before = callsTo("POST", "/api/v1/source-maps").length;
  submit(form);
  await settleAll();
  assert.equal(callsTo("POST", "/api/v1/source-maps").length, before);
  assert.match(text("#status-text"), /Choose at least one source map file/);
});

test("a failing source map upload is reported with the file that failed", async () => {
  const form = await open("#source-map-form");
  form.querySelector("[name=release]").value = "1.4.0";
  form.querySelector("[name=urlPrefix]").value = "https://app.example.com/";
  chooseFiles(form, new win.File(["{}"], "app.js.map"));
  routes["POST /api/v1/source-maps"] = { status: 413, body: "too big" };
  submit(form);
  await settleAll();
  assert.match(text("#status-text"), /Source map upload unavailable: app\.js\.map: 413/);
  delete routes["POST /api/v1/source-maps"];
});

test("the setup URL copy button copies it and shows a check mark", async () => {
  const btn = await open("#copy-setup-url");
  click(btn);
  assert.equal(btn.textContent, "✓");
  assert.ok(win.navigator.clipboard.written.length > 0);
});

test("the SDK info block loads the latest package, or says it is not published", async () => {
  await open("#sdk-info");
  const { loadSdkInfo } = await import("../src/views-settings.ts");
  await loadSdkInfo();
  assert.match(text("#sdk-info"), /1\.2\.3/);
  assert.match(text("#sdk-info"), /pnpm add https:\/\/bugbarn\.test\/packages\/typescript\/x\.tgz/);
  routes["GET /packages/typescript/latest.json"] = { status: 404, body: {} };
  await loadSdkInfo();
  assert.match(text("#sdk-info"), /Package not yet published/);
});

test("approving a pending project posts the approval and reloads the lists", async () => {
  const btn = await open("[data-approve-project]");
  const slug = btn.dataset.approveProject;
  click(btn);
  await settleAll();
  assert.equal(callsTo("POST", `/api/v1/projects/${slug}/approve`).length, 1);
  assert.match(flash(), /approved/);
  assert.ok(tracked.some((t) => t[0] === "project_approved"));
});

test("a failed approval re-enables the button and flashes the error", async () => {
  routes["POST /api/v1/projects/api/approve"] = { status: 500, body: "approval blocked" };
  const btn = await open("[data-approve-project]");
  click(btn);
  await settleAll();
  assert.match(flash(), /Approve failed: .*approval blocked/);
  assert.equal(q("[data-approve-project]").disabled, false);
  delete routes["POST /api/v1/projects/api/approve"];
});

test("key requests can be approved or denied, and failures are flashed", async () => {
  const btn = await open("[data-approve-key-request]");
  click(btn);
  await settleAll();
  assert.equal(callsTo("POST", "/api/v1/key-requests/kr1/approve").length, 1);
  assert.match(flash(), /Key request approved/);
  click(q("[data-deny-key-request]"));
  await settleAll();
  assert.equal(callsTo("POST", "/api/v1/key-requests/kr1/deny").length, 1);
  assert.match(flash(), /Key request denied/);
  routes["POST /api/v1/key-requests/kr1/approve"] = { status: 500, body: "nope" };
  click(q("[data-approve-key-request]"));
  await settleAll();
  assert.match(flash(), /Key request approve failed: .*nope/);
  delete routes["POST /api/v1/key-requests/kr1/approve"];
});

test("the FunnelBarn link form saves a URL, clears it, and reports failures", async () => {
  const form = await open("[data-funnelbarn-form]");
  form.querySelector("input[name=funnelbarn_url]").value = " https://fb.test/p ";
  submit(form);
  await settleAll();
  const put = callsTo("PUT", "/funnelbarn").at(-1);
  assert.deepEqual(JSON.parse(put.init.body), { funnelbarn_url: "https://fb.test/p" });
  assert.match(flash(), /FunnelBarn link saved for/);
  q("[data-funnelbarn-form] input[name=funnelbarn_url]").value = "";
  submit(q("[data-funnelbarn-form]"));
  await settleAll();
  assert.match(flash(), /FunnelBarn link cleared for/);
  routes["PUT /api/v1/projects/"] = { status: 400, body: "bad url" };
  submit(q("[data-funnelbarn-form]"));
  await settleAll();
  assert.match(flash(), /Saving the FunnelBarn link failed: .*bad url/);
  delete routes["PUT /api/v1/projects/"];
});

test("deleting a project asks for confirmation, then deletes it", async () => {
  const btn = await open("[data-delete-project]");
  win.confirm = () => false;
  globalThis.confirm = win.confirm;
  click(btn);
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/projects/").length, 0);
  win.confirm = () => true;
  globalThis.confirm = win.confirm;
  click(q("[data-delete-project]"));
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/projects/").length, 1);
  assert.match(flash(), /deleted/);
  routes["DELETE /api/v1/projects/"] = { status: 409, body: { error: "project has keys" } };
  click(q("[data-delete-project]"));
  await settleAll();
  assert.match(flash(), /Delete failed: project has keys/);
  delete routes["DELETE /api/v1/projects/"];
});

test("deleting the selected project clears the scope and its stored key", async () => {
  const core = await import("../src/core.ts");
  const btn = await open("[data-delete-project]");
  const slug = btn.dataset.deleteProject;
  core.state.currentProject = slug;
  win.localStorage.setItem(core.projectKey, slug);
  win.confirm = () => true;
  globalThis.confirm = win.confirm;
  click(btn);
  await settleAll();
  assert.equal(core.state.currentProject, "__all");
  assert.equal(win.localStorage.getItem(core.projectKey), null);
});

test("deleting a project other than the selected one keeps the scope", async () => {
  const core = await import("../src/core.ts");
  const btn = await open("[data-delete-project]");
  core.state.currentProject = "someone-else";
  win.localStorage.setItem(core.projectKey, "someone-else");
  win.confirm = () => true;
  globalThis.confirm = win.confirm;
  click(btn);
  await settleAll();
  assert.equal(core.state.currentProject, "someone-else");
  assert.equal(win.localStorage.getItem(core.projectKey), "someone-else");
  core.state.currentProject = "__all";
  win.localStorage.removeItem(core.projectKey);
});

const withUngrouped = () => {
  routes["GET /api/v1/projects"] = () => ({ projects: [
    { id: 1, slug: "web", name: "Web", status: "active", group_id: 1, issue_count: 1, event_count: 1, log_count: 0 },
    { id: 3, slug: "docs", name: "Docs", status: "active", group_id: null, issue_count: 0, event_count: 0, log_count: 0 },
  ] });
};

test("groups can be created, filled, emptied and deleted", async () => {
  withUngrouped();
  const form = await open("#create-group-form");
  form.querySelector("[name=name]").value = "Backend";
  submit(form);
  await settleAll();
  assert.deepEqual(JSON.parse(callsTo("POST", "/api/v1/groups").at(-1).init.body), { name: "Backend" });
  assert.ok(tracked.some((t) => t[0] === "project_group_created"));
  submit(q("#create-group-form"));
  await settleAll();
  assert.equal(callsTo("POST", "/api/v1/groups").length, 1, "an empty name posts nothing");

  const add = q("[data-add-to-group]");
  const select = add.querySelector("select");
  select.value = select.options[select.options.length - 1].value;
  submit(add);
  await settleAll();
  assert.equal(callsTo("POST", "/api/v1/groups/frontend/projects").length, 1);

  click(q("[data-remove-from-group]"));
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/groups/frontend/projects/").length, 1);

  click(q("[data-delete-group]"));
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/groups/frontend").length >= 1, true);
});

test("deleting the selected group clears the group scope and its stored key", async () => {
  const core = await import("../src/core.ts");
  withUngrouped();
  const btn = await open("[data-delete-group]");
  const slug = btn.dataset.deleteGroup;
  core.state.currentGroup = slug;
  win.localStorage.setItem(core.groupKey, slug);
  win.confirm = () => true;
  globalThis.confirm = win.confirm;
  click(btn);
  await settleAll();
  assert.equal(core.state.currentGroup, null);
  assert.equal(win.localStorage.getItem(core.groupKey), null);
});

test("group failures are flashed", async () => {
  withUngrouped();
  await open("#create-group-form");
  routes["POST /api/v1/groups"] = { status: 500, body: "group store down" };
  q("#create-group-form [name=name]").value = "X";
  submit(q("#create-group-form"));
  await settleAll();
  assert.match(flash(), /Create group failed/);
  routes["DELETE /api/v1/groups/"] = { status: 500, body: "" };
  click(q("[data-delete-group]"));
  await settleAll();
  assert.match(flash(), /Delete group failed/);
  routes["POST /api/v1/groups/frontend/projects"] = { status: 500, body: "" };
  submit(q("[data-add-to-group]"));
  await settleAll();
  assert.match(flash(), /Add to group failed/);
  delete routes["POST /api/v1/groups"];
  delete routes["DELETE /api/v1/groups/"];
  delete routes["POST /api/v1/groups/frontend/projects"];
});

test("aliases can be created and deleted, and failures are flashed", async () => {
  const form = await open("#create-alias-form");
  form.querySelector("[name=alias]").value = "marketing";
  form.querySelector("[name=project]").value = "web";
  submit(form);
  await settleAll();
  assert.deepEqual(JSON.parse(callsTo("POST", "/api/v1/aliases").at(-1).init.body), { alias: "marketing", project: "web" });
  assert.ok(tracked.some((t) => t[0] === "project_alias_created"));
  click(q("[data-delete-alias]"));
  await settleAll();
  assert.equal(callsTo("DELETE", "/api/v1/aliases/site").length, 1);
  assert.match(flash(), /Alias "site" deleted/);
  routes["DELETE /api/v1/aliases/"] = { status: 500, body: "" };
  click(q("[data-delete-alias]"));
  await settleAll();
  assert.match(flash(), /Delete alias failed/);
  routes["POST /api/v1/aliases"] = { status: 500, body: "dupe" };
  q("#create-alias-form [name=alias]").value = "m2";
  q("#create-alias-form [name=project]").value = "web";
  submit(q("#create-alias-form"));
  await settleAll();
  assert.match(flash(), /Create alias failed/);
});

test("the system page shows the health snapshot and survives a failing health call", async () => {
  await go("#/system");
  assert.ok(callsTo("GET", "/api/v1/health").length >= 1);
  routes["GET /api/v1/health"] = { status: 500, body: "" };
  await go("#/alerts");
  await go("#/system");
  assert.ok(text("#overview-view").length > 0);
});

test("a quiet instance shows idle, a stalled one shows unhealthy", async () => {
  const quiet = { status: "degraded", ingest: { healthy: false, reasons: ["no event persisted for 2h0m0s (threshold 30m0s)"], hasEvents: true, lastEventAgeSeconds: 7200, queueDepth: 0, queueDepthKnown: false, walSizeBytes: 100, spoolBacklogKnown: true, spoolBacklogBytes: 0 } };
  routes["GET /api/v1/health"] = { status: 200, body: JSON.stringify(quiet) };
  await go("#/alerts");
  await go("#/system");
  assert.match(text("#overview-view"), /idle/);
  assert.doesNotMatch(text("#overview-view"), /unhealthy/);
  routes["GET /api/v1/health"] = { status: 200, body: JSON.stringify({ status: "degraded", ingest: { ...quiet.ingest, spoolBacklogBytes: 4096 } }) };
  await go("#/alerts");
  await go("#/system");
  assert.match(text("#overview-view"), /unhealthy/);
  delete routes["GET /api/v1/health"];
});

test("the settings logout button signs out", async () => {
  routes["POST /api/v1/logout"] = {};
  click(await open("#settings-logout"));
  await settleAll();
  assert.equal(callsTo("POST", "/api/v1/logout").length, 1);
});


test("a settings load failure renders the error state", async () => {
  routes["GET /api/v1/settings"] = { status: 500, body: "settings backend down" };
  await go("#/alerts");
  await go("#/settings");
  assert.ok(callsTo("GET", "/api/v1/settings").length > 1, "the load was attempted");
  assert.match(text("#overview-view"), /Settings/, "the view still renders");
});
