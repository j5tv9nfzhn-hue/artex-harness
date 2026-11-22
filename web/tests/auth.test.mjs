import assert from "node:assert/strict";
import test from "node:test";
import {
  UNAUTHORIZED_EVENT,
  assertOk,
  authedFetch,
  backoffDelay,
  cookieSuffix,
  devAuthBypass,
  errorText,
  parseErrorBody,
  streamEventAction,
} from "../src/lib/auth.js";

function response({ ok, status, statusText = "", body = "" }) {
  return { ok, status, statusText, text: async () => body };
}

test("parseErrorBody prefers the backend error envelope", () => {
  assert.equal(parseErrorBody('{"error":"目录不存在"}', { status: 400 }), "目录不存在");
  assert.equal(parseErrorBody('{"message":"限流"}', { status: 429 }), "限流");
  assert.equal(parseErrorBody('"裸字符串"', { status: 500 }), "裸字符串");
  assert.match(parseErrorBody("<html>502</html>", { status: 502, statusText: "Bad Gateway" }), /服务暂时不可用（HTTP 502）/);
  assert.match(parseErrorBody("Internal Server Error", { status: 500 }), /检查后端连接/);
  assert.equal(parseErrorBody("", { status: 503, statusText: "Unavailable" }), "Unavailable");
});

test("errorText consumes the response body once and returns a readable message", async () => {
  const r = response({ ok: false, status: 403, body: '{"error":"无权访问"}' });
  assert.equal(await errorText(r), "无权访问");
});

test("assertOk passes successful responses and throws on failures", async () => {
  const ok = response({ ok: true, status: 200, body: "{}" });
  assert.equal(await assertOk(ok), ok);

  await assert.rejects(
    assertOk(response({ ok: false, status: 409, body: '{"error":"目录已被占用"}' }), "归档失败"),
    /归档失败：目录已被占用/,
  );
});

test("backoffDelay grows and is capped", () => {
  assert.equal(backoffDelay(1), 600);
  assert.equal(backoffDelay(2), 1080);
  assert.equal(backoffDelay(0), 600);
  assert.equal(backoffDelay(99), 15000);
  assert.equal(backoffDelay(3, 1000, 2, 2500), 2500);
});

test("streamEventAction separates rollover from terminal states", () => {
  assert.equal(streamEventAction({ type: "RUN_FINISHED" }), "finish");
  assert.equal(streamEventAction({ type: "RUN_RESUMED" }), "resume");
  assert.equal(streamEventAction({ type: "RUN_ERROR" }), "error");
  assert.equal(streamEventAction({ type: "TEXT_MESSAGE_CONTENT" }), "none");
  assert.equal(streamEventAction(null), "none");
});

test("cookieSuffix adds Secure only on HTTPS", () => {
  assert.equal(cookieSuffix("http:"), "");
  assert.equal(cookieSuffix("https:"), "; Secure");
  assert.equal(cookieSuffix(undefined), "");
});

test("authedFetch dispatches one unauthorized event after all tokens fail", async () => {
  const previousFetch = globalThis.fetch;
  const previousWindow = globalThis.window;
  const previousLocalStorage = globalThis.localStorage;
  const events = [];
  const attempts = [];

  globalThis.localStorage = {
    getItem(key) {
      return key === "artex_token" ? "token-a" : key === "artex.harness.token" ? "token-b" : null;
    },
  };
  globalThis.window = { dispatchEvent: (event) => events.push(event.type) };
  globalThis.fetch = async (_url, init) => {
    attempts.push(init.headers.Authorization);
    return response({ ok: false, status: 401, body: '{"error":"未授权"}' });
  };

  try {
    const r = await authedFetch("/api/tasks");
    assert.equal(r.status, 401);
    assert.deepEqual(attempts, ["Bearer token-a", "Bearer token-b"]);
    assert.deepEqual(events, [UNAUTHORIZED_EVENT]);
  } finally {
    globalThis.fetch = previousFetch;
    globalThis.window = previousWindow;
    globalThis.localStorage = previousLocalStorage;
  }
});
test("devAuthBypass is dev-only and production bundles cannot enable it", () => {
  assert.equal(devAuthBypass({ DEV: true }), true, "Vite dev mode skips the login gate by default");
  assert.equal(devAuthBypass({ DEV: true, VITE_DEV_NO_AUTH: "1" }), true);
  assert.equal(devAuthBypass({ DEV: true, VITE_DEV_NO_AUTH: "0" }), false);
  assert.equal(devAuthBypass({ DEV: false, VITE_DEV_NO_AUTH: "1" }), false);
  assert.equal(devAuthBypass({}), false);
  assert.equal(devAuthBypass(undefined), false);
});
