import assert from "node:assert/strict";
import test from "node:test";
import { applyActivity, createTimelineState, getActivityChanges, reduceTimeline } from "../src/lib/timeline.js";

const activity = (seq, kind, revision = 1, extra = {}) => ({ seq, kind, revision,
  ts: `2026-12-12T09:00:${String(seq).padStart(2, "0")}Z`, ...extra });
const reduce = (state, items, extra = {}) => reduceTimeline(state, { items, ...extra });
const item = (item_id, extra = {}) => ({ item_id, ...extra });
const freezeRows = state => { state.rows.forEach(Object.freeze); Object.freeze(state.rows); return state; };

test("indexed batches deduplicate seqs, sort late activities, and preserve immutable snapshots", () => {
  const initial = createTimelineState();
  const first = freezeRows(reduce(initial, [activity(4, "text", 1, { detail: "later" }), activity(2, "user", 1, { detail: "human" })]));
  const same = reduce(first, [activity(4, "text", 1, { detail: "duplicate must not overwrite" })]);
  assert.equal(same, first);
  assert.deepEqual(first.rows.map(row => row.seq), [2, 4]);
  const next = reduce(first, [activity(3, "thinking", 1, { detail: "earlier" })]);
  assert.deepEqual(next.rows.map(row => row.seq), [2, 3, 4]);
  assert.equal(next.rows[0], first.rows[0]);
  assert.equal(next.rows[2], first.rows[1]);
  assert.equal(initial.events.size, 0);
  assert.equal(first.events.size, 2);
});

test("item identity survives result-first tools and call IDs are revision scoped", () => {
  const result = activity(8, "tool_result", 1, { tool_use_id: "reused", detail: "failure", is_error: true, metadata: JSON.stringify(item("call-r1")) });
  const initial = freezeRows(reduce(createTimelineState(), [result]));
  const next = reduce(initial, [
    activity(4, "tool_use", 1, { tool_use_id: "reused", tool: "Bash", detail: "first args", metadata: item("call-r1") }),
    activity(10, "tool_use", 2, { tool_use_id: "reused", tool: "Read", detail: "other args", metadata: item("call-r2") }),
    activity(11, "tool_result", 2, { tool_use_id: "reused", detail: "success", metadata: item("call-r2") }),
  ]);
  assert.equal(next.rows.length, 2);
  assert.deepEqual(next.rows.map(row => row.key), ["i:call-r1", "i:call-r2"]);
  assert.equal(next.rows[0].seq, 4);
  assert.equal(next.rows[0].name, "Bash");
  assert.equal(next.rows[0].args, "first args");
  assert.equal(next.rows[0].status, "failed");
  assert.equal(next.rows[0].result, "failure");
  assert.equal(next.rows[0].resultSeq, 8);
  assert.equal(next.rows[1].status, "completed");
  assert.equal(initial.rows[0].name, "工具结果");
  const late = reduce(next, [activity(12, "tool_use", 1, { tool_use_id: "reused", tool: "Bash", detail: "resent use", metadata: item("call-r1") })]);
  assert.equal(late.rows, next.rows, "a late tool_use cannot revive or replace its completed result");
});

test("parallel tools pair correctly when results arrive in the opposite order", () => {
  const state = reduce(createTimelineState(), [
    activity(1, "tool_use", 3, { tool_use_id: "A", tool: "Read", detail: "a" }),
    activity(2, "tool_use", 3, { tool_use_id: "B", tool: "Read", detail: "b" }),
    activity(3, "tool_result", 3, { tool_use_id: "B", detail: "B result" }),
    activity(4, "tool_result", 3, { tool_use_id: "A", detail: "A result" }),
  ]);
  assert.deepEqual(state.rows.map(row => [row.callId, row.result]), [["A", "A result"], ["B", "B result"]]);
  assert.equal(reduce(state, [...state.events.values()]).rows, state.rows);
});

test("legacy call identity is scoped by human turns, including a late boundary", () => {
  let state = reduce(createTimelineState(), [
    activity(1, "user", undefined, { revision: undefined, detail: "one" }),
    activity(2, "tool_use", undefined, { revision: undefined, tool_use_id: "same", detail: "one" }),
    activity(3, "tool_result", undefined, { revision: undefined, tool_use_id: "same", detail: "result one" }),
    activity(5, "tool_use", undefined, { revision: undefined, tool_use_id: "same", detail: "two" }),
    activity(6, "tool_result", undefined, { revision: undefined, tool_use_id: "same", detail: "result two" }),
  ]);
  state = reduce(state, [activity(4, "user", undefined, { revision: undefined, detail: "late second human" })]);
  assert.deepEqual(state.rows.filter(row => row.type === "tool").map(row => row.result), ["result one", "result two"]);
});

test("preview commit race keeps one same-key durable row and never journals preview", () => {
  const draft = { kind: "text", text: "partial", item_id: "answer", revision: 7, version: 1, started_at: "2026-12-12T09:00:00Z" };
  const first = reduceTimeline(createTimelineState(), { draft, running: true });
  assert.equal(first.rows.length, 0);
  assert.equal(first.events.size, 0);
  assert.equal(first.projectedRows[0].key, "i:answer");
  assert.equal(first.projectedRows[0].draft, true);
  const next = reduce(first, [activity(5, "text", 7, { detail: "completed answer", metadata: JSON.stringify(item("answer")) })], { draft, running: true });
  assert.equal(next.projectedRows.length, 1);
  assert.equal(next.projectedRows[0].key, first.projectedRows[0].key);
  assert.equal(next.projectedRows[0].text, "completed answer");
  assert.equal(next.projectedRows[0].draft, undefined);
  assert.equal(next.draft, null, "an older preview in the same poll must not be shown or measured");
  assert.equal(next.rows, next.projectedRows);
  assert.equal(first.projectedRows[0].text, "partial");
});

test("preview versions are monotonic across segments and unchanged projections keep references", () => {
  const draft = { kind: "thinking", text: "thought", item_id: "think", revision: 2, version: 3 };
  const first = reduceTimeline(createTimelineState(), { draft, running: true });
  const equal = reduceTimeline(first, { draft: { ...draft }, running: true });
  assert.equal(equal, first);
  const older = reduceTimeline(first, { draft: { ...draft, text: "stale", version: 2 }, running: true });
  assert.equal(older.projectedRows, first.projectedRows);
  const conflict = reduceTimeline(first, { draft: { ...draft, text: "same version cannot rewrite" }, running: true });
  assert.equal(conflict.draft, first.draft);
  const second = reduceTimeline(first, { draft: { ...draft, kind: "text", text: "narration", item_id: "text", version: 4 }, running: true });
  assert.deepEqual(second.projectedRows.map(row => row.key), ["i:think", "i:text"]);
  const third = reduce(second, [activity(4, "thinking", 2, { metadata: item("think"), detail: "durable thought" })], { draft: { ...draft, kind: "text", text: "narration", item_id: "text", version: 4 }, running: true });
  assert.deepEqual(third.projectedRows.map(row => [row.key, !!row.draft]), [["i:think", false], ["i:text", true]]);
  const ended = reduceTimeline(third, { draft: null, running: false });
  assert.equal(ended.projectedRows.length, 1);
  assert.equal(ended.draft, null);
  assert.equal(ended.rows.length, 1);
  assert.equal(third.projectedRows.length, 2);
});

test("terminal revision suppresses late previews without controlling the server running state", () => {
  const state = reduce(createTimelineState(), [activity(10, "result", 9, { detail: "full diagnostic\nsecond line", summary: "调用失败：gateway", is_error: true,
    metadata: { status: "failed", reason: "gateway" } })], { running: true,
    draft: { kind: "text", text: "stale", item_id: "old", revision: 9, version: 10 } });
  assert.equal(state.projectedRows.length, 1);
  assert.equal(state.draft, null);
  assert.equal(state.rows[0].role, "notice");
  assert.equal(state.rows[0].text, "调用失败：gateway");
  assert.equal(state.rows[0].summary, "调用失败：gateway");
  assert.equal(state.rows[0].detail, "full diagnostic\nsecond line");
  assert.equal(state.rows[0].status, "failed");
  assert.equal(state.rows[0].terminal, true);
});

test("an older preview revision cannot move the current run backwards", () => {
  const first = reduceTimeline(createTimelineState(), { draft: { kind: "text", text: "old", item_id: "old", revision: 1, version: 8 }, running: true });
  const next = reduce(first, [activity(3, "turn_started", 2)], { draft: { kind: "text", text: "new", item_id: "new", revision: 2, version: 1 }, running: true });
  assert.deepEqual(next.projectedRows.filter(row => row.draft).map(row => row.text), ["new"]);
  const late = reduceTimeline(next, { draft: { kind: "text", text: "late", item_id: "old", revision: 1, version: 9 }, running: true });
  assert.equal(late.projectedRows, next.projectedRows);
  assert.equal(late.draft, next.draft);
});

test("steer delivery updates its bubble, even when the ack arrives before the user", () => {
  const ack = activity(9, "steer_ack", 5, { detail: JSON.stringify({ ids: [3], boundary: "tool-boundary" }) });
  const initial = reduce(createTimelineState(), [ack]);
  const next = reduce(initial, [activity(3, "user", 4, { detail: JSON.stringify({ text: "only login", insert: "steer", insert_state: "queued" }) })]);
  const user = next.rows[0];
  assert.equal(user.origin, "steer");
  assert.equal(user.insertState, "delivered");
  assert.equal(user.deliveryBoundary, "tool-boundary");
  assert.equal(user.executionRevision, 5);
  assert.equal(initial.rows.length, 1);
  assert.equal(next.rows[1].boundary, "tool-boundary");
});

test("unknown events and notifications retain text while usage and policy stay internal", () => {
  const state = reduce(createTimelineState(), [
    activity(1, "user", 1, { metadata: JSON.stringify({ origin: "delegation" }), detail: "child complete" }),
    activity(2, "user", 1, { detail: "<task-notification>legacy child result</task-notification>" }),
    activity(3, "new_backend_kind", 1, { detail: "unknown full\nbody" }),
    activity(4, "intercept_request", 1, { metadata: JSON.stringify({ pending_id: 27, tool: "Bash", input: { command: "id" } }) }),
    activity(5, "permission_decision", 1, { metadata: { pending_id: 27, decision: "allow" } }),
    activity(6, "usage", 1, { detail: "usage" }),
  ]);
  assert.deepEqual(state.rows.map(row => row.type), ["notification", "notification", "event", "approval"]);
  assert.equal(state.rows[0].text, "child complete");
  assert.equal(state.rows[0].seq, 1);
  assert.equal(state.rows[2].kind, "new_backend_kind");
  assert.equal(state.rows[2].text, "unknown full\nbody");
  assert.equal(state.rows[3].pendingId, 27);
  assert.match(state.rows[3].input, /id/);
  assert.equal(state.rows[3].decided, false, "allow policy is not approval");
  assert.equal(state.usage.size, 1);
  assert.equal(state.permissionDecisions.size, 1);
  const internal = reduce(state, [activity(7, "usage", 1)]);
  assert.equal(internal.rows, state.rows);
  assert.equal(internal.projectedRows, state.projectedRows);
});

test("delta belongs only to the changed projection and identifies its turn inputs", () => {
  const state = reduce(createTimelineState(), [activity(1, "user", 1, { detail: "human" })]);
  const delta = getActivityChanges(state.projectedRows);
  assert.equal(delta.changes[0].after, state.rows[0]);
  const next = reduceTimeline(state, { draft: { kind: "text", text: "preview", item_id: "p", revision: 1, version: 1 }, running: true });
  const change = getActivityChanges(next.projectedRows);
  assert.equal(change.lineage, delta.lineage);
  assert.equal(change.previousVersion, delta.version);
  assert.equal(change.changes[0].after.key, "i:p");
  assert.equal(getActivityChanges(state.projectedRows), delta);
});

test("preview anchoring preserves thinking/text/tool alternation until each segment commits", () => {
  const draft = { kind: "thinking", text: "thought preview", item_id: "t", revision: 1, version: 1, started_at: "2026-12-12T09:00:01Z" };
  const first = reduce(createTimelineState(), [activity(1, "turn_started", 1)], { draft, running: true });
  const next = reduce(first, [
    activity(2, "tool_use", 1, { tool: "Read", tool_use_id: "call", detail: "file" }),
    activity(3, "text", 1, { metadata: item("n"), detail: "narration" }),
  ], { draft: { kind: "text", text: "answer preview", item_id: "a", revision: 1, version: 2 }, running: true });
  assert.deepEqual(next.projectedRows.map(row => row.key), ["a1", "i:t", "a2", "i:n", "i:a"]);
  assert.equal(next.rows.length, 3);
});

test("terminal-only reduction clears unkeyed legacy draft and late item status cannot restart it", () => {
  const first = reduceTimeline(createTimelineState(), { draft: { kind: "text", text: "legacy" }, running: true });
  const terminal = reduce(first, [{ seq: 1, kind: "result", detail: "done" }]);
  assert.equal(terminal.draft, null);
  assert.equal(terminal.projectedRows.length, 1);
  const itemState = reduce(createTimelineState(), [activity(2, "text", 1, { detail: "done", metadata: item("stable", { status: "completed" }) })]);
  const late = reduce(itemState, [activity(3, "text", 1, { detail: "late running resend", metadata: item("stable", { status: "running" }) })]);
  assert.equal(late.rows, itemState.rows);
});

test("applyActivity compatibility deduplicates hidden events and keeps empty arrays stable", () => {
  const rows = [];
  assert.equal(applyActivity(rows, activity(1, "usage")), rows);
  assert.equal(applyActivity(rows, activity(1, "usage")), rows);
  const next = applyActivity(rows, activity(2, "user", 1, { detail: "body" }));
  assert.equal(next.length, 1);
  assert.equal(applyActivity(next, activity(2, "user", 1)), next);
});
