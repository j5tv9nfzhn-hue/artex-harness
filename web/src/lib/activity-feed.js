import { authedFetch, backoffDelay } from "./auth.js";
import { requestJSON } from "./request.js";
import { applyActivity } from "./timeline.js";

/** One conversation owns its cursor, requests and timers. No React or global state. */
export function createActivityFeed({ id, fetcher = authedFetch, schedule = setTimeout, unschedule = clearTimeout }) {
  let state = { rows: [], live: id ? "connecting" : "idle", running: id ? null : false, error: "", draft: null };
  let cursor = 0, attempt = 0, generation = 0, timer, controller;
  const listeners = new Set();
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
        publish({ live: "gone", error: "会话已不存在（可能已被删除）", running: false, draft: null });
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
        const rows = data.items.reduce(applyActivity, state.rows);
        const next = Number(data.cursor);
        if (Number.isFinite(next)) cursor = Math.max(cursor, next);
        attempt = 0;
        // draft is the server's live partial text for this turn (null when idle);
        // it is replaced on every poll and never merged into rows, so the finished
        // message is not duplicated once the durable record lands.
        const nextDraft = data.draft && data.draft.text ? data.draft : null;
        // Keep the previous object when the preview text did not change: a new
        // identity would repaint the transcript on every idle poll for nothing.
        const prevDraft = state.draft;
        const draft = prevDraft && nextDraft && prevDraft.text === nextDraft.text && prevDraft.kind === nextDraft.kind
          ? prevDraft : nextDraft;
        publish({ rows, live: data.running ? "streaming" : "done", running: !!data.running, error: "", draft });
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
    state = { ...state, rows: [], draft: null, error: "" };
    listeners.forEach(fn => fn());
    start();
  };
  return {
    getSnapshot: () => state,
    subscribe: (fn) => { listeners.add(fn); return () => listeners.delete(fn); },
    start, stop, retry: start, reset,
  };
}
