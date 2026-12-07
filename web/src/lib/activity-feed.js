import { authedFetch, backoffDelay, streamEventAction } from "./auth.js";
import { requestJSON, requestStream } from "./request.js";
import { readSSE } from "./sse.js";
import { applyActivity, applyEvent } from "./timeline.js";

const activityEnds = new Set(["TEXT_MESSAGE_END", "TOOL_CALL_END", "TOOL_CALL_RESULT", "INTERCEPT_REQUEST", "PERMISSION_DECISION"]);

/** One session owns its cursor, requests and timers. No React or global state. */
export function createActivityFeed({ kind, id, fetcher = authedFetch, schedule = setTimeout, unschedule = clearTimeout, onText }) {
  let state = { rows: [], live: id ? "connecting" : "idle", running: kind === "conv" && id ? null : false, error: "", draft: null };
  let cursor = 0, attempt = 0, generation = 0, timer, controller, stepOpen = false;
  const listeners = new Set();
  const publish = (patch) => { state = { ...state, ...patch }; listeners.forEach(fn => fn()); };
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
      // A 404 means the conversation/task was deleted underneath this tab. Do
      // NOT keep retrying a resource that no longer exists — surface it and stop,
      // so the operator isn't shown an endless "N 秒后重试" for a gone thread.
      if (e && e.status === 404) {
        publish({ live: "gone", error: "会话已不存在（可能已被删除）", running: false, draft: null });
        return;
      }
      attempt += 1;
      const delay = backoffDelay(attempt, kind === "conv" ? 1200 : 600);
      publish({ live: "reconnecting", error: `${e.message || "连接失败"} · ${(delay / 1000).toFixed(1)} 秒后重试` });
      later(delay);
    };
    const run = async () => {
      if (!current()) return;
      try {
        if (kind === "conv") {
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
          const draft = data.draft && data.draft.text ? data.draft : null;
          publish({ rows, live: data.running ? "streaming" : "done", running: !!data.running, error: "", draft });
          // While a turn is live the preview needs a tight cadence (it drives the
          // visible typing); idle conversations can poll lazily.
          later(data.running ? 400 : 1200);
          return;
        }
        const r = await requestStream(`/api/agui/agent?task=${encodeURIComponent(id)}&since=${cursor}&follow=1`, { signal }, { fetcher });
        if (!r.body) throw new Error("事件流为空，请重新连接");
        if (!current()) { void r.body.cancel().catch(() => {}); return; }
        publish({ live: "streaming", error: "" });
        let pending = [], pendingSeq = 0, reconnecting = cursor > 0;
        for await (const ev of readSSE(r.body, { signal })) {
          if (!current()) return;
          if (!ev || typeof ev.type !== "string") throw new Error("事件流缺少类型，请重试");
          const action = streamEventAction(ev);
          if (action === "error") throw new Error(ev.message || "服务端读取活动失败");
          if (action === "resume") {
            publish({ live: "reconnecting", error: "" });
            attempt = 0; later(200); return;
          }
          if (action === "finish") { attempt = 0; publish({ live: "done", error: "" }); return; }
          const seq = Number(ev.seq) || 0;
          if (!seq) {
            if (ev.type === "STEP_STARTED") {
              const replayedOpenStep = reconnecting && stepOpen;
              reconnecting = false; stepOpen = true;
              if (replayedOpenStep) continue;
            }
            if (ev.type === "STEP_FINISHED") stepOpen = false;
            publish({ rows: applyEvent(state.rows, ev) });
            continue;
          }
          if (seq <= cursor) continue;
          if (pendingSeq && seq !== pendingSeq) throw new Error("事件未完整接收，正在恢复");
          pendingSeq = seq;
          pending.push(ev);
          if (!activityEnds.has(ev.type)) continue;
          // All frames of an activity share seq. Advance only after the END,
          // so disconnecting after START cannot discard the missing content.
          cursor = seq; attempt = 0;
          publish({ rows: pending.reduce(applyEvent, state.rows) });
          for (const frame of pending) if (frame.type === "TEXT_MESSAGE_CONTENT" && frame.delta) onText?.(frame.delta);
          pending = []; pendingSeq = 0;
        }
        if (current()) throw new Error("连接已中断，正在恢复事件流");
      } catch (e) { fail(e); }
    };
    publish({ live: cursor ? "reconnecting" : "connecting", error: "" });
    void run();
  };
  return {
    getSnapshot: () => state,
    subscribe: (fn) => { listeners.add(fn); return () => listeners.delete(fn); },
    start, stop, retry: start,
  };
}
