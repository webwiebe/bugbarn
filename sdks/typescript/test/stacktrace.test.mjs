import assert from "node:assert/strict";
import test from "node:test";

import { normalizeError, parseStacktrace } from "../dist/esm/stacktrace.js";

test("parseStacktrace reads named and bare frames and skips the message line", () => {
  const frames = parseStacktrace([
    "Error: boom",
    "    at run (/srv/app/src/job.js:12:5)",
    "    at /srv/app/src/main.js:3:9",
    "    at <anonymous>",
  ].join("\n"));

  assert.deepEqual(frames, [
    { file: "/srv/app/src/job.js", line: 12, column: 5, function: "run", module: "job.js" },
    { file: "/srv/app/src/main.js", line: 3, column: 9, module: "main.js" },
  ]);
});

test("parseStacktrace returns undefined without frames", () => {
  assert.equal(parseStacktrace(undefined), undefined);
  assert.equal(parseStacktrace("Error: boom"), undefined);
});

test("normalizeError keeps an Error and wraps anything else", () => {
  const original = new TypeError("bad");
  assert.equal(normalizeError(original), original);
  assert.equal(normalizeError("text").message, "text");
  assert.equal(normalizeError({ reason: 1 }).message, "Unknown error");
});
