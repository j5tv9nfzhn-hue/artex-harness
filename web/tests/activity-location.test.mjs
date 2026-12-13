import assert from "node:assert/strict";
import test from "node:test";
import { activityLocation } from "../src/lib/activity-location.js";

test("activity location finds rows nested in process and turn work groups", () => {
  const rows = [{ type: "turnlog", key: "turn:r:2", work: {
    key: "turnwork:turn:r:2", blocks: [{ type: "process", key: "process:a1", items: [
      { type: "tool", key: "a1", seq: 41, done: true, name: "Read" },
      { type: "toolgroup", key: "g:a2", items: [{ type: "tool", key: "a2", seq: 42, done: true, name: "Read" }] },
    ] },
  ], }, tail: [] }];
  const found = activityLocation(rows, 42, "conv:7");
  assert.equal(found.key, "a2");
  assert.equal(found.index, 0);
  assert.ok(found.disclosures.includes("conv:7:turnwork:turnwork:turn:r:2"));
  assert.ok(found.disclosures.includes("conv:7:process:process:a1"));
  assert.ok(found.disclosures.includes("conv:7:toolgroup:g:a2"));
});

test("activity location does not guess a missing or structural activity", () => {
  assert.equal(activityLocation([{ type: "event", key: "a1", seq: 1, structural: true }], 1, "conv:7"), null);
  assert.equal(activityLocation([{ type: "msg", key: "a2", seq: 2, role: "assistant" }], 9, "conv:7"), null);
});
