import assert from "node:assert/strict";
import test from "node:test";
import { readSSE } from "../src/lib/sse.js";
import { createActivityFeed } from "../src/lib/activity-feed.js";
import { applyActivity, applyEvent } from "../src/lib/timeline.js";

const encoder = new TextEncoder();
const frame = event => `data: ${JSON.stringify(event)}\n\n`;
function body(text, chunkSize = 11, onCancel = () => {}) {
  const bytes = encoder.encode(text);
  let offset = 0;
  return new ReadableStream({ pull(controller) {
    if (offset === bytes.length) { controller.close(); return; }
    controller.enqueue(bytes.slice(offset, offset + chunkSize)); offset = Math.min(bytes.length, offset + chunkSize);
  }, cancel: onCancel });
}
const collect = async (stream, opts) => { const result = []; for await (const e of readSSE(stream, opts)) result.push(e); return result; };
const settle = async () => { for (let i = 0; i < 5; i++) await new Promise(resolve => setImmediate(resolve)); };
function feedHarness(fetcher, kind = "task") {
  const timers = new Map(); let serial = 0;
  const feed = createActivityFeed({ id: "42", kind, fetcher,
    schedule(fn, delay) { const id = ++serial; timers.set(id, { fn, delay }); return id; },
    unschedule(id) { timers.delete(id); },
  });
  return { feed, timers, async next() { const [id, timer] = timers.entries().next().value; timers.delete(id); await timer.fn(); await settle(); } };
}
const message = seq => [
  { type: "TEXT_MESSAGE_START", seq, messageId: `m${seq}`, role: "assistant" },
  { type: "TEXT_MESSAGE_CONTENT", seq, messageId: `m${seq}`, delta: "完整正文" },
  { type: "TEXT_MESSAGE_END", seq, messageId: `m${seq}` },
];

test("SSE decodes split UTF-8, CRLF, comments and multiline data", async () => {
  const text = ': heartbeat\r\nevent: update\r\ndata: {"type":"TEXT_MESSAGE_CONTENT",\r\ndata: "delta":"你好 🌍"}\r\n\r\n';
  assert.deepEqual(await collect(body(text, 1)), [{ type: "TEXT_MESSAGE_CONTENT", delta: "你好 🌍" }]);
});
test("SSE supports CR line endings and ignores unterminated EOF frames", async () => {
  assert.deepEqual(await collect(body('data: {"type":"done"}\r\rdata: {"type":"unfinished"}')), [{ type: "done" }]);
});
test("SSE invalid JSON and oversized frames report a visible error", async () => {
  await assert.rejects(collect(body('data: {broken}\n\n')), /格式无效/);
  await assert.rejects(collect(body('data: ' + 'x'.repeat(40)), { maxFrameSize: 16 }), /上限/);
});
test("cancelling a silent SSE reader releases its pending read", async () => {
  let cancelled = false;
  const controller = new AbortController();
  const pending = collect(new ReadableStream({ cancel() { cancelled = true; } }), { signal: controller.signal });
  controller.abort();
  assert.deepEqual(await pending, []);
  assert.equal(cancelled, true);
});
test("activity cursor commits after END, never after a partial message", async () => {
  const urls = []; let count = 0;
  const h = feedHarness(async url => { urls.push(url); count++;
    const events = count === 1 ? message(8).slice(0, 2) : [...message(8), { type: "RUN_FINISHED" }];
    return new Response(body(events.map(frame).join("")));
  });
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().rows.length, 0);
  assert.equal(h.feed.getSnapshot().live, "reconnecting");
  await h.next();
  assert.match(urls[1], /since=0/);
  assert.equal(h.feed.getSnapshot().rows[0].text, "完整正文");
  assert.equal(h.feed.getSnapshot().live, "done");
  h.feed.stop();
});
test("connection rollover resumes at the committed cursor without duplicates", async () => {
  const urls = []; let count = 0;
  const h = feedHarness(async url => { urls.push(url); count++;
    return new Response(body([...message(9), { type: count === 1 ? "RUN_RESUMED" : "RUN_FINISHED" }].map(frame).join("")));
  });
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().live, "reconnecting");
  assert.equal([...h.timers.values()][0].delay, 200);
  await h.next();
  assert.match(urls[1], /since=9/);
  assert.equal(h.feed.getSnapshot().rows.length, 1);
  h.feed.stop();
});
test("RUN_ERROR cancels the old reader before retry and repeated failures back off", async () => {
  let cancelled = 0;
  const h = feedHarness(async () => new Response(new ReadableStream({ start(c) {
    c.enqueue(encoder.encode(frame({ type: "RUN_ERROR", message: "模型暂时不可用\n请重试" })));
  }, cancel() { cancelled++; } })));
  h.feed.start(); await settle();
  assert.equal(cancelled, 1);
  assert.match(h.feed.getSnapshot().error, /模型暂时不可用/);
  assert.equal([...h.timers.values()][0].delay, 600);
  await h.next();
  assert.equal(cancelled, 2);
  assert.equal([...h.timers.values()][0].delay, 1080);
  h.feed.stop(); assert.equal(h.timers.size, 0);
});
test("a stopped conversation ignores a late response and does not schedule a poll", async () => {
  let resolve;
  const h = feedHarness(() => new Promise(r => { resolve = r; }), "conv");
  h.feed.start(); h.feed.stop();
  resolve(Response.json({ items: [{ seq: 1, kind: "result", detail: "结果" }], cursor: 1 }));
  await settle();
  assert.equal(h.feed.getSnapshot().rows.length, 0);
  assert.equal(h.timers.size, 0);
});
test("manual retry restarts a conversation and retains committed history", async () => {
  const urls = [];
  const h = feedHarness(async url => { urls.push(url); return Response.json({ items: [{ seq: 2, kind: "result", detail: "???" }], cursor: 2, running: false }); }, "conv");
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
test("timeline handles repeated starts, missing tool starts and malformed approvals", () => {
  const start = message(3)[0];
  let rows = applyEvent([], start); rows = applyEvent(rows, start);
  assert.equal(rows.length, 1);
  rows = applyEvent(rows, { type: "TOOL_CALL_RESULT", seq: 4, toolCallId: "unknown", content: "evidence" });
  assert.equal(rows[1].result, "evidence");
  rows = applyEvent(rows, { type: "INTERCEPT_REQUEST", seq: 5, content: "raw approval" });
  assert.match(rows[2].input, /raw approval/);
});

test("reconnect preserves a genuinely new step after the previous step ended", async () => {
  let count = 0;
  const h = feedHarness(async () => {
    count++;
    const seq = count;
    const events = [{ type: "STEP_STARTED", stepName: `round-${seq}` }, ...message(seq),
      { type: "STEP_FINISHED" }, { type: "RUN_FINISHED" }];
    return new Response(body(events.map(frame).join("")));
  });
  h.feed.start(); await settle(); h.feed.retry(); await settle();
  assert.deepEqual(h.feed.getSnapshot().rows.filter(row => row.type === "turn").map(row => row.label), ["round-1", "round-2"]);
  h.feed.stop();
});

test("conversation running state follows the server across stop and idle polls", async () => {
  let count = 0;
  const h = feedHarness(async () => Response.json({ items: [], cursor: 0, running: ++count === 1 }), "conv");
  assert.equal(h.feed.getSnapshot().running, null);
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().running, true);
  await h.next();
  assert.equal(h.feed.getSnapshot().running, false);
  assert.equal(h.feed.getSnapshot().live, "done");
  h.feed.stop();
});

test("final error messages preserve status in both event and activity histories", () => {
  const events = [{ type: "TEXT_MESSAGE_START", seq: 12, messageId: "m12", role: "assistant", status: "error" },
    { type: "TEXT_MESSAGE_CONTENT", seq: 12, messageId: "m12", delta: "模型暂时不可用\n请重试" },
    { type: "TEXT_MESSAGE_END", seq: 12, messageId: "m12" }];
  const streamed = events.reduce(applyEvent, []);
  assert.equal(streamed[0].isError, true);
  assert.equal(streamed[0].text, "模型暂时不可用\n请重试");
  const history = applyActivity([], { seq: 12, kind: "result", detail: streamed[0].text, is_error: true });
  assert.equal(history[0].isError, true);
  assert.equal(history[0].text, streamed[0].text);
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
  const h = feedHarness(fetcher, "conv");
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().draft.text, "正在写");
  assert.equal(h.feed.getSnapshot().rows.length, 0, "preview must not become a transcript row");

  await h.next();
  assert.equal(h.feed.getSnapshot().draft, null, "empty draft clears");
  h.feed.stop();
});

test("conversation poll without a draft field keeps draft null", async () => {
  const h = feedHarness(async () => Response.json({ items: [], cursor: 0, running: false }), "conv");
  h.feed.start(); await settle();
  assert.equal(h.feed.getSnapshot().draft, null);
  h.feed.stop();
});
