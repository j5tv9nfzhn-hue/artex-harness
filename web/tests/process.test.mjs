import test from "node:test";
import assert from "node:assert/strict";
import {
  buildTranscript,
  createTranscriptProjector,
  formatDuration,
  formatProcessStats,
  groupToolRuns,
  summarizeRows,
} from "../src/lib/process.js";
import { createTimelineState, reduceTimeline } from "../src/lib/timeline.js";

const TS = (second) => `2026-12-11T09:00:${String(second).padStart(2, "0")}Z`;
const user = (key, text, second = 0) => ({ type: "msg", key, role: "user", text, ts: TS(second) });
const assistant = (key, text, second = 0) => ({ type: "msg", key, role: "assistant", text, ts: TS(second) });
const thinking = (key, text, second = 0) => ({ type: "msg", key, role: "thinking", text, ts: TS(second) });
const tool = (key, name, args = "", second = 0, done = true, isError = false) => ({
  type: "tool", key, name, args, done, isError, ts: TS(second),
});

function processGroups(turn) {
  return (turn.work?.blocks || turn.blocks || []).filter((block) => block.type === "process");
}

test("consecutive thinking and tool rows become one collapsed process group", () => {
  const rows = [
    user("u1", "找到注入点", 0),
    thinking("t1", "先看搜索参数", 1),
    tool("r1", "Read", "src/search.js", 2),
    thinking("t2", "再看排序参数", 3),
    tool("b1", "Bash", "curl '/search?sort=id'", 4),
    assistant("a1", "已确认", 5),
  ];
  const turns = buildTranscript(rows);
  assert.equal(turns.length, 1);
  const [turn] = turns;
  assert.equal(turn.type, "turnlog");
  assert.equal(turn.header.key, "u1");
  assert.equal(turn.work.type, "turnwork");
  assert.equal(turn.tail.length, 1);
  assert.equal(turn.tail[0].key, "a1");

  const groups = processGroups(turn);
  assert.equal(groups.length, 1);
  assert.equal(groups[0].items.length, 4);
  assert.equal(groups[0].stats.steps, 4);
  assert.equal(groups[0].stats.thinking, 2);
  assert.equal(groups[0].stats.explore, 1);
  assert.equal(groups[0].stats.run, 1);
  assert.equal(groups[0].running, false);
  assert.equal(turn.work.running, false);
});

test("a single process row is not wrapped in a process group", () => {
  const turns = buildTranscript([
    user("u1", "看一下", 0),
    thinking("t1", "只有一个思考", 1),
    assistant("a1", "好", 2),
  ]);
  const blocks = turns[0].work.blocks;
  assert.equal(blocks.length, 1);
  assert.equal(blocks[0].type, "msg");
  assert.equal(blocks[0].key, "t1");
});

test("the last assistant text stays outside the worklog; earlier narration folds inside", () => {
  const turns = buildTranscript([
    user("u1", "开始", 0),
    thinking("t1", "计划", 1),
    assistant("mid", "我先看一下", 2),
    tool("b1", "Bash", "ls", 3),
    assistant("final", "完成", 4),
  ]);
  const [turn] = turns;
  assert.equal(turn.work.blocks.some((block) => block.key === "mid"), true);
  assert.deepEqual(turn.tail.map((row) => row.key), ["final"]);
});

test("an approval card prevents folding that turn", () => {
  const turns = buildTranscript([
    user("u1", "跑一下", 0),
    tool("b1", "Bash", "id", 1),
    { type: "approval", key: "p1", pendingId: "1", tool: "Bash", input: "{}", decided: false, ts: TS(2) },
    assistant("a1", "等待审批", 3),
  ]);
  const [turn] = turns;
  assert.equal(turn.work, null);
  assert.equal(turn.blocks.some((block) => block.type === "approval"), true);
  assert.equal(turn.blocks.some((block) => block.type === "process"), false);
});

test("running marks only the last turn and its tail process group", () => {
  const rows = [
    user("u1", "第一轮", 0),
    thinking("t1", "思考", 1),
    tool("b1", "Bash", "one", 2),
    assistant("a1", "第一轮完成", 3),
    user("u2", "第二轮", 4),
    thinking("t2", "继续", 5),
    tool("b2", "Bash", "two", 6),
  ];
  const turns = buildTranscript(rows, { running: true });
  assert.equal(turns[0].running, false);
  assert.equal(turns[1].running, true);
  assert.equal(turns[0].work.running, false);
  assert.equal(turns[1].work.running, true);
  assert.equal(processGroups(turns[1])[0].running, true);
});

test("the worklog duration uses the tool result completion time", () => {
  const turns = buildTranscript([
    user("u1", "跑一下", 0),
    thinking("t1", "先跑命令", 1),
    { ...tool("b1", "Bash", "sleep 3", 2, true), endTs: TS(5) },
    assistant("a1", "完成", 6),
  ]);
  assert.equal(turns[0].work.startedAt, Date.parse(TS(0)));
  assert.equal(turns[0].work.endedAt, Date.parse(TS(6)));
});

test("a turn without a final assistant text still has a worklog", () => {
  const turns = buildTranscript([
    user("u1", "被中断", 0),
    thinking("t1", "思考", 1),
    tool("b1", "Bash", "sleep 10", 2),
  ]);
  assert.equal(turns[0].work.type, "turnwork");
  assert.equal(turns[0].tail.length, 0);
});

test("same-name tool calls collapse before process grouping", () => {
  const grouped = groupToolRuns([
    tool("b1", "Bash", "one", 1),
    tool("b2", "Bash", "two", 2),
    tool("r1", "Read", "a", 3),
  ]);
  assert.equal(grouped.length, 2);
  assert.equal(grouped[0].type, "toolgroup");
  assert.equal(grouped[0].name, "Bash");
  assert.equal(grouped[0].items.length, 2);
  assert.equal(grouped[1].name, "Read");
});

test("statistics keep categories, failures and completed tense", () => {
  const stats = summarizeRows([
    thinking("t1", "x"),
    tool("r1", "Read", "a"),
    tool("b1", "Bash", "x", 0, true, true),
    tool("w1", "Write", "a"),
    tool("x1", "Agent", "do it"),
  ]);
  assert.deepEqual(
    { steps: stats.steps, thinking: stats.thinking, explore: stats.explore, run: stats.run, change: stats.change, tool: stats.tool, failed: stats.failed },
    { steps: 5, thinking: 1, explore: 1, run: 1, change: 1, tool: 1, failed: 1 },
  );
  assert.equal(formatProcessStats(stats), "思考 1 · 查阅 1 · 执行 1 · 修改 1 · 工具 1 · 失败 1");
  assert.equal(formatProcessStats(stats, true), "已思考 1 · 已查阅 1 · 已执行 1 · 已修改 1 · 已调用 1 · 失败 1");
  assert.equal(formatDuration(65000), "1 分 5 秒");
});

const event = (seq, kind, revision, extra = {}) => ({ seq, kind, revision, ts: TS(seq), ...extra });
const start = (seq, revision, ids = [], origin = "human") => event(seq, "turn_started", revision, { metadata: { source_activity_ids: ids, origin } });
function leaves(value) {
  if (!value) return [];
  if (Array.isArray(value)) return value.flatMap(leaves);
  if (value.type === "turnlog") return [...leaves(value.header), ...leaves(value.work), ...leaves(value.blocks), ...leaves(value.tail)];
  if (value.type === "turnwork") return leaves(value.blocks);
  if (value.type === "process" || value.type === "toolgroup") return leaves(value.items);
  return [value];
}
function shaped(events, options) {
  return buildTranscript(reduceTimeline(createTimelineState(), { items: events }).projectedRows, options);
}

test("only successful same-name tools aggregate; active, pending and failed calls stay visible", () => {
  const rows = [
    tool("a", "Bash"), tool("b", "Bash"),
    tool("running", "Bash", "running", 1, false),
    { ...tool("failed", "Bash", "failed", 2, true, true), status: "failed" },
    { ...tool("denied", "Bash"), status: "denied" },
    { ...tool("pending", "Bash", "pending", 3, false), status: "pending" },
    { ...tool("other-rev", "Bash"), revision: 2 },
  ];
  const grouped = groupToolRuns(rows);
  assert.equal(grouped[0].type, "toolgroup");
  assert.deepEqual(grouped[0].items.map(row => row.key), ["a", "b"]);
  assert.deepEqual(grouped.slice(1).map(row => row.key), ["running", "failed", "denied", "pending", "other-rev"]);
  const [turn] = buildTranscript([user("u", "run"), thinking("t", "plan"), ...rows, assistant("answer", "done")]);
  assert.equal(turn.work, null, "a worklog ancestor must not hide a failed or active tool");
  for (const key of ["running", "failed", "denied", "pending"]) assert.ok(turn.blocks.some(row => row.key === key));
});

test("tool aggregation and process shaping never mutate caller-owned groups", () => {
  const group = Object.freeze({ type: "toolgroup", key: "g", name: "Bash", items: Object.freeze([tool("one", "Bash"), tool("two", "Bash")]) });
  const result = groupToolRuns([group, tool("three", "Bash")]);
  assert.equal(group.items.length, 2);
  assert.equal(result[0].items.length, 3);
});

test("explicit starts associate source user, midturn steer and delegation without false turns", () => {
  const turns = shaped([
    event(1, "user", undefined, { detail: "run" }), start(2, 10, [1]),
    event(3, "thinking", 10, { detail: "plan" }),
    event(4, "user", 10, { detail: JSON.stringify({ text: "only login", insert: "steer", insert_state: "queued" }) }),
    event(5, "user", 10, { metadata: { origin: "delegation" }, detail: "child complete" }),
    event(6, "steer_ack", 10, { detail: JSON.stringify({ ids: [4], boundary: "tool-boundary" }) }),
    event(7, "tool_use", 10, { tool_use_id: "read", tool: "Read", detail: "login.js" }),
    event(8, "tool_result", 10, { tool_use_id: "read", detail: "source" }),
    event(9, "result", 10, { detail: "final" }),
  ]);
  assert.equal(turns.length, 1);
  assert.equal(turns[0].revision, 10);
  assert.equal(turns[0].header.seq, 1);
  assert.equal(turns[0].boundaries[0].kind, "turn_started");
  const content = leaves(turns);
  assert.deepEqual(content.map(row => row.seq), [1, 3, 4, 5, 6, 7, 9]);
  assert.equal(content.find(row => row.seq === 4).insertState, "delivered");
  assert.equal(content.find(row => row.seq === 5).type, "notification");
  assert.equal(turns[0].work.stats.steps, 2, "start/ack/notification/user are not steps");
  assert.equal(turns[0].tail.at(-1).text, "final");
});

test("queued interrupt belongs to its new execution but cannot steal the aborted run's tail", () => {
  const turns = shaped([
    event(1, "user", undefined, { detail: "first" }), start(2, 1, [1]),
    event(3, "thinking", 1, { detail: "old thought" }),
    event(4, "user", 1, { detail: JSON.stringify({ text: "interrupt now", insert: "interrupt", insert_state: "queued" }) }),
    event(5, "result", 1, { summary: "用户暂停了对话", detail: "aborted details", metadata: { status: "cancelled", reason: "interrupt" } }),
    start(6, 2, [4], "steer"),
    event(7, "steer_ack", 2, { detail: JSON.stringify({ ids: [4], boundary: "new-turn" }) }),
    event(8, "result", 2, { detail: "new answer" }),
  ]);
  assert.equal(turns.length, 2);
  assert.equal(turns[0].header.seq, 1);
  assert.equal(turns[1].header.seq, 4);
  assert.deepEqual(leaves(turns[0]).map(row => row.seq), [1, 3, 5]);
  assert.deepEqual(leaves(turns[1]).map(row => row.seq), [4, 7, 8]);
  assert.equal(turns[0].work, null, "cancellation diagnostic remains visible");
});

test("a new-turn steer ack supports legacy history without a turn_started event", () => {
  const turns = shaped([
    event(1, "user", undefined, { detail: "old" }),
    event(2, "text", undefined, { detail: "old answer" }),
    event(3, "user", undefined, { detail: JSON.stringify({ text: "queued", insert: "steer" }) }),
    event(4, "steer_ack", undefined, { detail: JSON.stringify({ ids: [3], boundary: "new-turn" }) }),
    event(5, "text", undefined, { detail: "next answer" }),
  ]);
  assert.equal(turns.length, 2);
  assert.equal(turns[1].header.seq, 3);
  assert.deepEqual(leaves(turns[0]).map(row => row.seq), [1, 2]);
  assert.deepEqual(leaves(turns[1]).map(row => row.seq), [3, 4, 5]);
});

test("legacy XML notifications and in-turn steer are not human boundaries", () => {
  const rows = [user("u", "human"), thinking("t", "plan"),
    user("xml", "<task-notification>finished</task-notification>"),
    { ...user("s", "steer"), insert: "steer" }, assistant("a", "answer")];
  const turns = buildTranscript(rows);
  assert.equal(turns.length, 1);
  assert.deepEqual(leaves(turns).map(row => row.key), rows.map(row => row.key));
});

test("revision-only data can attach an unversioned human and isolate later execution rows", () => {
  const turns = shaped([
    event(1, "user", undefined, { detail: "one" }), event(2, "text", 1, { detail: "one answer" }),
    event(3, "user", undefined, { detail: "two" }), event(4, "text", 2, { detail: "two answer" }),
    event(5, "tool_result", 1, { tool_use_id: "late", detail: "late old result" }),
  ]);
  assert.equal(turns.length, 2);
  assert.deepEqual(leaves(turns[0]).map(row => row.seq), [1, 2, 5]);
  assert.deepEqual(leaves(turns[1]).map(row => row.seq), [3, 4]);
});

test("a delegation-triggered execution gets its own revision without inventing a human header", () => {
  const turns = shaped([
    event(1, "user", undefined, { detail: "human" }), start(2, 1, [1]), event(3, "result", 1, { detail: "first answer" }),
    event(4, "user", 1, { metadata: { origin: "delegation" }, detail: "child completion" }),
    start(5, 2, [4], "delegation"), event(6, "result", 2, { detail: "follow-up" }),
  ]);
  assert.equal(turns.length, 2);
  assert.equal(turns[1].header, null);
  assert.equal(turns[1].origin, "delegation");
  assert.deepEqual(leaves(turns[1]).map(row => row.seq), [4, 6]);
});

test("running narration and thinking/text previews live inside their actual execution", () => {
  const state = reduceTimeline(createTimelineState(), { items: [
    event(1, "user", undefined, { detail: "first" }), start(2, 1, [1]),
    event(3, "thinking", 1, { detail: "plan" }), event(4, "text", 1, { detail: "narration" }),
    event(5, "user", 2, { detail: "queued next human" }),
  ], running: true, draft: { kind: "thinking", text: "line one\nlatest thought", item_id: "preview", revision: 1, version: 1, started_at: TS(4) } });
  const turns = buildTranscript(state.projectedRows, { running: true });
  assert.equal(turns.length, 2);
  assert.equal(turns[0].running, true);
  assert.equal(turns[1].running, false);
  assert.ok(leaves(turns[0]).some(row => row.key === "i:preview"));
  assert.ok(leaves(turns[0].work).some(row => row.text === "narration"));
  assert.equal(turns[0].tail.length, 0);
  assert.equal(turns[1].header.seq, 5);
});

test("unknown events and detailed terminal notices survive shaping with no extra steps", () => {
  const turns = shaped([
    event(1, "user", undefined, { detail: "human" }), start(2, 1, [1]),
    event(3, "thinking", 1, { detail: "plan" }),
    event(4, "future", 1, { detail: "future full body" }),
    event(5, "result", 1, { summary: "调用失败", detail: "full\nsecond diagnostic", is_error: true, metadata: { status: "failed" } }),
  ]);
  assert.equal(turns[0].work, null);
  assert.equal(leaves(turns).find(row => row.seq === 4).kind, "future");
  assert.equal(leaves(turns).at(-1).detail, "full\nsecond diagnostic");
  assert.equal(summarizeRows([turns[0].boundaries[0]]).steps, 0);
});

test("preview projection reuses completed turns without regrouping their historical tools", () => {
  const events = [];
  let seq = 0;
  for (let revision = 1; revision <= 100; revision++) {
    const human = ++seq;
    events.push(event(human, "user", undefined, { detail: "human" }), start(++seq, revision, [human]),
      event(++seq, "tool_use", revision, { tool: "Read", tool_use_id: `c${revision}`, detail: "file" }),
      event(++seq, "tool_result", revision, { tool_use_id: `c${revision}`, detail: "contents" }),
      event(++seq, "result", revision, { detail: "done" }));
  }
  const human = ++seq;
  events.push(event(human, "user", undefined, { detail: "active" }), start(++seq, 101, [human]));
  let state = reduceTimeline(createTimelineState(), { items: events });
  let reads = 0;
  for (const row of state.rows) if (row.type === "tool") {
    const name = row.name;
    Object.defineProperty(row, "name", { enumerable: true, get() { reads++; return name; } });
  }
  const project = createTranscriptProjector();
  const first = project(state.projectedRows, { running: true });
  reads = 0;
  for (let version = 1; version <= 3; version++) {
    state = reduceTimeline(state, { draft: { kind: "thinking", text: `preview ${version}`, revision: 101, item_id: "live", version }, running: true });
    const next = project(state.projectedRows, { running: true });
    for (let i = 0; i < 100; i++) assert.equal(next[i], first[i]);
  }
  assert.equal(reads, 0, "a preview must not revisit tool grouping/statistics of completed turns");
});

test("cached projector preserves historical turn identity across preview, commit, and reset", () => {
  const project = createTranscriptProjector();
  let state = reduceTimeline(createTimelineState(), { items: [
    event(1, "user", undefined, { detail: "one" }), start(2, 1, [1]), event(3, "thinking", 1, { detail: "one thought" }), event(4, "result", 1, { detail: "one answer" }),
    event(5, "user", undefined, { detail: "two" }), start(6, 2, [5]), event(7, "thinking", 2, { detail: "two thought" }),
  ] });
  const first = project(state.projectedRows, { running: true });
  assert.equal(project(state.projectedRows, { running: true }), first);
  state = reduceTimeline(state, { draft: { kind: "thinking", text: "new thought", revision: 2, item_id: "p", version: 1 }, running: true });
  const second = project(state.projectedRows, { running: true });
  assert.equal(second[0], first[0]);
  assert.notEqual(second[1], first[1]);
  assert.deepEqual(second, buildTranscript(state.projectedRows, { running: true }));
  const old = second;
  state = reduceTimeline(state, { draft: { kind: "thinking", text: "newer thought", revision: 2, item_id: "p", version: 2 }, running: true });
  const third = project(state.projectedRows, { running: true });
  assert.equal(third[0], old[0]);
  assert.deepEqual(third, buildTranscript(state.projectedRows, { running: true }));
  state = reduceTimeline(state, { items: [event(8, "thinking", 2, { detail: "durable thought", metadata: { item_id: "p" } }), event(9, "result", 2, { detail: "done" })], draft: null, running: false });
  const final = project(state.projectedRows);
  assert.equal(final[0], first[0]);
  assert.deepEqual(final, buildTranscript(state.projectedRows));
  const reset = createTimelineState();
  assert.deepEqual(project(reset.projectedRows), []);
  project.reset();
  assert.deepEqual(project([], { running: false }), []);
});
