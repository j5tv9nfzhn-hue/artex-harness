import assert from "node:assert/strict";
import test from "node:test";
import { conversationControls, conversationIsRunning, draftAfterSend, taskControls } from "../src/lib/conversations.js";

test("a confirmed poll overrides stale running metadata in both directions", () => {
  assert.equal(conversationIsRunning({ running: true }, false), false);
  assert.equal(conversationIsRunning({ running: false }, true), true);
  assert.equal(conversationIsRunning({ running: true }, null), true);
  assert.equal(conversationIsRunning({ running: false }, undefined), false);
  assert.equal(conversationIsRunning(undefined, null), false);
});

test("connection status alone never implies that a conversation is generating", () => {
  for (const live of ["connecting", "streaming", "reconnecting", "done"]) {
    assert.equal(conversationIsRunning({ live }, null), false);
    assert.equal(conversationIsRunning({ live, running: true }, null), true);
  }
});

test("generation and stopping block another message while keeping the draft editable", () => {
  const initial = { selected: "1" };
  assert.deepEqual(conversationControls(initial), { canSend: true, canStop: false, canEdit: true, canInsert: false, canInterrupt: false });
  assert.deepEqual(conversationControls({ ...initial, sending: true }), { canSend: false, canStop: false, canEdit: true, canInsert: false, canInterrupt: false });
  assert.deepEqual(conversationControls({ ...initial, running: true }), { canSend: false, canStop: true, canEdit: true, canInsert: true, canInterrupt: true });
  assert.deepEqual(conversationControls({ ...initial, running: true, stopping: true }), { canSend: false, canStop: false, canEdit: true, canInsert: false, canInterrupt: false });
  assert.deepEqual(conversationControls({ ...initial, stopping: true }), { canSend: false, canStop: false, canEdit: true, canInsert: false, canInterrupt: false });
  assert.deepEqual(conversationControls(initial), { canSend: true, canStop: false, canEdit: true, canInsert: false, canInterrupt: false });
});

test("mid-turn insertion needs a running turn and no in-flight request", () => {
  assert.equal(conversationControls({ selected: 1, running: true }).canInsert, true);
  assert.equal(conversationControls({ selected: 1, running: true, sending: true }).canInsert, false);
  assert.equal(conversationControls({ selected: 1, running: true, stopping: true }).canInterrupt, false);
  assert.equal(conversationControls({ selected: 1 }).canInsert, false);
});

test("archived and unselected conversations cannot send, stop, insert or edit", () => {
  const off = { canSend: false, canStop: false, canEdit: false, canInsert: false, canInterrupt: false };
  assert.deepEqual(conversationControls({ selected: null, running: true }), off);
  assert.deepEqual(conversationControls({ selected: 1, archived: true, running: true }), off);
});

test("send acknowledgement clears the submitted draft and preserves later edits", () => {
  assert.equal(draftAfterSend("first", "first"), "");
  assert.equal(draftAfterSend("next draft", "first"), "next draft");
  assert.equal(draftAfterSend("first plus more", "first"), "first plus more");
});

test("task pause/resume eligibility follows lifecycle and excludes all terminal states", () => {
  const disabled = { pause: false, resume: false, stop: false };
  assert.deepEqual(taskControls(null), disabled);
  assert.deepEqual(taskControls({ id: 1 }), disabled);
  assert.deepEqual(taskControls({ id: 1, status: "running" }), { pause: true, resume: false, stop: true });
  assert.deepEqual(taskControls({ id: 1, status: "queued" }), { pause: true, resume: false, stop: true });
  assert.deepEqual(taskControls({ id: 1, status: "paused", paused: true }), { pause: false, resume: true, stop: true });
  assert.deepEqual(taskControls({ id: 1, status: "running" }, true), disabled);
  for (const status of ["done", "achieved", "failed", "timeout", "cancelled", "archived", "deleted"]) {
    assert.deepEqual(taskControls({ id: 1, status, paused: true }), disabled, status);
  }
});
