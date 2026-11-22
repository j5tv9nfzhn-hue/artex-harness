/**
 * 统一的鉴权请求入口。
 *
 * 为什么需要它：仓库里同时存在两个 localStorage 键（lib/api.ts 用 `artex_token`，
 * 早期控制台用 `artex.harness.token`），而服务端的 JWT 密钥来自可执行文件同目录的
 * harness-jwt.key —— 换过二进制位置或不同入口各自登录过，就会同时存在两枚「一枚有效、
 * 一枚过期」的令牌。此前前端只挑其中一枚，挑错就整站 401，且错误信息与真实原因
 * （会话过期 vs 没有权限）混在一起。
 *
 * 做法：依次用两枚令牌请求；401 就换下一枚；全部失败才把最后一次 401 交给调用方，
 * 让界面显示真实原因。调用方传进来的 Authorization 头会被忽略（统一由这里决定）。
 */

// Shared event name so raw-fetch panels and the main api() helper agree on how
// a session expiry is reported. Kept here (not in App.jsx) because authedFetch
// is the single place that sees the final 401 after trying every stored token.
export const UNAUTHORIZED_EVENT = "artex:unauthorized";

function notifyUnauthorized() {
  try { window.dispatchEvent(new Event(UNAUTHORIZED_EVENT)); } catch { /* SSR / tests */ }
}

/**
 * devAuthBypass is deliberately tied to Vite's compile-time DEV flag: a
 * production bundle can never turn it on, even if VITE_DEV_NO_AUTH is set.
 * Dev mode is opt-out; set VITE_DEV_NO_AUTH=0 to keep the login gate while
 * debugging the frontend against a real backend.
 */
export function devAuthBypass(env = import.meta.env) {
  if (!env?.DEV) return false;
  const v = env.VITE_DEV_NO_AUTH;
  if (v === undefined || v === "") return true;
  return /^(1|true|yes|on)$/i.test(String(v));
}

const KEYS = ["artex_token", "artex.harness.token"];

// tokenCandidates returns every stored token, de-duplicated, in preference order.
export function tokenCandidates() {
  const out = [];
  try {
    for (const k of KEYS) {
      const v = localStorage.getItem(k);
      if (v && !out.includes(v)) out.push(v);
    }
  } catch { /* 隐私模式下 localStorage 可能不可用 */ }
  return out;
}

// authHeaders builds the Authorization header from the SAME key list authedFetch
// tries. Components that cannot use authedFetch (raw fetch, SSE) must call this
// instead of reading a single key: reading only "artex.harness.token" left every
// request unauthenticated for sessions that had logged in through the main key,
// which surfaced as a wall of 401s in exactly the panels that use raw fetch.
export function authHeaders() {
  const [t] = tokenCandidates();
  return t ? { Authorization: "Bearer " + t } : {};
}

export async function authedFetch(url, opts = {}) {
  const { headers: raw = {}, ...rest } = opts;
  const normalized = new Headers(raw);
  normalized.delete("authorization");
  const base = Object.fromEntries(normalized.entries());
  const toks = tokenCandidates();
  const tries = toks.length ? toks : [null];
  let last = null;
  for (const t of tries) {
    const headers = t ? { ...base, Authorization: "Bearer " + t } : base;
    const r = await fetch(url, { credentials: "include", ...rest, headers });
    if (r.status !== 401) return r;
    last = r;
  }
  // All candidate tokens failed (or none existed). Every panel — including raw
  // authedFetch users — should return to the login gate, not just api() callers.
  if (last?.status === 401 && !devAuthBypass()) notifyUnauthorized();
  return last;
}

/**
 * errorText 把后端错误信封解析成一句人话。
 *
 * 服务端统一返回 {"error": "..."}。各处面板此前是 (await r.text()).slice(...)，
 * 于是界面把 {"error":"目录不存在或不是目录: /tmp/x"} 整串原始 JSON（带引号、
 * 花括号、转义）显示给操作者。这里只取那句话；解析不出来才退回原文——那种情况
 * 说明返回的确实不是 JSON（例如反向代理的 HTML 错误页），原文对排查才有用。
 */
export async function errorText(r) {
  let raw = "";
  try { raw = await r.text(); } catch { return r.statusText || `HTTP ${r.status}`; }
  return parseErrorBody(raw, r);
}

/**
 * parseErrorBody 是 errorText 的纯字符串版本：当调用方已经把 body 读成文本
 * （例如登录门要先判断有没有 token），就不要再读一次流——响应体只能消费一次。
 */
export function parseErrorBody(raw, r) {
  try {
    const j = JSON.parse(raw);
    if (j && typeof j.error === "string" && j.error) return j.error;
    if (j && typeof j.message === "string" && j.message) return j.message;
    if (typeof j === "string" && j) return j;
  } catch { /* not JSON — fall through */ }
  if (r?.status >= 500 && (/^\s*</.test(raw) || /^(internal server error|bad gateway|service unavailable|gateway timeout)\s*$/i.test(raw.trim()))) {
    return `服务暂时不可用（HTTP ${r.status}），请检查后端连接后重试`;
  }
  const status = r?.status ? `HTTP ${r.status}` : "";
  return raw.slice(0, 200) || (r?.statusText || status || "请求失败");
}

/** assertOk turns any non-2xx response into an error with the backend's message. */
export async function assertOk(r, context = "请求失败") {
  if (r.ok) return r;
  throw new Error(`${context}：${await errorText(r)}`);
}

/**
 * backoffDelay keeps polling and SSE reconnects from hammering a failing server.
 * attempt is 1-based; the first retry stays close to the original cadence.
 */
export function backoffDelay(attempt, base = 600, factor = 1.8, cap = 15000) {
  const n = Math.max(1, Number(attempt) || 1);
  return Math.min(cap, Math.round(base * Math.pow(factor, Math.min(n - 1, 8))));
}

/**
 * streamEventAction classifies AG-UI control frames for the SSE loop.
 * RUN_RESUMED is a connection-window rollover, NOT a task terminal state.
 */
export function streamEventAction(ev) {
  switch (ev?.type) {
    case "RUN_FINISHED": return "finish";
    case "RUN_RESUMED": return "resume";
    case "RUN_ERROR": return "error";
    default: return "none";
  }
}

/** cookieSuffix marks the auth cookie Secure on HTTPS deployments only. */
export function cookieSuffix(protocol = "http:") {
  return protocol === "https:" ? "; Secure" : "";
}
