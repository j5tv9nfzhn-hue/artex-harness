import { requestJSON } from "./request.js";

const terminal = new Set(["allowed", "denied", "timeout", "cancelled", "not_found"]);
export const approvalLabel = (status) => ({
  pending: "待审批", allowed: "已允许", denied: "已拒绝", timeout: "已超时", cancelled: "已取消", not_found: "记录已不存在",
}[status] || "正在核对审批状态");

/** One authoritative pending record per id, shared by virtual rows and panels. */
export function createApprovalRegistry({ request = requestJSON, schedule = setTimeout, unschedule = clearTimeout } = {}) {
  const entries = new Map();
  function entry(id) {
    const key = String(id || "");
    if (entries.has(key)) return entries.get(key);
    let state = { status: "pending", loading: false, deciding: false, error: "", record: null };
    let timer, flight, decision;
    const listeners = new Set();
    const publish = (patch) => {
      if (!Object.keys(patch).some(k => state[k] !== patch[k])) return;
      state = { ...state, ...patch };
      listeners.forEach(fn => fn());
    };
    const later = () => {
      unschedule(timer);
      if (listeners.size && !terminal.has(state.status)) timer = schedule(() => void refresh(), 1500);
    };
    async function refresh() {
      if (!key) return;
      if (flight) return flight;
      unschedule(timer);
      publish({ loading: true });
      flight = (async () => {
        try {
          const record = await request(`/api/intercept/pending/${encodeURIComponent(key)}`);
          if (!record || !["pending", "allowed", "denied", "timeout", "cancelled"].includes(record.status)) throw new Error("审批记录格式无效");
          // Decisions are immutable. A late replica/read must not re-open buttons.
          if (!terminal.has(state.status) || record.status === state.status) publish({ record, status: record.status, error: "" });
        } catch (e) {
          publish({ error: e.message || "读取审批状态失败", ...(e.status === 404 ? { status: "not_found" } : {}) });
        } finally {
          flight = null;
          publish({ loading: false });
          later();
        }
      })();
      return flight;
    }
    async function decide(choice) {
      if (choice !== "allow" && choice !== "deny") return;
      if (!key || terminal.has(state.status)) return;
      if (decision) return decision;
      publish({ deciding: true, error: "" });
      decision = (async () => {
        let failure = "";
        try {
          await request(`/api/intercept/pending/${encodeURIComponent(key)}/decide`, {
            method: "POST", body: JSON.stringify({ decision: choice === "allow" ? "allowed" : "denied" }),
          });
        } catch (e) { failure = e.message || "审批提交失败"; }
        // A successful POST is only an acknowledgement, not the verdict. An
        // external decision can win a race; GET supplies the actual outcome.
        if (flight) await flight;
        await refresh();
        if (failure) publish({ error: failure });
      })().finally(() => { decision = null; publish({ deciding: false }); });
      return decision;
    }
    const value = {
      getSnapshot: () => state,
      subscribe(fn) {
        listeners.add(fn);
        if (key) void refresh();
        return () => { listeners.delete(fn); if (!listeners.size) unschedule(timer); };
      },
      refresh, decide,
      unused: () => !listeners.size && !flight && !decision,
    };
    entries.set(key, value);
    // Never evict an entry with a live subscriber/in-flight decision.
    if (entries.size > 200) for (const [k, cached] of entries) {
      if (k !== key && cached.unused()) entries.delete(k);
      if (entries.size <= 200) break;
    }
    return value;
  }
  return { entry };
}

export const approvals = createApprovalRegistry();
