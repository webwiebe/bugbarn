import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";

import { checkIn, createTransport, init, shutdown } from "../dist/esm/index.js";

// sdks/check-in-contract.json is shared with the Go and Python SDKs.
const contract = JSON.parse(readFileSync(new URL("../../check-in-contract.json", import.meta.url), "utf8"));

// Reads a duration text in any SDK's spelling (3600s, 1h, 1h0m0s) as seconds.
function wireSeconds(text) {
  const parts = [...text.matchAll(/(\d+(?:\.\d+)?)([hms])/g)];
  assert.ok(parts.length > 0, `not a duration: ${text}`);
  return parts.reduce((total, [, n, unit]) => total + Number(n) * { h: 3600, m: 60, s: 1 }[unit], 0);
}

test("check-in URLs follow the shared contract", async () => {
  const realFetch = globalThis.fetch;
  const urls = [];
  globalThis.fetch = async (url) => {
    urls.push(url);
    return { ok: true, status: 200 };
  };
  try {
    for (const c of contract.urls) {
      const transport = createTransport("k", c.endpoint);
      await transport.sendCheckIn(c.slug, { status: "ok" });
      await transport.flush({ timeoutMs: 2000 });
    }
  } finally {
    globalThis.fetch = realFetch;
  }
  assert.deepEqual(urls, contract.urls.map((c) => c.url));
});

test("check-in bodies follow the shared contract", async () => {
  const sent = [];
  init({
    apiKey: "k",
    transport: { async send() {}, async sendCheckIn(slug, body) { sent.push(body); }, async flush() {} },
    installDefaultHandlers: false,
  });
  try {
    for (const c of contract.bodies) {
      const options = {};
      for (const key of ["interval", "grace", "schedule", "timezone", "message"]) {
        if (c[key] !== undefined) {
          options[key] = c[key];
        }
      }
      assert.equal(await checkIn("job", c.status, options), true, c.name);
      const body = { ...sent.pop() };
      for (const key of ["interval", "grace"]) {
        if (typeof body[key] === "string") {
          body[key] = wireSeconds(body[key]);
        }
      }
      assert.deepEqual(body, c.wire, c.name);
    }

    for (const c of contract.refused) {
      const options = {};
      for (const key of ["interval", "schedule", "timezone"]) {
        if (c[key] !== undefined) {
          options[key] = c[key];
        }
      }
      assert.equal(await checkIn("job", c.status, options), false, c.name);
    }
    assert.deepEqual(sent, [], "a refused check-in must send nothing");
  } finally {
    await shutdown();
  }
});
