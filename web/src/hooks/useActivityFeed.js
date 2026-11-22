import { useEffect, useMemo, useSyncExternalStore } from "react";
import { createActivityFeed } from "../lib/activity-feed.js";

export function useActivityFeed(taskId, convId) {
  const kind = convId ? "conv" : "task";
  const id = convId || taskId;
  const feed = useMemo(() => createActivityFeed({ kind, id, onText: (text) => {
    window.dispatchEvent(new CustomEvent("agui:text", { detail: text }));
  } }), [kind, id]);
  const state = useSyncExternalStore(feed.subscribe, feed.getSnapshot, feed.getSnapshot);
  useEffect(() => { feed.start(); return feed.stop; }, [feed]);
  return { ...state, retry: feed.retry };
}
