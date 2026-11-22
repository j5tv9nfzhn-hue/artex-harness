import assert from "node:assert/strict";
import test from "node:test";
import { conversationGroups, updateConversations, updateConversationTabs } from "../src/lib/conversations.js";

test("conversation groups sort pinned first and hide archived without mutating source", () => {
  const conversations = [
    { id: 1, title: "new", updated_at: "2026-11-21T12:00:00Z" },
    { id: 2, title: "pinned", pinned: true, pinned_at: "2026-11-20T12:00:00Z" },
    { id: 3, title: "archived", archived: true, pinned: true },
    { id: 4, title: "old", updated_at: "2026-11-20T12:00:00Z" },
  ];
  const normal = conversationGroups(conversations);
  assert.deepEqual(normal.visible.map(c => c.id), [2, 1, 4]);
  assert.equal(normal.archivedCount, 1);
  assert.deepEqual(normal.archived, []);
  assert.deepEqual(conversationGroups(conversations, true).archived.map(c => c.id), [3]);
  assert.deepEqual(conversations.map(c => c.id), [1, 2, 3, 4]);
});

test("rename updates only conversation tabs, even when task IDs match", () => {
  const tabs = [{ type: "task", id: "1", title: "task" }, { type: "conv", id: "1", title: "old" }];
  const renamed = updateConversationTabs(tabs, { id: 1, title: "renamed" });
  assert.equal(renamed[0].title, "task");
  assert.equal(renamed[1].title, "renamed");
  assert.equal(tabs[1].title, "old");
});

test("delete or archive closes only the matching conversation tab", () => {
  const tabs = [{ type: "task", id: "1" }, { type: "conv", id: "1" }, { type: "conv", id: "2" }];
  for (const [conversation, removed] of [[{ id: 1 }, true], [{ id: "1", archived: true }, false]]) {
    assert.deepEqual(updateConversationTabs(tabs, conversation, removed), [tabs[0], tabs[2]]);
  }
});

test("metadata patches preserve runtime flags, fork inserts once and delete removes only target", () => {
  const source = [{ id: "1", title: "source", running: true }, { id: 2, title: "other" }];
  const changed = updateConversations(source, { id: 1, title: "renamed", pinned: true });
  assert.equal(changed.length, 2);
  assert.equal(changed[0].running, true);
  const branched = updateConversations(changed, { id: 3, title: "branch", parent_id: 1 });
  assert.equal(updateConversations(branched, { id: 3, title: "branch" }).length, 3);
  assert.deepEqual(updateConversations(branched, { id: 1 }, true).map(c => c.id), [3, 2]);
});
