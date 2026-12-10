import assert from "node:assert/strict";
import test from "node:test";
import { conversationProfileId, defaultProfileId, effortValidForProfile, firstNewDefaultId, normalizeMaxTokens, profileList, reasoningOptionsForProfile, taskModelChange, taskProfileId } from "../src/lib/models.js";

const profiles = [{ id: "1", is_default: true }, { id: "2" }, { id: 3 }];

test("task active model wins over global default and chain order after refresh", () => {
  const task = { active_llm_profile_id: "3", llm_profile_ids: [2, 3] };
  assert.equal(taskProfileId(task, profiles), "3");
  assert.equal(taskProfileId({ ...task, active_llm_profile_id: 2 }, profiles), "2");
  assert.equal(taskProfileId(task, profiles.map(p => ({ ...p, is_default: p.id === "2" }))), "3");
});

test("missing active model uses the first valid task fallback, never an unrelated default", () => {
  assert.equal(taskProfileId({ active_llm_profile_id: 99, llm_profile_ids: [99, "3", 2] }, profiles), "3");
  assert.equal(taskProfileId({ llm_profile_ids: [99] }, profiles), "");
  assert.equal(taskProfileId({ active_llm_profile_id: 99 }, profiles), "");
  assert.equal(taskProfileId({ llm_failover_state: "chain_exhausted", llm_profile_ids: [2, 3] }, profiles), "");
});

test("unbound tasks follow the refreshed default without inventing a default", () => {
  assert.equal(taskProfileId({}, profiles), "1");
  const changed = profiles.map(p => ({ ...p, is_default: p.id === 3 }));
  assert.equal(taskProfileId({}, changed), "3");
  assert.equal(defaultProfileId([{ id: 2 }]), "");
  assert.equal(taskProfileId({}, [{ id: 2 }]), "");
});

test("a conversation owns its model and falls back only when the pin is stale", () => {
  assert.equal(conversationProfileId({ llm_profile_id: 3 }, profiles), "3");
  assert.equal(conversationProfileId({ llm_profile_id: "2" }, profiles), "2");
  assert.equal(conversationProfileId({ llm_profile_id: 99 }, profiles), "1");
  assert.equal(conversationProfileId({}, profiles), "1");
  assert.equal(conversationProfileId({ llm_profile_id: 2 }, [{ id: 9 }]), "");
});

test("model switch sends numeric chain and active id while preserving valid fallback order", () => {
  const task = { llm_profile_ids: ["2", 99, 2, 3] };
  assert.deepEqual(taskModelChange(task, profiles, "3"), { llm_profile_ids: [2, 3], active_llm_profile_id: 3 });
  assert.deepEqual(taskModelChange(task, profiles, "1"), { llm_profile_ids: [2, 3, 1], active_llm_profile_id: 1 });
  assert.deepEqual(task.llm_profile_ids, ["2", 99, 2, 3]);
  assert.deepEqual(taskModelChange({}, profiles, "2"), { llm_profile_ids: [2], active_llm_profile_id: 2 });
  for (const id of ["", "99", "2.5", "invalid"]) assert.throws(() => taskModelChange(task, profiles, id));
});

test("first setup activates the first newly created profile and keeps an existing default", () => {
  assert.equal(firstNewDefaultId([{ id: 10 }], ["21", 22]), 21);
  assert.equal(firstNewDefaultId([], [null, "21", 22]), 21);
  assert.equal(firstNewDefaultId(profiles, [21, 22]), null);
  assert.equal(firstNewDefaultId([], []), null);
});

test("model list accepts supported response shapes and rejects malformed data for retry", () => {
  assert.equal(profileList(profiles), profiles);
  assert.equal(profileList({ profiles }), profiles);
  assert.equal(profileList({ items: profiles }), profiles);
  for (const data of [null, {}, { profiles: "bad" }]) assert.throws(() => profileList(data));
});

test("reasoning options follow the selected model's catalog, never a hardcoded ladder", () => {
  assert.deepEqual(reasoningOptionsForProfile({ reasoning_efforts: ["low", "medium", "high", "max"] }), ["low", "medium", "high", "max"]);
  assert.deepEqual(reasoningOptionsForProfile({ reasoning_efforts: ["minimal", "low", "medium", "high"] }), ["minimal", "low", "medium", "high"]);
  // Unknown model: only its single configured effort (if any) — no invented ladder.
  assert.deepEqual(reasoningOptionsForProfile({ reasoning_effort: "high" }), ["high"]);
  assert.deepEqual(reasoningOptionsForProfile({}), []);
  assert.deepEqual(reasoningOptionsForProfile(null), []);
  // A stale effort from another model is invalid for the new one; inherit always valid.
  assert.equal(effortValidForProfile("high", { reasoning_efforts: ["low"] }), false);
  assert.equal(effortValidForProfile("low", { reasoning_efforts: ["low"] }), true);
  assert.equal(effortValidForProfile("", { reasoning_efforts: ["low"] }), true);
});

test("max output tokens: blank means no forced cap, negatives clamp, fractions truncate", () => {
  // 空/非法输入 = 不限制（0）：请求不携带上限参数，由供应商默认值决定。
  for (const blank of ["", "  ", null, undefined, "abc", NaN, Infinity]) assert.equal(normalizeMaxTokens(blank), 0);
  assert.equal(normalizeMaxTokens("8192"), 8192);
  assert.equal(normalizeMaxTokens(8192), 8192);
  assert.equal(normalizeMaxTokens("2048.9"), 2048);
  assert.equal(normalizeMaxTokens(-5), 0);
  assert.equal(normalizeMaxTokens("-2048"), 0);
  assert.equal(normalizeMaxTokens(0), 0);
});
