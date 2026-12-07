import { authedFetch, errorText } from "./auth.js";

/** Bounded JSON request. Only callers decide whether to retry a mutation. */
export async function requestJSON(url, init = {}, { timeoutMs = 15000, fetcher = authedFetch } = {}) {
  const controller = new AbortController();
  let timedOut = false;
  const abort = () => controller.abort(init.signal?.reason);
  if (init.signal?.aborted) abort();
  else init.signal?.addEventListener("abort", abort, { once: true });
  const timer = setTimeout(() => { timedOut = true; controller.abort(); }, timeoutMs);
  try {
    const headers = new Headers(init.headers);
    headers.set("Accept", "application/json");
    if (typeof init.body === "string" && !headers.has("Content-Type")) headers.set("Content-Type", "application/json");
    const r = await fetcher(url, { ...init, headers, signal: controller.signal });
    if (!r.ok) {
      // Carry the HTTP status so callers can tell "gone" (404) from a transient
      // failure and stop polling a resource that no longer exists.
      const err = new Error(await errorText(r));
      err.status = r.status;
      throw err;
    }
    if (r.status === 204) return null;
    try { return await r.json(); }
    catch (e) {
      if (controller.signal.aborted) throw e;
      throw new Error("服务返回的数据格式无效，请重试");
    }
  } catch (e) {
    if (init.signal?.aborted) throw init.signal.reason || new DOMException("已取消", "AbortError");
    if (timedOut) throw new Error("请求超时，请检查服务连接后重试");
    if (e instanceof TypeError) throw new Error("无法连接服务，请检查网络或后端是否已启动");
    throw e;
  } finally {
    clearTimeout(timer);
    init.signal?.removeEventListener("abort", abort);
  }
}

/** Limit the handshake, not the lifetime of a streaming response. */
export async function requestStream(url, { signal } = {}, { timeoutMs = 15000, fetcher = authedFetch } = {}) {
  const ac = new AbortController();
  const abort = () => ac.abort(signal?.reason);
  if (signal?.aborted) abort(); else signal?.addEventListener("abort", abort, { once: true });
  let timedOut = false;
  const timer = setTimeout(() => { timedOut = true; ac.abort(); }, timeoutMs);
  try {
    const response = await fetcher(url, { signal: ac.signal, headers: { Accept: "text/event-stream" } });
    if (!response.ok) throw new Error(await errorText(response));
    return response;
  } catch (e) {
    if (timedOut) throw new Error("连接超时，请检查服务后重试");
    if (e instanceof TypeError) throw new Error("无法连接事件服务，请检查网络或后端是否已启动");
    throw e;
  } finally {
    clearTimeout(timer);
    signal?.removeEventListener("abort", abort);
  }
}
