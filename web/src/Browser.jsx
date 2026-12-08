import { useCallback, useEffect, useState } from "react";
import { Badge, Box, Button, Code, Flex, IconButton, ScrollArea, Separator, Text, Tooltip } from "./ui.jsx";
import { Camera, Monitor, RefreshCw, X } from "lucide-react";
import { authedFetch, errorText } from "./lib/auth.js";

/* 浏览器 / F12 面（ADR-0007 后）：
 *   GET /api/harness/browser   configured/enabled/npx/ready + devtools 状态
 *
 * 旧的按任务会话管理器（sessions/restart/tabs/shot 端点）随任务运行时一并
 * 移除：对话的浏览器工具走 MCP 工具面（mcp__browser__*），由 agent 直接调用，
 * 没有控制台侧的会话/标签模型可渲染——界面只展示后端真实给得出状态，不画
 * 假的会话与标签控件。截图同样经 MCP 工具结果回传，不再有内容寻址图床。 */

async function api(path, init) {
  const r = await authedFetch(path, { credentials: "include", ...(init || {}) });
  if (!r.ok) throw new Error(await errorText(r));
  return r.json();
}

const stateTone = (v) => {
  if (!v) return "gray";
  if (v === "live") return "green";
  if (String(v).startsWith("broken")) return "red";
  return "amber";
};

export default function Browser({ taskId, onClose }) {
  const [status, setStatus] = useState(null);
  const [err, setErr] = useState("");

  const load = useCallback(async () => {
    if (!taskId) { setStatus(null); return; }
    try {
      const st = await api(`/api/harness/browser?task=${encodeURIComponent(taskId)}`);
      setStatus(st);
      setErr("");
    } catch (e) { setErr(e.message); }
  }, [taskId]);

  useEffect(() => { load(); }, [load]);

  const head = (
    <Flex align="center" gap="1" px="2" py="1" style={{ borderBottom: "1px solid var(--c-divider)" }}>
      <Monitor size={13} />
      <Text size="1" weight="medium">浏览器</Text>
      <Box style={{ marginLeft: "auto" }} />
      {taskId ? (
        <Tooltip content="刷新">
          <IconButton size="1" variant="ghost" aria-label="刷新浏览器状态" onClick={load}>
            <RefreshCw size={12} />
          </IconButton>
        </Tooltip>
      ) : null}
      <Tooltip content="关闭">
        <IconButton size="1" variant="ghost" aria-label="关闭浏览器面板" onClick={onClose}><X size={13} /></IconButton>
      </Tooltip>
    </Flex>
  );

  if (!taskId) {
    return (
      <div className="subpanel">
        {head}
        <Box px="3" py="3"><Text size="1" color="gray">先选择一个对话——浏览器状态是按对话查看的。</Text></Box>
      </div>
    );
  }

  const devtools = status?.devtools || {};
  const cerrs = status?.console_errors || [];
  const recent = status?.recent || [];

  return (
    <div className="subpanel">
      {head}

      {err ? (
        <Box px="3" py="2">
          <Text size="1" color="red">{err} <Button size="1" variant="soft" onClick={load}>重试</Button></Text>
        </Box>
      ) : null}

      {/* 就绪横幅：每个原因一句话，不合并成一个"不可用" */}
      {status && !status.configured ? (
        <Box px="3" py="2"><Text size="1" color="amber">{status.hint}</Text></Box>
      ) : null}
      {status?.configured && status.hint ? (
        <Box px="3" py="2"><Text size="1" color={status.ready ? "gray" : "amber"}>{status.hint}</Text></Box>
      ) : null}
      {status?.npx && !status.npx.found ? (
        <Box px="3" py="1"><Text size="1" color="red">找不到 npx：Playwright / DevTools MCP 都需要 Node。</Text></Box>
      ) : null}

      <ScrollArea style={{ flex: 1, minHeight: 0 }}>
        <Box px="3" py="2">
          <Text size="1" weight="medium" style={{ display: "block", marginBottom: 2 }}>MCP 服务器</Text>
          <Flex align="center" gap="2" py="1">
            <Monitor size={12} style={{ color: "var(--c-ink-4)" }} />
            <Text size="1">Playwright（browser）</Text>
            <Box style={{ marginLeft: "auto" }} />
            <Badge size="1" variant="soft" color={status?.enabled ? "green" : "gray"}>
              {!status ? "…" : status.enabled ? `已启用 · ${status.tools_cached || 0} 工具已缓存` : "未启用"}
            </Badge>
          </Flex>
          <Flex align="center" gap="2" py="1">
            <Camera size={12} style={{ color: "var(--c-ink-4)" }} />
            <Text size="1">DevTools（F12）</Text>
            <Box style={{ marginLeft: "auto" }} />
            <Badge size="1" variant="soft" color={devtools.ready ? "green" : "gray"}>
              {!status ? "…" : devtools.configured ? (devtools.ready ? "已连通" : "已登记未连通") : "未配置"}
            </Badge>
          </Flex>
          <Text size="1" color="gray" style={{ display: "block", marginTop: 6, lineHeight: 1.6 }}>
            对话的浏览器工具经 MCP 工具面（mcp__browser__*）直接调用，服务端断线时下一次工具调用会自动重连。
            截图经工具结果回传，不再有控制台侧的会话与标签管理。
          </Text>

          <Separator size="4" style={{ margin: "12px 0" }} />

          <Text size="1" weight="medium" style={{ display: "block", marginBottom: 4 }}>
            DevTools（F12）
          </Text>
          {status?.f12_hint ? (
            <Text size="1" color="amber" style={{ display: "block", marginBottom: 8, lineHeight: 1.6 }}>
              {status.f12_hint}
            </Text>
          ) : null}

          <Text size="1" weight="medium" style={{ display: "block", marginBottom: 4 }}>
            Console 错误（{cerrs.length}）
          </Text>
          {cerrs.length ? cerrs.map((c) => (
            <div key={c.id} className="console-row">
              <Badge size="1" variant="soft" color={c.level === "error" ? "red" : "amber"}>{c.level || "log"}</Badge>
              <span className="console-text">{c.text}</span>
            </div>
          )) : (
            <Text size="1" color="gray">
              还没有抓到 console 错误。agent 用 list_console_messages 读到的错误会出现在这里。
            </Text>
          )}
          {status?.console_errors_unparsed ? (
            <Text size="1" color="gray" style={{ display: "block", marginTop: 6 }}>
              另有 {status.console_errors_unparsed} 条工具输出无法结构化解析——原文见下面的最近动作。
            </Text>
          ) : null}

          <Separator size="4" style={{ margin: "12px 0" }} />

          <Text size="1" weight="medium" style={{ display: "block", marginBottom: 4 }}>
            最近浏览器动作（{recent.length}）
          </Text>
          {recent.length ? recent.map((r) => (
            <Flex key={r.id} align="center" gap="2" py="1">
              <Badge size="1" variant="soft" color={r.tool.includes("chrome-devtools") ? "violet" : "blue"}>
                {r.tool.replace(/^mcp__/, "").replace("__", " · ")}
              </Badge>
              <Text size="1" color="gray" truncate title={r.summary}>{r.summary}</Text>
            </Flex>
          )) : (
            <Text size="1" color="gray">agent 还没用过浏览器工具。</Text>
          )}
          <Text size="1" color="gray" style={{ display: "block", marginTop: 8, lineHeight: 1.6 }}>
            完整 network 面板不在这个版本里：后端只把 chrome-devtools 的输出按 console 级别解析，
            没有产出结构化的请求/响应表。逐条看请用上面对应动作的原文（事件流里同样可见）。
          </Text>
        </Box>
      </ScrollArea>
    </div>
  );
}
