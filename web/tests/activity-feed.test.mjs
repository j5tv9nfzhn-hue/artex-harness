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

test("location loads reverse history pages without moving live cursor or clearing preview", async () => {
  const urls = [];
  const h = feedHarness(async url => {
    urls.push(url);
    if (url.includes("since=")) return Response.json({ items: [{ seq: 100, kind: "user", detail: "latest" }], cursor: 100, running: true,
      draft: { kind: "text", text: "live", item_id: "p", revision: 3, version: 1 } });
    if (url.includes("before=90")) return Response.json({ items: [{ seq: 2, kind: "user", detail: "old" }], hasMore: false });
    return Response.json({ items: [{ seq: 90, kind: "text", detail: "later page" }], hasMore: true });
  });
  h.feed.start(); await settle();
  const preview = h.feed.getSnapshot().draft;
  const rows = await h.feed.ensureActivity(2);
  assert.ok(rows.some(row => row.seq === 2));
  assert.ok(urls.some(url => url.includes("before=90")));
  assert.equal(h.feed.getSnapshot().draft, preview);
  assert.equal(h.feed.getSnapshot().running, true);
  await h.next();
  assert.match(urls.at(-1), /since=100/);
  await assert.rejects(h.feed.ensureActivity(3), /未找到/);
  h.feed.stop();
});

test("stopping a feed prevents a late history page from publishing", async () => {
  let resolve;
  const h = feedHarness(() => new Promise(r => { resolve = r; }));
  const pending = h.feed.ensureActivity(4);
  h.feed.stop();
  resolve(Response.json({ items: [{ seq: 4, kind: "user", detail: "late" }], hasMore: false }));
  await assert.rejects(pending);
  assert.equal(h.feed.getSnapshot().rows.length, 0);
});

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

test("feed projects previews transactionally, preserves idle identities and follows the server cadence", async () => {
  const urls = [], draft = { kind: "text", text: "partial", item_id: "answer", revision: 1, version: 1 };
  let count = 0;
  const h = feedHarness(async url => {
    urls.push(url);
    return Response.json(count++ === 0 ? { items: [], cursor: 0, draft, running: true }
      : { items: [{ seq: 3, kind: "text", revision: 1, detail: "full answer", metadata: { item_id: "answer" } }], cursor: 3, draft, running: count < 4 });
  });
  h.feed.start(); await settle();
  const initial = h.feed.getSnapshot();
  assert.equal(initial.rows.length, 0);
  assert.equal(initial.projectedRows[0].draft, true);
  assert.equal([...h.timers.values()][0].delay, 400);
  await h.next();
  const committed = h.feed.getSnapshot();
  assert.equal(committed.rows.length, 1);
  assert.equal(committed.projectedRows.length, 1);
  assert.equal(committed.projectedRows[0].key, initial.projectedRows[0].key);
  assert.equal(committed.projectedRows[0].text, "full answer");
  assert.equal(committed.draft, null);
  await h.next();
  assert.match(urls[2], /since=3/);
  assert.equal(h.feed.getSnapshot(), committed);
  await h.next();
  assert.equal(h.feed.getSnapshot().running, false);
  assert.equal([...h.timers.values()][0].delay, 1200);
  h.feed.stop();
});

test("reset discards rollback indexes and ignores a previously in-flight response", async () => {
  const requests = [];
  const h = feedHarness((url, options) => new Promise(resolve => requests.push({ url, signal: options.signal, resolve })));
  h.feed.start();
  requests[0].resolve(Response.json({ items: [{ seq: 8, kind: "text", revision: 2, detail: "rolled back", metadata: { item_id: "old" } }], cursor: 8, running: true,
    draft: { kind: "text", text: "old preview", item_id: "preview-old", revision: 2, version: 10 } }));
  await settle();
  const pending = h.next();
  assert.match(requests[1].url, /since=8/);
  h.feed.reset();
  assert.equal(requests[1].signal.aborted, true);
  assert.match(requests[2].url, /since=0/);
  requests[1].resolve(Response.json({ items: [{ seq: 9, kind: "result", revision: 2, detail: "late old answer" }], cursor: 9, running: false }));
  requests[2].resolve(Response.json({ items: [{ seq: 1, kind: "user", detail: "retained" }], cursor: 1, running: true,
    draft: { kind: "text", text: "new run", item_id: "preview-new", revision: 2, version: 1 } }));
  await pending; await settle();
  const state = h.feed.getSnapshot();
  assert.deepEqual(state.rows.map(row => row.text), ["retained"]);
  assert.deepEqual(state.projectedRows.map(row => row.text), ["retained", "new run"]);
  assert.equal(state.draft.version, 1, "a reset must also clear version watermarks");
  assert.equal(h.timers.size, 1);
  h.feed.stop();
});

test("a 404 stops retries and removes ephemeral rows but retains durable history", async () => {
  let count = 0;
  const h = feedHarness(async () => ++count === 1 ? Response.json({ items: [{ seq: 1, kind: "user", detail: "human" }], cursor: 1, running: true,
    draft: { kind: "thinking", text: "partial", item_id: "p", revision: 1, version: 1 } }) : new Response("gone", { status: 404 }));
  h.feed.start(); await settle();
  const rows = h.feed.getSnapshot().rows;
  await h.next();
  const state = h.feed.getSnapshot();
  assert.equal(state.live, "gone");
  assert.equal(state.running, false);
  assert.equal(state.rows, rows);
  assert.equal(state.projectedRows.length, 1);
  assert.equal(state.draft, null);
  assert.equal(h.timers.size, 0);
  assert.match(state.error, /不存在/);
  h.feed.stop();
});

test("transient errors back off, retry the same cursor and recover without losing previews", async () => {
  let count = 0;
  const urls = [];
  const h = feedHarness(async url => {
    urls.push(url);
    count += 1;
    if (count === 1) return Response.json({ items: [{ seq: 5, kind: "user", detail: "human" }], cursor: 5, running: true,
      draft: { kind: "text", text: "preview", item_id: "p", revision: 1, version: 1 } });
    if (count < 4) return new Response("temporary service failure", { status: 503 });
    return Response.json({ items: [], cursor: 5, running: false });
  });
  h.feed.start(); await settle();
  const first = h.feed.getSnapshot();
  await h.next();
  const failed = h.feed.getSnapshot();
  const delay = [...h.timers.values()][0].delay;
  assert.equal(failed.live, "reconnecting");
  assert.equal(failed.rows, first.rows);
  assert.equal(failed.projectedRows, first.projectedRows);
  assert.match(failed.error, /temporary service failure/);
  await h.next();
  assert.ok([...h.timers.values()][0].delay > delay);
  await h.next();
  assert.equal(h.feed.getSnapshot().live, "done");
  assert.equal(h.feed.getSnapshot().error, "");
  assert.equal(h.feed.getSnapshot().draft, null);
  assert.ok(urls.slice(1).every(url => /since=5/.test(url)));
  h.feed.stop();
});
