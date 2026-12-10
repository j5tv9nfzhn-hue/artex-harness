import assert from "node:assert/strict";
import test from "node:test";
import { createActivityFeed } from "../src/lib/activity-feed.js";
import { applyActivity } from "../src/lib/timeline.js";

const settle = async () => { for (let i = 0; i < 5; i++) await new Promise(resolve => setImmediate(resolve)); };
function feedHarness(fetcher) {
  const timers = new Map(); let serial = 0;
  const feed = createActivityFeed({ id: "42", fetcher,
    schedule(fn, delay) { const id = ++serial; timers.set(id, { fn, delay }); return id; },
    unschedule(id) { timers.delete(id); },
  });
  return { feed, timers, async next() { const [id, timer] = timers.entries().next().value; timers.delete(id); await timer.fn(); await settle(); } };
}

test("a stopped conversation ignores a late response and does not schedule a poll", async () => {
  let resolve;
  const h = feedHarness(() => new Promise(r => { resolve = r; }));
  h.feed.start(); h.feed.stop();
  resolve(Response.json({ items: [{ seq: 1, kind: "result", detail: "结果" }], cursor: 1 }));
  await settle();
  assert.equal(h.feed.getSnapshot().rows.length, 0);
  assert.equal(h.timers.size, 0);
});
test("manual retry restarts a conversation and retains committed history", async () => {
  const urls = [];
  const h = feedHarness(async url => { urls.push(url); return Response.json({ items: [{ seq: 2, kind: "result", detail: "???" }], cursor: 2, running: false }); });
  h.feed.start(); await settle();
  h.feed.retry(); await settle();
  assert.match(urls[1], /since=2/);
  assert.equal(h.feed.getSnapshot().rows.length, 1);
  assert.equal(h.timers.size, 1);
  h.feed.stop();
});
test("timeline preserves detail, pairs tool results and de-duplicates polls", () => {
  const activities = [{ seq: 1, kind: "user", summary: "index", detail: "full\nbody" },
    { seq: 2, kind: "tool_use", tool_use_id: "call1", detail: "args" },
    { seq: 3, kind: "tool_result", tool_use_id: "call1", detail: "output", is_error: true }];
  const rows = activities.reduce(applyActivity, []);
  assert.equal(rows[0].text, "full\nbody");
  assert.equal(rows[1].result, "output");
  assert.equal(rows[1].isError, true);
  assert.equal(activities.reduce(applyActivity, rows).length, 2);
});

test("conversation running state follows the server across stop and idle polls", async () => {
  let count = 0;
  const h = feedHarness(async () => Response.json({ items: [], cursor: 0, running: ++count === 1 }));
  assert.equal(h.feed.getSnapshot().running, null);
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().running, true);
  await h.next();
  assert.equal(h.feed.getSnapshot().running, false);
  assert.equal(h.feed.getSnapshot().live, "done");
  h.feed.stop();
});

test("an idle poll that returns the same data keeps the snapshot identity", async () => {
  const h = feedHarness(async () => Response.json({ items: [], cursor: 0, running: false }));
  h.feed.start(); await settle();
  const first = h.feed.getSnapshot();
  await h.next();
  assert.equal(h.feed.getSnapshot(), first, "identical polls must not repaint subscribers");
  h.feed.stop();
});

test("final error status survives into the activity history", () => {
  const history = applyActivity([], { seq: 12, kind: "result", detail: "模型暂时不可用\n请重试", is_error: true });
  assert.equal(history[0].isError, true);
  assert.equal(history[0].text, "模型暂时不可用\n请重试");
});

test("conversation approval history preserves the addressing id and full input", () => {
  const rows = applyActivity([], { seq: 3, kind: "intercept_request", summary: "index", detail: JSON.stringify({ pending_id: 27, tool: "Bash", input: { command: "echo approval" } }) });
  assert.equal(rows[0].pendingId, 27);
  assert.equal(rows[0].tool, "Bash");
  assert.match(rows[0].input, /echo approval/);
});

test("conversation poll exposes the live draft and clears it when the turn ends", async () => {
  let count = 0;
  const fetcher = async () => Response.json(count++ === 0
    ? { items: [], cursor: 0, running: true, draft: { kind: "text", text: "正在写" } }
    : { items: [], cursor: 0, running: false, draft: { kind: "text", text: "" } });
  const h = feedHarness(fetcher);
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().draft.text, "正在写");
  assert.equal(h.feed.getSnapshot().rows.length, 0, "preview must not become a transcript row");

  await h.next();
  assert.equal(h.feed.getSnapshot().draft, null, "empty draft clears");
  h.feed.stop();
});

test("an unchanged draft keeps its object identity across polls", async () => {
  const h = feedHarness(async () => Response.json({ items: [], cursor: 0, running: true, draft: { kind: "text", text: "同一段" } }));
  h.feed.start(); await settle();
  const first = h.feed.getSnapshot().draft;
  await h.next();
  assert.equal(h.feed.getSnapshot().draft, first);
  h.feed.stop();
});

test("conversation poll without a draft field keeps draft null", async () => {
  const h = feedHarness(async () => Response.json({ items: [], cursor: 0, running: false }));
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().draft, null);
  h.feed.stop();
});

test("inserted instructions keep their marker and the delivery ack is a centered notice", () => {
  const rows = applyActivity([], { seq: 1, kind: "user", detail: JSON.stringify({ text: "改为只测登录", insert: "steer" }) });
  assert.equal(rows[0].text, "改为只测登录");
  assert.equal(rows[0].insert, "steer");
  const next = applyActivity(rows, {
    seq: 2, kind: "steer_ack", summary: "插队指令已送达（工具边界），本轮已纳入执行",
    detail: JSON.stringify({ ids: [1], boundary: "tool-boundary" }),
  });
  assert.equal(next[1].role, "notice");
  assert.match(next[1].text, /工具边界/);
});

test("compaction is surfaced as a centered process notice", () => {
  const rows = applyActivity([], { seq: 9, kind: "compaction", summary: "上下文已压缩：较早对话已摘要（约 64000 tokens）" });
  assert.equal(rows[0].role, "notice");
  assert.match(rows[0].text, /已压缩/);
});
