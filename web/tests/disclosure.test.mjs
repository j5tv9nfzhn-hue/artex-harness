import test from "node:test";
import assert from "node:assert/strict";
import {
  clearDisclosures,
  peekDisclosure,
  setDisclosure,
} from "../src/lib/disclosure.js";

test("disclosure state survives a remount and records user choice", () => {
  clearDisclosures();
  setDisclosure("tool:b1", true, { user: true });
  assert.deepEqual(peekDisclosure("tool:b1"), { open: true, user: true });
  setDisclosure("tool:b1", false, { user: false });
  assert.deepEqual(peekDisclosure("tool:b1"), { open: false, user: false });
  clearDisclosures();
  assert.equal(peekDisclosure("tool:b1"), null);
});

test("missing keys are a no-op", () => {
  setDisclosure("", true);
  assert.equal(peekDisclosure(""), null);
  assert.equal(peekDisclosure(undefined), null);
});
