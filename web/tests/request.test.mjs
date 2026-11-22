import assert from "node:assert/strict";
import test from "node:test";
import { requestJSON, requestStream } from "../src/lib/request.js";
import { authedFetch } from "../src/lib/auth.js";

test("requestJSON preserves headers and adds JSON content type for a body", async () => {
  let options;
  const result = await requestJSON("/api/save", { method: "POST", body: "{}", headers: new Headers({ "X-Trace": "yes" }) }, { fetcher: async (_url, init) => { options = init; return Response.json({ ok: true }); } });
  assert.deepEqual(result, { ok: true });
  assert.equal(options.headers.get("X-Trace"), "yes");
  assert.equal(options.headers.get("Content-Type"), "application/json");
});
test("requestJSON reports backend errors and malformed success responses", async () => {
  await assert.rejects(requestJSON("/api/a", {}, { fetcher: async () => Response.json({ error: "被占用" }, { status: 409 }) }), /被占用/);
  await assert.rejects(requestJSON("/api/a", {}, { fetcher: async () => new Response("<html>proxy</html>") }), /格式无效/);
  assert.equal(await requestJSON("/api/a", {}, { fetcher: async () => new Response(null, { status: 204 }) }), null);
});
test("requestJSON times out once and never retries a write", async () => {
  let calls = 0;
  const fetcher = (_url, { signal }) => new Promise((_resolve, reject) => {
    calls++; signal.addEventListener("abort", () => reject(signal.reason), { once: true });
  });
  await assert.rejects(requestJSON("/api/write", { method: "POST" }, { timeoutMs: 5, fetcher }), /请求超时/);
  assert.equal(calls, 1);
});
test("requestJSON propagates caller cancellation and normalizes network failure", async () => {
  const ac = new AbortController(); ac.abort();
  await assert.rejects(requestJSON("/api/a", { signal: ac.signal }, { fetcher: async (_url, { signal }) => { signal.throwIfAborted(); } }), { name: "AbortError" });
  await assert.rejects(requestJSON("/api/a", {}, { fetcher: async () => { throw new TypeError("Failed to fetch"); } }), /无法连接服务/);
});
test("authedFetch accepts Headers, tuples and plain headers without losing them", async () => {
  const original = globalThis.fetch;
  const storage = globalThis.localStorage;
  globalThis.localStorage = { getItem: () => "valid-token" };
  const received = [];
  globalThis.fetch = async (_url, init) => { received.push(new Headers(init.headers)); return Response.json({}); };
  try {
    for (const headers of [new Headers({ "X-Custom": "keep", Authorization: "ignore" }), [["X-Custom", "keep"]], { "X-Custom": "keep" }]) await authedFetch("/api/a", { headers });
    assert.equal(received.length, 3);
    received.forEach(headers => { assert.equal(headers.get("X-Custom"), "keep"); assert.equal(headers.get("Authorization"), "Bearer valid-token"); });
  } finally { globalThis.fetch = original; globalThis.localStorage = storage; }
});

test("stream handshake is bounded but a connected stream stays open", async () => {
  let signal;
  const response = await requestStream("/api/stream", {}, { timeoutMs: 5, fetcher: async (_url, init) => {
    signal = init.signal; return new Response(new ReadableStream());
  } });
  await new Promise(resolve => setTimeout(resolve, 15));
  assert.equal(signal.aborted, false);
  await response.body.cancel();
});
test("stream handshake timeout gives a readable error", async () => {
  await assert.rejects(requestStream("/api/stream", {}, { timeoutMs: 5, fetcher: (_url, { signal }) => new Promise((_resolve, reject) => {
    signal.addEventListener("abort", () => reject(signal.reason), { once: true });
  }) }), /连接超时/);
});
