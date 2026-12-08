import assert from "node:assert/strict";
import test from "node:test";
import { summarizeTodos } from "../src/lib/todos.js";

test("summarizeTodos counts done and finds current step", () => {
  const s = summarizeTodos([
    { content: "侦察入口", status: "completed" },
    { content: "验证登录", status: "in_progress" },
    { content: "写报告", status: "pending" },
  ]);
  assert.equal(s.total, 3);
  assert.equal(s.done, 1);
  assert.equal(s.current.content, "验证登录");
});

test("summarizeTodos tolerates empty and malformed input", () => {
  assert.deepEqual(summarizeTodos(null), { total: 0, done: 0, current: null });
  assert.deepEqual(summarizeTodos(undefined), { total: 0, done: 0, current: null });
  assert.deepEqual(summarizeTodos({}), { total: 0, done: 0, current: null });
  const s = summarizeTodos([null, { content: 42 }, { content: "x", status: "weird" }]);
  assert.equal(s.total, 3);
  assert.equal(s.done, 0);
  assert.equal(s.current, null);
});
