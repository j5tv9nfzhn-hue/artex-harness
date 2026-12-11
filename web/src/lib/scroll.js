/**
 * Bottom-follow state machine for the transcript scroller (pure functions).
 *
 * `following` is the operator's scroll right, not a geometric snapshot:
 * programmatic scrolling, virtualizer measurement and collapse animations must
 * not re-arm it. Only real user input changes it; a scroll that lands at the
 * bottom re-arms it, a scroll that stays above does not.
 */

export const BOTTOM_EPSILON_PX = 24;
export const UNOBSERVED_SCROLL_EPSILON_PX = 2;
export const USER_INTENT_TTL_MS = 1200;

export function scrollMetrics(el) {
  return {
    scrollTop: el?.scrollTop ?? 0,
    clientHeight: el?.clientHeight ?? 0,
    scrollHeight: el?.scrollHeight ?? 0,
  };
}

export function distanceToBottom(metrics) {
  return Math.max(0, metrics.scrollHeight - metrics.clientHeight - metrics.scrollTop);
}

export function isAtBottom(metrics, epsilon = BOTTOM_EPSILON_PX) {
  return distanceToBottom(metrics) <= epsilon;
}

/** wheel deltaY and scrollTop share a direction. */
export function wheelIntent(deltaY) {
  if (deltaY < 0) return "away";
  if (deltaY > 0) return "toward";
  return "none";
}

/** touch: finger moving down reveals earlier content. */
export function touchIntent(previousY, nextY) {
  if (nextY > previousY) return "away";
  if (nextY < previousY) return "toward";
  return "none";
}

/**
 * Decide whether the next content commit should pin to the bottom.
 *
 * - an explicit upward wheel/touch detaches immediately, before the scroll event
 *   for that gesture has been dispatched;
 * - a content commit with no user input preserves the current right (this is
 *   what stops a stale `following=true` from yanking the reader back down);
 * - a downward user input only re-arms at the bottom;
 * - an unobserved upward jump (scrollTop fell without a scroll event) detaches.
 */
export function reconcileFollowing({
  following,
  metrics,
  lastObservedScrollTop,
  intent,
  now,
  widthChanging = false,
  restoring = false,
  epsilon = BOTTOM_EPSILON_PX,
  scrollEpsilon = UNOBSERVED_SCROLL_EPSILON_PX,
}) {
  if (widthChanging || restoring) return following;
  const kind = intent && intent.until > now ? intent.kind : "none";
  if (kind === "away") return false;
  if (kind === "none") return following;
  if (isAtBottom(metrics, epsilon)) return true;
  if (metrics.scrollTop < lastObservedScrollTop - scrollEpsilon) return false;
  return following;
}

/* Renderer-local reading positions. They deliberately do not leave the page
 * (no localStorage) and are bounded so a long-lived tab cannot grow forever. */
const MEMORY_LIMIT = 80;
const scrollMemory = new Map();

export function readScrollMemory(key) {
  if (!key) return null;
  return scrollMemory.get(key) || null;
}

/* A zero offset is only a reading position when the operator actually reached
 * the top; the same value also appears before the first bottom pin and while a
 * shrinking transcript clamps the offset. */
export function hasReadingPosition(saved) {
  return !!saved && !saved.atBottom && (saved.scrollTop > 0 || saved.atTop === true);
}

export function writeScrollMemory(key, value) {
  if (!key || !value) return;
  scrollMemory.delete(key);
  scrollMemory.set(key, {
    scrollTop: Math.max(0, Number(value.scrollTop) || 0),
    atBottom: !!value.atBottom,
    atTop: !!value.atTop,
    savedAt: Date.now(),
  });
  while (scrollMemory.size > MEMORY_LIMIT) {
    scrollMemory.delete(scrollMemory.keys().next().value);
  }
}

export function clearScrollMemory() {
  scrollMemory.clear();
}
