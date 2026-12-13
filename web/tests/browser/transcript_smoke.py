"""Drive the actual Vite console with synthetic API records, never a real model.
Requires Python Playwright and an already running loopback Vite server:
  python -I web/tests/browser/transcript_smoke.py --url http://127.0.0.1:3021/app/ --out <temp-dir>
Pass --browser-executable "C:/Program Files/Google/Chrome/Application/chrome.exe"
when bundled Chromium is unavailable; omitting it keeps Playwright's default.
All API responses are synthetic. No backend, model, traffic replay or external
service is contacted. Screenshots and diagnostics must stay outside the repo.
"""
import argparse
from contextlib import contextmanager
import json
import re
import traceback
from pathlib import Path
from urllib.parse import parse_qs, urlparse
from playwright.sync_api import sync_playwright, expect


@contextmanager
def browser_session(playwright, args, out, report):
    launch = {"headless": True}
    if args.browser_executable:
        launch["executable_path"] = args.browser_executable
    browser = playwright.chromium.launch(**launch)
    context = browser.new_context(viewport={"width": 1440, "height": 1000},
                                  device_scale_factor=1, color_scheme="light",
                                  service_workers="block")
    page = context.new_page()
    try:
        yield context, page
        report["status"] = "passed"
    except BaseException:
        report["status"] = "failed"
        report["failure"] = traceback.format_exc()
        page.screenshot(path=str(out / "failure.png"), full_page=True)
        (out / "failure.html").write_text(page.content(), encoding="utf-8")
        raise
    finally:
        (out / "result.json").write_text(json.dumps(report, ensure_ascii=False, indent=2), encoding="utf-8")
        browser.close()


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--url", default="http://127.0.0.1:3021/app/")
    parser.add_argument("--out", required=True, help="Temporary diagnostics directory outside the source tree")
    parser.add_argument("--browser-executable", help="Optional Chrome/Chromium executable; defaults to Playwright's bundled browser")
    args = parser.parse_args()
    origin = urlparse(args.url)
    if origin.scheme != "http" or origin.hostname not in ("127.0.0.1", "localhost"):
        raise ValueError("Browser fixture must use an HTTP loopback URL")
    out = Path(args.out).resolve()
    if out.is_relative_to(Path(__file__).resolve().parents[3]):
        raise ValueError("Diagnostics must not be written into the source tree")
    out.mkdir(parents=True, exist_ok=True)
    fixture = {"items": [], "draft": None, "running": True, "approval": "pending", "fail_send": False, "posts": [],
               "history_requests": [], "fail_history": False, "bind_posts": [], "fail_bind": False,
               "preview_requests": [], "fail_preview": False, "fail_traffic_list": False, "bindings": [], "version": 0}
    checks, ui_observations = [], []

    def add(kind, revision=1, **fields):
        seq = len(fixture["items"]) + 1
        # Sparse durable IDs deliberately differ from revision and projection IDs.
        row = {"seq": 10000 + seq * 7, "kind": kind, "revision": revision, "worker": "fixture", "ts": f"2026-12-12T09:{seq // 60:02d}:{seq % 60:02d}Z", **fields}
        fixture["items"].append(row)
        return row["seq"]

    for revision in range(1, 31):
        uid = add("user", revision, detail=f"历史输入 {revision}", metadata={"origin": "human"})
        add("turn_started", revision, metadata={"origin": "human", "source_activity_ids": [uid]})
        add("thinking", revision, detail=f"历史思考 {revision}", metadata={"item_id": f"thought-{revision}"})
        add("tool_use", revision, tool="Read", tool_use_id=f"read-{revision}", detail='{"file_path":"fixture.txt"}')
        add("tool_result", revision, tool="Read", tool_use_id=f"read-{revision}", detail=f"完整工具输出（虚构轮次 {revision}）\n" + "示例行\n" * 12 + ("诊断定位末行" if revision == 2 else ""))
        add("result", revision, detail=f"## 历史回复 {revision}\n\n这是本地合成的界面验收记录。", metadata={"item_id": f"answer-{revision}", "status": "completed"})
    uid = add("user", 31, detail="测试交错过程与稳定节点", metadata={"origin": "human"})
    add("turn_started", 31, metadata={"origin": "human", "source_activity_ids": [uid]})
    fixture["draft"] = {"kind": "thinking", "text": "先检查输入\n保持节点身份", "item_id": "live-thought", "revision": 31, "version": 1}

    target = fixture["items"][10]  # revision 2 Read result, nested in completed work/process folds
    assert target["kind"] == "tool_result"
    finding = {"id": 901, "finding_id": 901, "conversation_id": 42, "name": "完全虚构的浏览器验收发现",
               "severity": "low", "status": "pending", "verified": False, "vulnclass": "fixture-only",
               "summary": "仅供合成 UI 验收，不代表任何真实漏洞。", "report": "## 虚构验收报告\n\n所有流量均为合成数据，不会发送请求。",
               "ts": "2026-12-12T09:00:00Z"}
    exchange = {"id": "fixture-traffic-01", "method": "GET", "url": "https://synthetic.invalid/fixture-only",
                "host": "synthetic.invalid", "status": 200, "ts": finding["ts"], "resp_len": 35, "content_type": "text/plain"}
    trajectory_rows = [
        {"id": "projection-not-an-activity-777", "activity_id": target["seq"], "kind": "tool", "label": "Read", "preview": "合成历史工具结果定位", "detail": target["detail"]},
        {"id": "projection-only", "kind": "system", "label": "系统投影", "preview": "无活动 ID"},
        {"id": "invalid-zero", "activity_id": 0, "kind": "system", "label": "零 ID"},
        {"id": "invalid-string", "activity_id": str(target["seq"]), "kind": "tool", "label": "字符串 ID"},
        {"id": "internal-usage", "activity_id": target["seq"], "kind": "context", "label": "用量"},
        {"id": "internal-permission", "activity_id": target["seq"], "kind": "system", "label": "权限策略"},
        {"id": "internal-boundary", "activity_id": fixture["items"][7]["seq"], "kind": "system", "label": "turn_started"},
        {"id": "child-row", "activity_id": target["seq"], "kind": "tool", "label": "子代理行", "subagent": "fictional-child"},
        {"id": "removed-row", "activity_id": 999999, "kind": "assistant", "label": "已删除的合成活动"},
    ]
    unexpected, errors, expected_failures, requests, injected_failures = [], [], [], [], []
    report = {"page_errors": errors, "expected_failed_requests": expected_failures, "unhandled_requests": unexpected,
              "requests": requests, "injected_failures": injected_failures, "posts": fixture["posts"], "checks": checks,
              "history_requests": fixture["history_requests"], "binding_posts": fixture["bind_posts"], "ui_observations": ui_observations}
    with sync_playwright() as p, browser_session(p, args, out, report) as (context, page):
        page.on("pageerror", lambda error: errors.append(str(error)))
        def console_message(message):
            if message.type != "error":
                return
            if "503" in message.text and any(urlparse(message.location.get("url", "")).path == path for path in injected_failures):
                expected_failures.append(message.text)
            else:
                errors.append(message.text)
        page.on("console", console_message)
        page.add_init_script("localStorage.setItem('artex.subagentOpen.42','auto');")

        def api(route):
            request = route.request
            u = urlparse(request.url)
            path, query = u.path, parse_qs(u.query)
            requests.append(f"{request.method} {u.path}{'?' + u.query if u.query else ''}")
            allowed_methods = {
                "/api/conversations/42/messages": {"GET", "POST"},
                "/api/conversations/42/rollback": {"POST"},
                "/api/exploration/findings/901/traffic": {"GET", "POST"},
            }
            if request.method not in allowed_methods.get(path, {"GET"}):
                unexpected.append(f"{request.method} {path}")
                route.fulfill(status=405, content_type="application/json", body='{"error":"Unexpected fixture method"}')
                return
            status, result = 200, {}
            if path == "/api/conversations":
                result = [{"id": 42, "title": "合成事件验收", "agent_key": "fixture", "llm_profile_id": 1, "running": fixture["running"], "created_at": "2026-12-12T09:00:00Z"}]
            elif path == "/api/health":
                result = {"status": "ok", "version": "fixture", "db": "ok"}
            elif path == "/api/llm/profiles":
                result = [{"id": 1, "name": "本地合成模型（不发请求）", "model": "fixture", "is_default": True, "reasoning_efforts": []}]
            elif path == "/api/settings":
                result = {"subagent_opening_mode": "auto"}
            elif path == "/api/intercept/pending":
                result = {"pending": []}
            elif path == "/api/intercept/pending/7":
                result = {"id": 7, "status": fixture["approval"], "reason": "合成审批记录，不执行命令", "tool_name": "FixtureTool", "tool_input": {"example": True}}
            elif path == "/api/conversations/42/messages" and request.method == "GET":
                if "limit" in query:
                    assert query["limit"] == ["200"], query
                    fixture["history_requests"].append(query)
                    if fixture["fail_history"]:
                        status, result = 503, {"error": "虚构历史分页暂不可用"}
                    else:
                        before = int(query.get("before", [str(10**9)])[0])
                        available = [item for item in fixture["items"] if item["seq"] < before]
                        result = {"items": available[-72:], "hasMore": len(available) > 72}
                else:
                    assert set(query) == {"since"}, query
                    since = int(query["since"][0])
                    # The first live page deliberately omits old history. Locating
                    # revision 2 must reverse-page, not mistake revision/row.id for seq.
                    result = {"items": [item for item in fixture["items"][144:] if item["seq"] > since],
                              "cursor": fixture["items"][-1]["seq"], "running": fixture["running"], "draft": fixture["draft"], "hasMore": True}
            elif path == "/api/conversations/42/messages":
                fixture["posts"].append(json.loads(request.post_data))
                if fixture["fail_send"]:
                    status, result = 503, {"error": "合成发送失败，请重试"}
                else:
                    payload = fixture["posts"][-1]
                    sid = add("user", 31, detail=json.dumps({"text": payload["message"], "insert": "steer", "insert_state": "queued"}, ensure_ascii=False), metadata={"origin": "steer"})
                    add("steer_ack", 31, summary="插队指令已送达（工具边界）", detail=json.dumps({"ids": [sid], "boundary": "tool-boundary"}))
                    result = {"status": "queued", "mode": "steer", "downgraded": payload.get("insert") == "interrupt", "reason": "合成降级：当前工具不可安全取消"}
            elif path == "/api/conversations/42/budget":
                result = {"used_tokens": 1000, "max_tokens": 10000, "percent": 10}
            elif path == "/api/conversations/42/todos":
                result = {"todos": []}
            elif path == "/api/tokens/daily":
                result = []
            elif path == "/api/conversations/42/trajectory":
                result = {"view": {"turns": [{"revision": 2, "kind": "turn", "summary": "虚构历史轮次（活动 ID 不等于轮次）", "rows": trajectory_rows,
                                                 "duration_ms": 120, "input_tokens": 12, "output_tokens": 8}], "minimap": [], "total_tokens": 20}}
            elif path == "/api/exploration/findings/stats":
                result = {"total": 1, "pending": 1, "verified": 0, "critical": 0, "high": 0, "medium": 0, "low": 1, "tasks": [], "vulnclasses": ["fixture-only"]}
            elif path == "/api/exploration/findings":
                result = {"items": [finding], "total": 1, "page": 1, "page_size": 20}
            elif path == "/api/exploration/findings/901":
                result = {**finding, "report_stale": bool(fixture["bindings"])}
            elif path == "/api/exploration/findings/901/lineage":
                result = {"nodes": [], "edges": []}
            elif path in ("/api/exploration/findings/901/retests", "/api/exploration/findings/retests/active"):
                result = {"retests": []}
            elif path == "/api/exploration/findings/901/traffic":
                if request.method == "POST":
                    payload = json.loads(request.post_data)
                    fixture["bind_posts"].append(payload)
                    if fixture["fail_bind"]:
                        status, result = 503, {"error": "虚构绑定存储暂不可用"}
                    else:
                        assert set(payload) == {"traffic_refs"}, payload
                        assert len(payload["traffic_refs"]) == 1, payload
                        ref = payload["traffic_refs"][0]
                        assert ref["traffic_id"] == exchange["id"], ref
                        assert set(ref) == {"traffic_id", "role", "note"}, ref
                        fixture["version"] += 1
                        fixture["bindings"].append({"id": "fixture-binding-01", "snapshot_id": "fixture-snapshot-01", "snapshot": exchange,
                                                    "role": ref["role"], "note": ref["note"]})
                if status == 200:
                    result = {"bindings": fixture["bindings"], "version": fixture["version"], "report_version": 0}
            elif path == "/api/traffic":
                assert query.get("page") == ["0"] and query.get("size") == ["50"], query
                if fixture["fail_traffic_list"]:
                    status, result = 503, {"error": "虚构捕获列表暂不可用"}
                else:
                    result = {"enabled": True, "proxy": "synthetic-only", "total": 1, "count": 1, "exchanges": [exchange]}
            elif path == "/api/traffic/exchange":
                fixture["preview_requests"].append(query)
                assert query == {"id": [exchange["id"]]}, query
                if fixture["fail_preview"]:
                    status, result = 503, {"error": "虚构流量预览暂不可用"}
                else:
                    result = {"req": "GET /fixture-only HTTP/1.1\nHost: synthetic.invalid\nX-Fixture: not-real",
                              "resp": "HTTP/1.1 200 OK\n\nSYNTHETIC RESPONSE - NOT REAL TRAFFIC"}
            elif path == "/api/conversations/42/rollback":
                # This fixture verifies the UI reset, not the real rollback SQL.
                fixture["items"] = fixture["items"][:180]
                result = {"message": "测试交错过程与稳定节点", "draft": "测试交错过程与稳定节点"}
            else:
                unexpected.append(f"{request.method} {path}")
                status, result = 404, {"error": "No synthetic fixture for this endpoint"}
            if status == 503:
                injected_failures.append(path)
            route.fulfill(status=status, content_type="application/json", body=json.dumps(result, ensure_ascii=False))

        def route_request(route):
            request, u = route.request, urlparse(route.request.url)
            if (u.scheme, u.netloc) != (origin.scheme, origin.netloc):
                unexpected.append(f"EXTERNAL {request.method} {request.url}")
                route.abort("blockedbyclient")
            elif u.path.startswith("/api/"):
                api(route)
            elif request.method == "GET" and (request.resource_type in {"document", "script", "stylesheet", "image", "font"}
                                              or u.path in {"/app/index.html", "/app/artex-mark.png", "/app/app/artex-mark.png"}):
                route.continue_()
            else:
                unexpected.append(f"NON-API {request.method} {request.url}")
                route.abort("blockedbyclient")

        def route_socket(socket):
            u = urlparse(socket.url)
            if u.netloc != origin.netloc:
                unexpected.append(f"EXTERNAL WEBSOCKET {socket.url}")
            # Do not connect to the HMR server (or any external socket).
            # Playwright holds a synthetic socket open without forwarding traffic.

        context.route("**/*", route_request)
        context.route_web_socket("**/*", route_socket)
        page.goto(args.url)
        stream = page.get_by_label("会话事件流", exact=True)
        expect(stream).to_be_visible(timeout=20000)
        thought = page.locator('[data-item-key="42:i:live-thought"]')
        expect(thought).to_be_visible(timeout=15000)
        thought.get_by_role("button").click()
        expect(thought.locator(".think-line__body")).to_be_visible()
        thought.evaluate("el => el.dataset.fixtureIdentity = 'same-node'")
        fixture["draft"]["text"] += "\n流式新增正文"
        fixture["draft"]["version"] = 2
        expect(thought).to_contain_text("流式新增正文", timeout=8000)
        add("thinking", 31, detail=fixture["draft"]["text"], metadata={"item_id": "live-thought"})
        # Return a stale preview alongside the durable item: it must not duplicate.
        expect(thought.locator(".think-line__body")).to_contain_text("流式新增正文", timeout=8000)
        expect(thought.locator(".think-line__dot")).to_have_count(0, timeout=8000)
        page.wait_for_function("document.querySelectorAll('[data-item-key=\"42:i:live-thought\"]').length===1")
        assert thought.get_attribute("data-fixture-identity") == "same-node"
        assert thought.get_by_role("button").get_attribute("aria-expanded") == "true"
        fixture["draft"] = None

        add("tool_use", 31, tool="Bash", tool_use_id="running-tool", detail='{"command":"fixture only"}')
        expect(stream).to_contain_text("fixture only", timeout=8000)
        add("intercept_request", 31, detail=json.dumps({"pending_id": 7, "tool": "FixtureTool", "input": {"example": True}}))
        approval = page.locator(".approval-card")
        expect(approval).to_be_visible(timeout=8000)
        expect(approval.get_by_role("button", name="允许", exact=True)).to_be_enabled(timeout=8000)
        fixture["approval"] = "timeout"
        expect(approval).to_contain_text("已超时", timeout=8000)
        assert approval.get_by_role("button", name="允许", exact=True).count() == 0

        composer = page.get_by_label("消息", exact=True)
        composer.fill("补充只读要求")
        page.get_by_label("插队发送（下一工具边界送达）", exact=True).click()
        expect(stream).to_contain_text("已送达", timeout=8000)
        assert fixture["posts"][-1]["insert"] == "steer"
        add("user", 31, detail="<task-notification>\n<status>done</status><summary>合成子代理结果</summary>\n</task-notification>", metadata={"origin": "delegation"})
        expect(stream).to_contain_text("合成子代理结果", timeout=8000)
        assert page.locator("[data-turn-id]").count() > 0

        # A wheel-up detaches before the next content poll. New output must not pin.
        stream.hover()
        page.mouse.wheel(0, -700)
        expect(page.get_by_role("button", name="回到底部 ↓", exact=True)).to_be_visible(timeout=8000)
        page.wait_for_function("document.querySelector('.stream').scrollTop < document.querySelector('.stream').scrollHeight-document.querySelector('.stream').clientHeight-100")
        previous = stream.evaluate("el => el.scrollTop")
        fixture["draft"] = {"kind": "text", "text": "输出增长\n" * 300, "item_id": "live-answer", "revision": 31, "version": 3}
        page.wait_for_function("document.querySelector('.composer-input') !== null")
        # Poll completion gives an observable checkpoint rather than a fixed sleep.
        with page.expect_response(lambda response: "/messages?since=" in response.url and response.status == 200):
            pass
        assert stream.evaluate("el => el.scrollTop") <= previous + 80
        # A rail width reflow may change line wrapping, never the reading right.
        page.set_viewport_size({"width": 1280, "height": 1000})
        expect(page.get_by_role("button", name="回到底部 ↓", exact=True)).to_be_visible()
        with page.expect_response(lambda response: "/messages?since=" in response.url and response.status == 200):
            pass
        assert stream.evaluate("el => el.scrollTop") <= previous + 80
        page.set_viewport_size({"width": 1440, "height": 1000})
        jump = page.get_by_role("button", name="回到底部 ↓", exact=True)
        jump.click()
        page.wait_for_function("Math.abs(document.querySelector('.stream').scrollHeight-document.querySelector('.stream').clientHeight-document.querySelector('.stream').scrollTop)<25")
        page.screenshot(path=str(out / "transcript-running.png"), full_page=True)

        add("tool_result", 31, tool="Bash", tool_use_id="running-tool", detail="合成工具失败的完整原因\n诊断末行", is_error=True)
        add("result", 31, detail="## 验收完成\n\n```text\n完整最终正文\n```", metadata={"item_id": "live-answer", "status": "completed"})
        fixture["draft"] = None
        fixture["running"] = False
        expect(stream).to_contain_text("完整最终正文", timeout=8000)
        expect(stream).to_contain_text("合成工具失败", timeout=8000)
        expect(page.get_by_label("发送消息", exact=True)).to_be_visible(timeout=8000)
        fixture["fail_send"] = True
        composer.fill("这份草稿必须保留")
        page.get_by_label("发送消息", exact=True).click()
        expect(page.get_by_role("alert")).to_contain_text("合成发送失败", timeout=8000)
        expect(composer).to_have_value("这份草稿必须保留")
        page.screenshot(path=str(out / "transcript-finished.png"), full_page=True)
        fixture["fail_send"] = False
        # Rollback must reset the cursor and return the removed input as a draft.
        current = page.locator("[data-turn-id]").filter(has_text="测试交错过程与稳定节点")
        current.get_by_role("button", name="回滚到这条消息之前", exact=True).first.click()
        rollback = page.get_by_role("dialog")
        expect(rollback).to_be_visible()
        rollback.get_by_role("button", name="仅撤回消息，保留文件改动", exact=True).click()
        expect(page.get_by_label("消息", exact=True)).to_have_value("测试交错过程与稳定节点", timeout=8000)
        expect(stream).not_to_contain_text("完整最终正文", timeout=8000)
        checks.extend(["stable thought DOM/disclosure", "preview+commit dedup", "approval timeout", "steer delivery",
                       "delegation notice", "wheel-up/reflow reading position", "jump to bottom", "send failure retains draft", "rollback resets cursor"])

        def screenshot_ui(name):
            # Record local clipping as well as document overflow: overflow:hidden
            # on the app can conceal inaccessible controls from a page-width check.
            observation = page.evaluate("""() => {
              const width = innerWidth;
              const clipped = [...document.querySelectorAll('main button, [role="dialog"] button, .traj-list')]
                .filter(el => el.getClientRects().length && getComputedStyle(el).visibility !== 'hidden')
                .filter(el => { const r = el.getBoundingClientRect(); return r.left < -1 || r.right > width + 1; })
                .map(el => ({label: el.getAttribute('aria-label') || el.textContent.trim().slice(0, 60),
                             left: Math.round(el.getBoundingClientRect().left), right: Math.round(el.getBoundingClientRect().right)}));
              return {width, height: innerHeight, theme: document.documentElement.dataset.theme,
                background: getComputedStyle(document.body).backgroundColor,
                document_width: document.documentElement.scrollWidth, clipped_controls: clipped};
            }""")
            ui_observations.append({"screenshot": name + ".png", **observation})
            page.screenshot(path=str(out / (name + ".png")), full_page=True)

        page.get_by_role("tab", name="轨迹", exact=True).click()
        trajectory = page.locator(".traj")
        expect(trajectory.get_by_role("button", name="合成历史工具结果定位", exact=False)).to_be_visible()
        locate = trajectory.get_by_role("button", name="在对话中定位", exact=True)
        for label, reason in [("系统投影", "没有有效的活动 ID"), ("零 ID", "没有有效的活动 ID"),
                              ("字符串 ID", "没有有效的活动 ID"), ("用量", "没有可显示的对话行"),
                              ("权限策略", "没有可显示的对话行"), ("turn_started", "没有可显示的对话行"),
                              ("子代理行", "子代理活动不属于主对话事件流")]:
            trajectory.locator(".traj-row").filter(has=page.locator(".traj-label", has_text=re.compile("^" + re.escape(label) + "$"))).click()
            expect(locate).to_be_disabled()
            expect(trajectory.locator(".traj-detail")).to_contain_text(reason)
        assert not fixture["history_requests"]
        checks.append("trajectory disables projection/zero/string IDs, usage/permission/boundary and child rows")

        trajectory.locator(".traj-row").filter(has_text="合成历史工具结果定位").click()
        expect(locate).to_be_enabled()
        fixture["fail_history"] = True
        locate.click()
        expect(trajectory.get_by_role("alert")).to_contain_text("虚构历史分页暂不可用")
        expect(page.get_by_role("tab", name="轨迹", exact=True)).to_have_attribute("aria-selected", "true")
        screenshot_ui("trajectory-history-error")
        fixture["fail_history"] = False
        trajectory.get_by_role("button", name="重试定位", exact=True).click()
        expect(stream).to_be_visible()
        located = stream.locator(".tool-call-wrap").filter(has_text="诊断定位末行" if "诊断定位末行" in target["detail"] else "完整工具输出")
        expect(located).to_have_count(1, timeout=10000)
        expect(located).to_be_focused(timeout=10000)
        expect(located.get_by_role("button").first).to_have_attribute("aria-expanded", "true")
        expect(located).to_contain_text(target["detail"].strip())
        # Its owning turn, not merely a matching revision, must be visible.
        expect(located.locator("xpath=ancestor::*[@data-turn-id][1]")).to_contain_text("历史输入 2")
        history = fixture["history_requests"]
        assert len(history) == 4 and "before" not in history[1] and "before" in history[2] and "before" in history[3], history
        assert int(history[2]["before"][0]) > int(history[3]["before"][0]) > target["seq"], history
        checks.append("trajectory activity_id reverse-pages three batches, retries 503, expands folds and focuses exact historical result")
        screenshot_ui("trajectory-located")
        with page.expect_response(lambda response: "/messages?since=" in response.url and response.status == 200):
            pass
        expect(located).to_be_focused()
        expect(located).to_be_in_viewport()
        checks.append("located historical activity remains visible after live poll")

        page.get_by_role("tab", name="轨迹", exact=True).click()
        trajectory.locator(".traj-row").filter(has_text="已删除的合成活动").click()
        locate.click()
        expect(trajectory.get_by_role("alert")).to_contain_text("未找到该活动，可能已回滚或删除")
        expect(page.get_by_role("tab", name="轨迹", exact=True)).to_have_attribute("aria-selected", "true")
        checks.append("missing trajectory activity reports an actionable error without switching views")

        # Follow the real OS-theme listener, rather than forcing the DOM attribute.
        page.emulate_media(color_scheme="dark")
        expect(page.locator("html")).to_have_attribute("data-theme", "dark")
        page.set_viewport_size({"width": 390, "height": 844})
        # The previous selection's detail now overlays the list; close it the way
        # an operator would before picking another row.
        trajectory.get_by_label("关闭详情", exact=True).click()
        trajectory.locator(".traj-row").filter(has_text="合成历史工具结果定位").click()
        # At phone width the detail overlays the list (a close button returns),
        # and the header wraps rather than clipping its controls off-screen.
        expect(page.locator(".traj-detail")).to_be_visible()
        expect(trajectory.get_by_label("关闭详情", exact=True)).to_be_in_viewport()
        screenshot_ui("trajectory-narrow-dark")
        trajectory.get_by_label("关闭详情", exact=True).click()
        expect(page.locator(".traj-detail")).to_have_count(0)
        expect(trajectory.get_by_role("button", name="隐藏工具", exact=True)).to_be_in_viewport()
        expect(trajectory.get_by_label("刷新", exact=True)).to_be_in_viewport()
        expect(trajectory.locator(".traj-list")).to_be_visible()
        screenshot_ui("trajectory-narrow-list-dark")
        assert not ui_observations[-1]["clipped_controls"], ui_observations[-1]
        checks.append("narrow trajectory detail overlays with close, header controls wrap and stay in viewport")
        page.set_viewport_size({"width": 1440, "height": 1000})
        screenshot_ui("trajectory-wide-dark")

        page.get_by_role("tab", name="发现", exact=True).click()
        row = page.locator(".findings-row").filter(has_text=finding["name"])
        expect(row).to_contain_text("对话 #42")
        row.click()
        expect(page.get_by_text("尚未绑定流量证据。", exact=False)).to_be_visible()
        expect(page.get_by_text("虚构验收报告", exact=True)).to_be_visible()
        screenshot_ui("finding-wide-dark")
        fixture["fail_traffic_list"] = True
        page.get_by_role("button", name="选择并绑定真实流量", exact=True).click()
        picker = page.get_by_role("dialog")
        expect(picker).to_contain_text("仅选择已有捕获记录，不会发送或重放请求")
        expect(picker).to_contain_text("虚构捕获列表暂不可用")
        expect(picker.get_by_role("button", name="核对绑定清单", exact=True)).to_be_disabled()
        assert not fixture["bind_posts"]
        fixture["fail_traffic_list"] = False
        picker.get_by_role("button", name="重试", exact=True).click()
        traffic_row = picker.locator(".traffic-row").filter(has_text=exchange["url"])
        expect(traffic_row).to_be_visible()
        fixture["fail_preview"] = True
        traffic_row.click()
        expect(picker.get_by_role("alert")).to_contain_text("虚构流量预览暂不可用")
        expect(picker.get_by_role("button", name="选择此流量", exact=True)).to_be_disabled()
        assert not fixture["bind_posts"]
        screenshot_ui("traffic-preview-error-dark")
        fixture["fail_preview"] = False
        picker.get_by_role("button", name="重试预览", exact=True).click()
        expect(picker).to_contain_text("X-Fixture: not-real")
        expect(picker).to_contain_text("SYNTHETIC RESPONSE - NOT REAL TRAFFIC")
        picker.get_by_role("button", name="选择此流量", exact=True).click()
        picker.get_by_role("button", name="选择此流量", exact=True).click()
        expect(picker).to_contain_text("待绑定 1 条")
        assert len(fixture["preview_requests"]) == 2
        checks.append("finding attribution, traffic list retry, preview failure disables pick, preview retry and selection dedup")

        role = picker.get_by_role("combobox", name=f"流量 {exchange['id']} 用途", exact=True)
        role.click()
        page.get_by_role("option", name="证明 · 展示漏洞复现", exact=True).click()
        note = picker.get_by_label(f"流量 {exchange['id']} 说明", exact=True)
        note.fill("完全虚构的证明说明；不会重放请求")
        picker.get_by_role("button", name="核对绑定清单", exact=True).click()
        expect(picker).to_contain_text("确认将上述 1 条真实流量")
        assert not fixture["bind_posts"], "The review step must not submit a binding"
        fixture["fail_bind"] = True
        picker.get_by_role("button", name="确认绑定", exact=True).click()
        expect(picker.get_by_role("alert")).to_contain_text("虚构绑定存储暂不可用")
        expect(role).to_contain_text("证明")
        expect(note).to_have_value("完全虚构的证明说明；不会重放请求")
        expect(picker).to_contain_text("待绑定 1 条")
        assert not fixture["bindings"] and fixture["version"] == 0
        screenshot_ui("traffic-binding-error-dark")

        page.set_viewport_size({"width": 390, "height": 844})
        expect(page.locator("html")).to_have_attribute("data-theme", "dark")
        screenshot_ui("traffic-binding-narrow-dark")
        # Exercise the portaled themed selector with the phone viewport too.
        role.click()
        expect(page.get_by_role("listbox", name=f"流量 {exchange['id']} 用途")).to_be_in_viewport()
        page.get_by_role("option", name="证明 · 展示漏洞复现", exact=True).click()
        # Selecting the same value does not invalidate the review/failed state.
        retry_bind = picker.get_by_role("button", name="重试确认绑定", exact=True)
        retry_bind.scroll_into_view_if_needed()
        expect(retry_bind).to_be_in_viewport()
        fixture["fail_bind"] = False
        retry_bind.click()
        expect(picker).not_to_be_visible()
        expect(page.get_by_text("流量绑定（1 条） · 版本 1", exact=True)).to_be_visible()
        expected_payload = {"traffic_refs": [{"traffic_id": exchange["id"], "role": "proof", "note": "完全虚构的证明说明；不会重放请求"}]}
        assert fixture["bind_posts"] == [expected_payload, expected_payload], fixture["bind_posts"]
        expect(page.get_by_text("报告已过期：证据在报告生成后有更新，结论以最新证据为准。", exact=True)).to_be_visible()
        expect(page.get_by_text("证据版本已变更，现有报告可能过期，请按最新证据重新核对。", exact=True)).to_be_visible()
        binding = page.locator(".cap-row").filter(has_text="完全虚构的证明说明；不会重放请求")
        expect(binding).to_contain_text(exchange["url"])
        expect(binding).to_contain_text("proof")
        checks.append("binding review does not POST; 503 retains refs/role/note; narrow dark retry submits identical payload and refreshes snapshot/version/stale report")
        screenshot_ui("finding-bound-narrow-dark")

        # Reopening must reset pending selection; cancel is side-effect-free.
        page.get_by_role("button", name="选择并绑定真实流量", exact=True).click()
        expect(picker).to_contain_text("待绑定 0 条")
        expect(picker.get_by_role("button", name="核对绑定清单", exact=True)).to_be_disabled()
        picker.get_by_role("button", name="取消", exact=True).click()
        assert len(fixture["bind_posts"]) == 2
        page.get_by_role("tab", name="对话", exact=True).click()
        expect(stream).to_be_visible()
        expect(page.get_by_label("消息", exact=True)).to_have_value("测试交错过程与稳定节点")
        screenshot_ui("transcript-narrow-dark")
        page.get_by_role("button", name="打开侧栏", exact=True).click()
        expect(page.locator(".rail--mobile-open")).to_be_visible()
        screenshot_ui("sidebar-narrow-dark")
        page.get_by_role("button", name="关闭侧栏", exact=True).click()
        expect(page.locator(".rail--mobile-open")).to_have_count(0)
        checks.append("390px dark transcript/composer, mobile drawer open/close, picker reset/cancel and portaled role selector")
        page.emulate_media(color_scheme="light")
        expect(page.locator("html")).to_have_attribute("data-theme", "light")
        screenshot_ui("transcript-narrow-light")
        checks.append("OS light/dark theme listener flips tokens without reload")
        assert not errors, errors
        assert not unexpected, unexpected
    print(json.dumps(report, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
