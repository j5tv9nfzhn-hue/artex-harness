import { authedFetch, backoffDelay } from "./auth.js";
import { requestJSON } from "./request.js";
import { createTimelineState, reduceTimeline } from "./timeline.js";

/** One conversation owns its cursor, requests and timers. No React or global state. */
export function createActivityFeed({ id, fetcher = authedFetch, schedule = setTimeout, unschedule = clearTimeout }) {
  let timeline = createTimelineState();
  let state = { rows: timeline.rows, projectedRows: timeline.projectedRows, live: id ? "connecting" : "idle", running: id ? null : false, error: "", draft: null };
  let cursor = 0, attempt = 0, generation = 0, timer, controller;
  const listeners = new Set();
  const historyRequests = new Set();
  /**
   * Publish only when a field actually changes. Polls that return the same rows,
   * running flag and draft are the common case while a thread is idle; keeping
   * the snapshot identity stable lets useSyncExternalStore skip the re-render
   * entirely instead of repainting the sidebar, transcript and composer every
   * 1.2 seconds for no reason.
   */
  const publish = (patch) => {
    for (const key of Object.keys(patch)) {
      if (state[key] !== patch[key]) {
        state = { ...state, ...patch };
        listeners.forEach(fn => fn());
        return;
      }
    }
  };
  const stop = () => {
    generation += 1;
    unschedule(timer);
    controller?.abort();
    for (const request of historyRequests) request.abort();
    historyRequests.clear();
  };
  const start = () => {
    stop();
    if (!id) { publish({ live: "idle", running: false, error: "" }); return; }
    const own = generation;
    controller = new AbortController();
    const { signal } = controller;
    const current = () => own === generation && !signal.aborted;
    const later = (delay) => { if (current()) timer = schedule(run, delay); };
    const fail = (e) => {
      if (!current()) return;
      // A 404 means the conversation was deleted underneath this tab. Do NOT keep
      // retrying a resource that no longer exists — surface it and stop, so the
      // operator isn't shown an endless "N 秒后重试" for a gone thread.
      if (e && e.status === 404) {
        timeline = reduceTimeline(timeline, { draft: null, running: false });
        publish({ projectedRows: timeline.projectedRows, live: "gone", error: "会话已不存在（可能已被删除）", running: false, draft: null });
        return;
      }
      attempt += 1;
      const delay = backoffDelay(attempt, 1200);
      publish({ live: "reconnecting", error: `${e.message || "连接失败"} · ${(delay / 1000).toFixed(1)} 秒后重试` });
      later(delay);
    };
    const run = async () => {
      if (!current()) return;
      try {
        const data = await requestJSON(`/api/conversations/${encodeURIComponent(id)}/messages?since=${cursor}`, { signal }, { fetcher });
        if (!current()) return;
        if (!Array.isArray(data.items)) throw new Error("对话数据格式无效，请重新加载");
        // One transaction resolves the preview-before-query race: an older
        // preview in this same response cannot replace its durable item.
        timeline = reduceTimeline(timeline, { items: data.items, draft: data.draft ?? null, running: !!data.running });
        const next = Number(data.cursor);
        if (Number.isFinite(next)) cursor = Math.max(cursor, next);
        attempt = 0;
        publish({ rows: timeline.rows, projectedRows: timeline.projectedRows,
          live: data.running ? "streaming" : "done", running: !!data.running, error: "", draft: timeline.draft });
        // While a turn is live the preview needs a tight cadence (it drives the
        // visible typing); idle conversations can poll lazily.
        later(data.running ? 400 : 1200);
      } catch (e) { fail(e); }
    };
    publish({ live: cursor ? "reconnecting" : "connecting", error: "" });
    void run();
  };
  // reset 从 0 重拉：回滚删掉了尾部活动，旧 cursor 大于现存最大 id，带 since 的
  // 轮询永远不会再回数据。
  const reset = () => {
    cursor = 0;
    stop();
    timeline = createTimelineState();
    state = { ...state, rows: timeline.rows, projectedRows: timeline.projectedRows, draft: null, error: "" };
    listeners.forEach(fn => fn());
    start();
  };
  // Reverse pages merge into the same reducer, but never advance the live cursor
  // or replace its preview/running snapshot. A stopped/reset feed rejects late pages.
  const ensureActivity = async (activityId) => {
    if (!id || !Number.isSafeInteger(activityId) || activityId <= 0) throw new Error("无效的活动 ID，无法定位");
    const own = generation, request = new AbortController();
    historyRequests.add(request);
    try {
      let before = null;
      while (!timeline.events.has(String(activityId))) {
        const qs = new URLSearchParams({ limit: "200" });
        if (before != null) qs.set("before", String(before));
        const data = await requestJSON(`/api/conversations/${encodeURIComponent(id)}/messages?${qs}`, { signal: request.signal }, { fetcher });
        if (own !== generation || request.signal.aborted) throw new Error("会话已切换或刷新，请重新定位");
        if (!Array.isArray(data.items)) throw new Error("历史活动格式无效，请重试");
        timeline = reduceTimeline(timeline, { items: data.items });
        publish({ rows: timeline.rows, projectedRows: timeline.projectedRows });
        if (timeline.events.has(String(activityId))) break;
        const oldest = Math.min(...data.items.map(item => Number(item.seq ?? item.id)));
        if (!data.hasMore || !data.items.length || !Number.isSafeInteger(oldest) || oldest <= 0 || (before != null && oldest >= before)) {
          throw new Error("未找到该活动，可能已回滚或删除；请刷新轨迹后重试");
        }
        before = oldest;
      }
      return state.projectedRows;
    } finally { historyRequests.delete(request); }
  };
  return {
    getSnapshot: () => state,
    subscribe: (fn) => { listeners.add(fn); return () => listeners.delete(fn); },
    start, stop, retry: start, reset, ensureActivity,
  };
}
