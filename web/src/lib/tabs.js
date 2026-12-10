/**
 * Which tab becomes active after `closedTabId` is removed?
 *
 * The selection must follow the close, not jump somewhere unrelated:
 *  - closing a non-active tab keeps the current selection;
 *  - closing the active tab activates the tab that takes its slot (the next
 *    one), or the previous one when the closed tab was last;
 *  - closing the only tab yields null.
 *
 * This is the pure rule behind `useTabManager().closeTab` (kept in lib/ so the
 * node test suite can pin it without a React renderer).
 */
export function nextActiveAfterClose(tabs, activeTabId, closedTabId) {
  if (activeTabId !== closedTabId) return activeTabId;
  const index = tabs.findIndex((t) => t.id === closedTabId);
  if (index < 0) return activeTabId;
  const remaining = tabs.filter((t) => t.id !== closedTabId);
  const next = remaining[Math.min(index, remaining.length - 1)];
  return next?.id ?? null;
}
