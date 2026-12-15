import assert from "node:assert/strict";
import test from "node:test";

import { createTransport } from "../dist/esm/index.js";

// A second flush that waited for a send in progress must also wait for the
// batch that send started next: the first drain's finally block hands the
// remaining queue to a new drain, and the waiting flush used to return as
// soon as the queue was empty, with that batch still on the wire.
test("flush waits for the batch queued behind the one in flight", async () => {
  const realFetch = globalThis.fetch;
  const pending = [];
  globalThis.fetch = (url, init) =>
    new Promise((resolve) => {
      pending.push({ body: JSON.parse(init.body), resolve: () => resolve({ ok: true, status: 202 }) });
    });
  try {
    const transport = createTransport("k", "http://bugbarn.test");
    await transport.send({ body: "A" });
    const first = transport.flush({ timeoutMs: 0 });
    await new Promise((r) => setImmediate(r));
    assert.equal(pending.length, 1, "the first event is on the wire");

    await transport.send({ body: "B" });
    let secondDone = false;
    const second = transport.flush({ timeoutMs: 0 }).then(() => {
      secondDone = true;
    });
    await new Promise((r) => setImmediate(r));

    pending[0].resolve();
    await first;
    await new Promise((r) => setImmediate(r));
    assert.equal(pending.length, 2, "the second event went out after the first");
    assert.equal(secondDone, false, "flush returned while the second event was still being sent");

    pending[1].resolve();
    await second;
    assert.equal(secondDone, true);
  } finally {
    globalThis.fetch = realFetch;
  }
});
