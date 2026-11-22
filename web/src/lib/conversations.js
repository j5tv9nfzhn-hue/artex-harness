const stamp = value => { const time = Date.parse(value || ""); return Number.isFinite(time) ? time : 0; };

export function conversationGroups(conversations, showArchived = false) {
  const compare = (a, b) => Number(!!b.pinned) - Number(!!a.pinned)
    || (a.pinned && b.pinned ? stamp(b.pinned_at) - stamp(a.pinned_at) : 0)
    || stamp(b.updated_at || b.created_at) - stamp(a.updated_at || a.created_at)
    || Number(b.id) - Number(a.id);
  const visible = conversations.filter(c => !c.archived).sort(compare);
  const archived = conversations.filter(c => c.archived).sort(compare);
  return { visible, archived: showArchived ? archived : [], archivedCount: archived.length };
}

/** A conversation mutation must never change a task tab with the same numeric id. */
export function updateConversationTabs(tabs, conversation, removed = false) {
  return tabs.flatMap(tab => {
    if (tab.type !== "conv" || String(tab.id) !== String(conversation.id)) return [tab];
    if (removed || conversation.archived) return [];
    return [{ ...tab, title: conversation.title || tab.title }];
  });
}

export function updateConversations(conversations, conversation, removed = false) {
  const remaining = conversations.filter(c => String(c.id) !== String(conversation.id));
  return removed ? remaining : [{ ...conversations.find(c => String(c.id) === String(conversation.id)), ...conversation }, ...remaining];
}
