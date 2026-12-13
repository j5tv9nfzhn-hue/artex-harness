import test from "node:test";
import assert from "node:assert/strict";
import { createApprovalRegistry } from "../src/lib/approvals.js";

const settle = async () => { for (let i = 0; i < 5; i++) await new Promise(r => setImmediate(r)); };
function registry(request) {
  const timers = new Map(); let serial = 0;
  return { timers, store: createApprovalRegistry({ request, schedule(fn) { timers.set(++serial, fn); return serial; }, unschedule(id) { timers.delete(id); } }) };
}

test("virtual rows share a pending request and reload authoritative external decisions", async () => {
  let status = "pending", requests = 0;
  const h = registry(async () => { requests++; return { id: 8, status }; });
  const row = h.store.entry(8);
  const off = row.subscribe(() => {}), off2 = h.store.entry("8").subscribe(() => {});
  await settle();
  assert.equal(requests, 1);
  assert.equal(row.getSnapshot().status, "pending");
  status = "allowed";
  const poll = [...h.timers.values()][0]; await poll(); await settle();
  assert.equal(row.getSnapshot().status, "allowed");
  assert.equal(h.timers.size, 0);
  off(); off2();
  row.subscribe(() => {})(); await settle();
  assert.equal(row.getSnapshot().status, "allowed", "remount must not reset to pending");
});

test("a POST acknowledgement never invents an allowed verdict", async () => {
  let resolvePost, calls = 0;
  const h = registry(async (_url, options) => {
    calls++;
    if (options?.method === "POST") return new Promise(r => { resolvePost = r; });
    return { status: "denied", reason: "another tab denied it" };
  });
  const row = h.store.entry(9);
  const deciding = row.decide("allow");
  assert.equal(row.getSnapshot().status, "pending");
  assert.equal(row.getSnapshot().deciding, true);
  assert.equal(row.decide("allow") instanceof Promise, true);
  resolvePost({ ok: true }); await deciding;
  assert.equal(calls, 2);
  assert.equal(row.getSnapshot().status, "denied");
  assert.equal(row.getSnapshot().deciding, false);
});

test("failed decisions keep a reason and reconcile the server status", async () => {
  const h = registry(async (_url, options) => {
    if (options?.method === "POST") throw new Error("approval already resolved");
    return { status: "timeout", reason: "timeout policy" };
  });
  const row = h.store.entry(10);
  await row.decide("deny");
  assert.equal(row.getSnapshot().status, "timeout");
  assert.match(row.getSnapshot().error, /already resolved/);
});

test("a late pending read never reopens an immutable decision", async () => {
  let status = "allowed";
  const h = registry(async () => ({ status })), row = h.store.entry(13);
  await row.refresh();
  status = "pending"; await row.refresh();
  assert.equal(row.getSnapshot().status, "allowed");
  await row.decide("allow");
  assert.equal(row.getSnapshot().status, "allowed");
});

test("poll failures are visible and unsubscribe cancels retries", async () => {
  const h = registry(async () => { throw new Error("offline"); });
  const row = h.store.entry(12), off = row.subscribe(() => {});
  await settle();
  assert.match(row.getSnapshot().error, /offline/);
  assert.equal(h.timers.size, 1);
  off(); assert.equal(h.timers.size, 0);
});
