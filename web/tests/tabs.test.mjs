import assert from "node:assert/strict";
import test from "node:test";
import { nextActiveAfterClose } from "../src/lib/tabs.js";

const tabs = [{ id: "a" }, { id: "b" }, { id: "c" }, { id: "d" }];

test("closing a non-active tab keeps the current selection", () => {
  assert.equal(nextActiveAfterClose(tabs, "b", "c"), "b");
});

test("closing the active tab hands the position to the tab that takes its slot", () => {
  // b closes → c slides into b's position and becomes active (not the last tab).
  assert.equal(nextActiveAfterClose(tabs, "b", "b"), "c");
  assert.equal(nextActiveAfterClose(tabs, "a", "a"), "b");
});

test("closing the last active tab falls back to the previous one", () => {
  assert.equal(nextActiveAfterClose(tabs, "d", "d"), "c");
});

test("closing the only tab clears the selection", () => {
  assert.equal(nextActiveAfterClose([{ id: "only" }], "only", "only"), null);
});

test("an unknown closed id never moves the selection", () => {
  assert.equal(nextActiveAfterClose(tabs, "b", "missing"), "b");
});
