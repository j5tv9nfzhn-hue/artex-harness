import { useEffect, useMemo, useSyncExternalStore } from "react";
import { createActivityFeed } from "../lib/activity-feed.js";

/**
 * Live activity for one conversation. The feed owns its cursor and timers; the
 * hook only bridges it into React. A missing id means "no thread selected", and
 * the feed stays idle instead of polling a URL that cannot exist.
 */
export function useActivityFeed(convId) {
  const feed = useMemo(() => createActivityFeed({ id: convId }), [convId]);
  const state = useSyncExternalStore(feed.subscribe, feed.getSnapshot, feed.getSnapshot);
  useEffect(() => { feed.start(); return feed.stop; }, [feed]);
  return useMemo(() => ({ ...state, retry: feed.retry, reset: feed.reset, ensureActivity: feed.ensureActivity }), [state, feed]);
}
