import test from "node:test";
import assert from "node:assert/strict";
import {
  buildTranscript,
  formatDuration,
  formatProcessStats,
  groupToolRuns,
  summarizeRows,
} from "../src/lib/process.js";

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

test("process rows after a mid-turn assistant body stay folded in the worklog", () => {
  const turns = buildTranscript([
    user("u1", "开始", 0),
    thinking("t1", "计划", 1),
    assistant("body", "我先看一下", 2),
    tool("b1", "Bash", "one", 3),
    tool("b2", "Bash", "two", 4),
    thinking("t2", "继续", 5),
  ], { running: true });
  const [turn] = turns;

  // The body is followed by more work, so it is narration, not the final
  // answer: nothing may leak into the raw tail.
  assert.equal(turn.work.type, "turnwork");
  assert.equal(turn.tail.length, 0);
  assert.equal(turn.work.blocks.some((block) => block.key === "body"), true);

  // The same-name Bash runs collapse, then the following thinking row joins the
  // same process group. The group is the last block, so it stays marked running.
  const groups = processGroups(turn);
  assert.equal(groups.length, 1);
  assert.equal(groups[0].items.length, 2);
  assert.equal(groups[0].items[0].items.length, 2);
  assert.equal(groups[0].running, true);
});

test("a final assistant text after process rows stays outside the worklog", () => {
  const turns = buildTranscript([
    user("u1", "开始", 0),
    thinking("t1", "计划", 1),
    assistant("mid", "我先看一下", 2),
    tool("b1", "Bash", "ls", 3),
    assistant("final", "完成", 4),
  ]);
  const [turn] = turns;
  assert.equal(turn.tail.length, 1);
  assert.equal(turn.tail[0].key, "final");
  assert.equal(turn.work.blocks.some((block) => block.key === "mid"), true);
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
