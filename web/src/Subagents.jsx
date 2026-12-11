import { authedFetch, errorText } from "./lib/auth.js";
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Badge, Box, Button, Card, Code, Flex, IconButton, ScrollArea, Separator, Text, Tooltip } from "./ui.jsx";
import { motion } from "motion/react";
import { ArrowLeft, ChevronRight, Copy, Loader2, RefreshCw, Square, Users, Wrench, X, XCircle } from "lucide-react";
import { toast } from "./toast.jsx";
import ThinkingLine from "./ThinkingLine.jsx";
import { useDisclosure } from "./hooks/useDisclosure.js";
import { readScrollMemory, writeScrollMemory } from "./lib/scroll.js";

/* 子代理侧栏 —— 按 Zcode 桌面端（packages/tui/src/app-sidebar-subagents.tsx /
 * app-subagent-view.tsx / app-subagents.ts）重做：
 *   · 目录分「运行中 / 已结束」两区；已结束折叠并展示计数，列表项两行
 *     （标题 / 类型·状态·耗时），运行中的后台委派可单独停止；
 *   · 点进一个子代理换成只读明细：返回、标题+状态、只读标记、加载/错误重试/
 *     空态，以及 live 流按末尾追加；
 *   · 数据控制器与视图分离：目录与明细各一个 hook，按 epoch 丢弃陈旧响应；
 *     生命周期只由数据决定，父轮次/父工具完成不终止子代理；
 *   · 没有事件流可订阅（后端是轮询），沿用 2s/4s 目录轮询与 1.5s 选中的
 *     运行中明细轮询；明细滚动按 OpenTUI stickyScroll(bottom) 语义实现
 *     （默认跟随、手动偏离即脱离、触底恢复，见 stickRef/lastScrollTop）。
 *
 * 触发时机（读代码得出的，不是猜的）：
 *   · HARNESS 模式下没有 worker 池；派不派子代理由模型自己判断（Agent 工具）
 *   · 子代理定义里不含 Agent 工具 → 不会再派第三代（深度守卫见 agent/harness.go）
 *   · 每个子代理有自己的 10 分钟预算，父轮次被取消不会连带杀掉已在跑的子代理
 *
 * 数据：
 *   GET /api/harness/workers/{id}            → 去重后的委派列表（含 agent_id、耗时）
 *   GET /api/harness/subagent/{agent}?conv=N → 该子代理的步骤（来自磁盘 sidechain）
 */

async function jget(path) {
  const r = await authedFetch(path);
  if (!r.ok) throw new Error(await errorText(r));
  return r.json();
}

function fmtDuration(ms) {
  if (!ms || ms < 0) return "—";
  const s = Math.round(ms / 1000);
  if (s < 60) return `${s}秒`;
  const m = Math.floor(s / 60), rs = s % 60;
  if (m < 60) return `${m}分${rs}秒`;
  return `${Math.floor(m / 60)}小时${m % 60}分`;
}

const hhmmss = (ts) => {
  if (!ts) return "";
  const d = new Date(ts);
  return Number.isNaN(d.getTime()) ? "" : d.toTimeString().slice(0, 8);
};

function copyText(t) {
  navigator.clipboard?.writeText(t).then(() => toast.success("已复制"), () => toast.error("复制失败"));
}

const STATE = {
  running: { label: "运行中", color: "amber" },
  done: { label: "已完成", color: "green" },
  error: { label: "失败", color: "red" },
  interrupted: { label: "重启中断·待恢复", color: "amber" },
};

const AGENT_LABEL = { recon: "侦察", verify: "验证", general: "通用", explore: "侦察" };

const stateOf = (r) => STATE[r?.state] || STATE.running;
const typeLabel = (r) => AGENT_LABEL[r?.agent_type] || r?.agent_type || "子代理";

// 列表标题：提示词首行（截断），没有提示词回落类型名。
function rowTitle(r) {
  const first = String(r?.prompt || "").split("\n").map((s) => s.trim()).find(Boolean);
  if (!first) return typeLabel(r);
  return first.length > 60 ? first.slice(0, 60) + "…" : first;
}

/* ── 目录数据控制器 ─────────────────────────────────────────────────────── */
/* epoch 在会话切换与卸载时递增，晚到的旧响应直接丢弃（Zcode 同款约束：
 * 陈旧加载不得覆盖新会话的目录）。 */
function useSubagentDirectory(convId, live) {
  const [rows, setRows] = useState(null); // null = 未加载
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const epoch = useRef(0);
  const alive = useRef(true);

  const load = useCallback(async (silent) => {
    if (!convId) { setRows([]); return; }
    const mine = epoch.current;
    if (!silent) setBusy(true);
    try {
      const d = await jget(`/api/harness/workers/${encodeURIComponent(convId)}`);
      if (!alive.current || mine !== epoch.current) return;
      setRows(Array.isArray(d.delegations) ? d.delegations : []);
      setErr("");
    } catch (e) {
      if (!alive.current || mine !== epoch.current) return;
      setErr(e.message || "无法加载子智能体");
      if (!silent) setRows(null);
    } finally {
      if (alive.current && mine === epoch.current && !silent) setBusy(false);
    }
  }, [convId]);

  useEffect(() => {
    alive.current = true;
    epoch.current += 1;
    setRows(null); setErr("");
    load(false);
    return () => { alive.current = false; epoch.current += 1; };
  }, [load]);

  // 有子代理在跑、或主事件流还在跑时轮询；都停下就不再打扰后端。
  // 看明细时也继续刷新目录（不重置选中），明细状态与实时预览才能跟上。
  const anyRunning = (rows || []).some((r) => r.state === "running");
  useEffect(() => {
    if (!convId) return;
    if (!anyRunning && live !== "streaming" && live !== "connecting") return;
    const t = setInterval(() => load(true), anyRunning ? 2000 : 4000);
    return () => clearInterval(t);
  }, [convId, anyRunning, live, load]);

  return { rows, err, busy, anyRunning, reload: load };
}

/* ── 明细数据控制器 ─────────────────────────────────────────────────────── */
/* 每次请求递增 epoch，只应用最新一次的结果；silent 轮询不碰 loading/错误。 */
function useSubagentDetail(convId) {
  const [detail, setDetail] = useState(null); // {steps, note}
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const epoch = useRef(0);

  const load = useCallback(async (row, { silent = false, clear = false } = {}) => {
    if (!row || (!row.agent_id && !row.delegation_id)) return;
    const mine = ++epoch.current;
    if (!silent) {
      setErr(""); setBusy(true);
      if (clear) setDetail(null);
    }
    try {
      // Live rows are read from the registry (no sidechain yet); finished rows
      // read their sidechain transcript. Both accept the same endpoint.
      const d = await jget(`/api/harness/subagent/${encodeURIComponent(row.agent_id || row.delegation_id)}?conv=${encodeURIComponent(convId)}&delegation=${encodeURIComponent(row.delegation_id || "")}`);
      if (mine !== epoch.current) return;
      setDetail(d);
    } catch (e) {
      if (mine !== epoch.current) return;
      if (!silent) setErr(e.message || "无法加载子代理明细");
    } finally {
      if (mine === epoch.current && !silent) setBusy(false);
    }
  }, [convId]);

  return { detail, err, busy, load };
}

/* ── 容器 ───────────────────────────────────────────────────────────────── */
export default function Subagents({ convId, live, thinkingOpen = false, onClose, onOpenSubagentDetail, initialAgentId, initialDelegationId }) {
  const [sel, setSel] = useState(null); // 选中的委派（明细模式）
  const [endedOpen, setEndedOpen] = useState(false); // 「已结束」分区折叠
  const [insertText, setInsertText] = useState(""); // 向运行中子代理插队的草稿
  const [insertBusy, setInsertBusy] = useState(false);
  const { rows, err, busy, reload } = useSubagentDirectory(convId, live);
  const { detail, err: detailErr, busy: detailBusy, load: loadDetail } = useSubagentDetail(convId);
  // 选中条目以目录里的最新版本为准（状态/实时字段会随轮询更新）；目录里找不到
  // 时回落到 sel 本身。必须在任何引用它的 hook 之前计算（依赖数组会先求值）。
  const selRow = (rows || []).find((r) => r.delegation_id && r.delegation_id === sel?.delegation_id) || sel;

  // 明细滚动语义（结合 Zcode 与实机体验）：
  //   · 打开/切换子代理：优先恢复该 child 自己的阅读位置；没有记忆时，运行中
  //     定位到底部并跟随，已完成则停在顶部，不强制把旧结果拉到底；
  //   · 子代理完成瞬间：只有原本就在跟随时才定位一次；用户已上滚阅读历史时
  //     不抢位置；
  //   · 任意手动滚动离开底部立即脱离；用户自己滚回真正底部（≤2px）恢复跟随。
  // 程序化滚动以 lastScrollTop 回声过滤（对应 OpenTUI 的 _isApplyingStickyScroll）。
  const scrollRef = useRef(null);
  const stickRef = useRef(true);
  const pendingOpen = useRef(false);
  const justCompleted = useRef(false);
  const prevState = useRef(null);
  const lastScrollTop = useRef(0);
  const openTarget = useRef(null);
  const atBottom = (el) => el.scrollHeight - el.scrollTop - el.clientHeight <= 2;
  const memoryKey = useCallback((row) => (
    row ? `subagent:${convId}:${row.delegation_id || row.agent_id || ""}` : ""
  ), [convId]);
  // 先检测 running → 完成 的跃迁，滚动 effect 才好在同一次提交里做“完成定位”。
  useLayoutEffect(() => {
    if (prevState.current === "running" && selRow?.state !== "running") justCompleted.current = true;
    prevState.current = selRow?.state ?? null;
  }, [selRow?.state]);
  // 切换 child 时只恢复该 child 的记忆；没有记忆就按状态决定初始位置。
  useLayoutEffect(() => {
    const saved = readScrollMemory(memoryKey(sel));
    openTarget.current = saved || null;
    stickRef.current = saved ? saved.atBottom : true;
    lastScrollTop.current = 0;
  }, [sel?.delegation_id, sel?.agent_id, memoryKey]);
  // 滚动必须跟着 DOM 提交走：useEffect 晚于绘制，rAF 也可能赶在 React 提交
  // 之前读到旧 scrollHeight。useLayoutEffect 在提交后、绘制前执行，此时新行
  // 已经在 DOM 里；滚完立刻同步 lastScrollTop，让 scroll 事件回声直接 return。
  useLayoutEffect(() => {
    if (!sel) return;
    const el = scrollRef.current;
    if (!el) return;
    if (pendingOpen.current) {
      if (!detail && !detailErr) return; // 打开的一帧还没有正文，等它就位再定位
      const saved = openTarget.current;
      const running = selRow?.state === "running";
      if (saved) {
        const max = Math.max(0, el.scrollHeight - el.clientHeight);
        el.scrollTop = saved.atBottom ? el.scrollHeight : Math.min(saved.scrollTop, max);
        stickRef.current = running && saved.atBottom;
      } else if (running) {
        el.scrollTop = el.scrollHeight;
        stickRef.current = true;
      } else {
        el.scrollTop = 0;
        stickRef.current = false;
      }
      lastScrollTop.current = el.scrollTop;
      pendingOpen.current = false;
      openTarget.current = null;
      writeScrollMemory(memoryKey(selRow), { scrollTop: el.scrollTop, atBottom: atBottom(el) });
      return;
    }
    if (justCompleted.current) {
      // 跟随中的操作者期待看到最后结果；已经手动偏离的人不该被拽回底部。
      if (stickRef.current) {
        el.scrollTop = el.scrollHeight;
        lastScrollTop.current = el.scrollTop;
        writeScrollMemory(memoryKey(selRow), { scrollTop: el.scrollTop, atBottom: true });
      }
      stickRef.current = false;
      justCompleted.current = false;
      return;
    }
    if (!stickRef.current) return;
    if (selRow?.state !== "running") return; // 结束后的轮询更新不再强制滚底
    el.scrollTop = el.scrollHeight;
    lastScrollTop.current = el.scrollTop;
  }, [detail, detailErr, sel, rows, memoryKey, selRow?.state]);
  const onDetailWheel = (e) => {
    if (!sel) return;
    if (e.deltaY < 0) { stickRef.current = false; return; }
    const el = scrollRef.current;
    if (e.deltaY > 0 && el && atBottom(el)) stickRef.current = true;
  };
  const onDetailScroll = () => {
    if (!sel) return;
    const el = scrollRef.current;
    if (!el) return;
    const top = el.scrollTop;
    if (top === lastScrollTop.current) return; // 程序化滚动的回声（effect 已同步记录位置）
    // 非程序化滚动：离开底部即手动状态，回到底部才复位。不依赖固定距离阈值：
    // 平滑滚动/拖滚动条每次只动几像素也要算数。
    stickRef.current = atBottom(el);
    lastScrollTop.current = top;
    writeScrollMemory(memoryKey(selRow), { scrollTop: top, atBottom: atBottom(el) });
  };

  // 进入明细：干净状态下加载；定位由 layout effect 在 detail 就位后执行一次
  // （pendingOpen）。运行中无记忆时贴底跟随；已完成无记忆时停在顶部，不强制贴底。
  const open = useCallback((row) => {
    if (!row?.agent_id && !row?.delegation_id) { setSel(row); return; }
    setSel(row);
    pendingOpen.current = true;
    prevState.current = row?.state ?? null;
    void loadDetail(row, { clear: true });
  }, [loadDetail]);

  // A dedicated SUBAGENT_DETAIL tab represents exactly one child: "back" must
  // close that tab (the tab strip then selects the neighbour), instead of
  // returning to a directory list inside a tab that is still titled after the
  // closed detail. In the shared list panel (no initial detail) the old
  // Zcode semantics stay: back restores the list and drops the selection.
  const detailTab = !!(initialAgentId || initialDelegationId);
  const back = useCallback(() => {
    const el = scrollRef.current;
    if (el && selRow) writeScrollMemory(memoryKey(selRow), { scrollTop: el.scrollTop, atBottom: atBottom(el) });
    if (detailTab && onClose) {
      onClose();
      return;
    }
    setSel(null);
    pendingOpen.current = false;
    justCompleted.current = false;
    lastScrollTop.current = 0;
    if (scrollRef.current) scrollRef.current.scrollTop = 0;
  }, [detailTab, onClose, memoryKey, selRow]);

  useEffect(() => { setSel(null); setEndedOpen(false); }, [convId]);

  // 详情标签页复用：挂载（或列表首次加载完成）后直接打开指定子代理，
  // 让标签页里的明细与面板内点开的完全同源（同一折叠与贴底语义）。
  const autoOpened = useRef(false);
  useEffect(() => {
    if (autoOpened.current || !initialAgentId || !rows) return;
    autoOpened.current = true;
    const row = (rows || []).find((r) => r.agent_id === initialAgentId
      && (!initialDelegationId || r.delegation_id === initialDelegationId))
      || { agent_id: initialAgentId, delegation_id: initialDelegationId || "", state: "running" };
    open(row);
  }, [rows, initialAgentId, initialDelegationId, open]);

  // 选中行还在跑时静默刷新明细，操作者不必刷新浏览器。
  useEffect(() => {
    if (!sel) return;
    const runningRow = (rows || []).find((r) => r.delegation_id && r.delegation_id === sel.delegation_id);
    if (!runningRow || runningRow.state !== "running") return;
    const t = setInterval(() => loadDetail(runningRow, { silent: true }), 1500);
    return () => clearInterval(t);
  }, [sel, rows, loadDetail]);

  const runningItems = (rows || []).filter((r) => r.state === "running");
  const endedItems = (rows || []).filter((r) => r.state !== "running");

  // 向运行中的子代理插队：指令入队，子代理在自己的下一个工具边界作为
  // user 消息收到；不重启它、不改它的上下文与工具集。
  async function insertInstruction() {
    const text = insertText.trim();
    const did = selRow?.delegation_id;
    if (!text || !did || insertBusy || selRow?.state !== "running") return;
    setInsertBusy(true);
    try {
      const r = await authedFetch(`/api/harness/delegations/${encodeURIComponent(convId)}/${encodeURIComponent(did)}/insert`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ text }),
      });
      if (!r.ok) throw new Error(await errorText(r));
      setInsertText("");
      toast.success("已排队：将在子代理的下一个工具边界送达");
      reload(true);
      void loadDetail(selRow, { silent: true });
    } catch (e) {
      toast.error("插队失败：" + e.message);
    } finally {
      setInsertBusy(false);
    }
  }

  // 后台委派可单独停止；同步委派随父轮次走，不在这里提供停止入口。
  async function stopDelegation(did) {
    try {
      const r = await authedFetch(`/api/harness/delegations/${encodeURIComponent(convId)}/${encodeURIComponent(did)}/stop`, { method: "POST" });
      if (!r.ok) throw new Error(await errorText(r));
      toast.success(`已停止后台委派 #${did}`);
      reload(true);
    } catch (e) { toast.error("停止失败：" + e.message); }
  }

  // 列表项点击：有外部回调（标签页系统）就开新标签页；否则面板内进明细。
  const pickRow = (row) => {
    if (!row?.agent_id) return;
    if (onOpenSubagentDetail) {
      onOpenSubagentDetail({
        agentId: row.agent_id,
        delegationId: row.delegation_id,
        name: rowTitle(row),
        prompt: row.prompt,
        state: row.state,
        duration_ms: row.duration_ms,
      });
    } else {
      open(row);
    }
  };

  return (
    <div className="subpanel">
      <Flex align="center" gap="2" px="3" py="2" style={{ borderBottom: "1px solid var(--c-divider)" }}>
        {sel ? (
          <>
            <Tooltip content={detailTab ? "关闭子代理详情标签" : "返回子代理列表"}>
              <IconButton size="1" variant="ghost" aria-label={detailTab ? "关闭子代理详情标签" : "返回子代理列表"} onClick={back}>
                <ArrowLeft size={13} />
              </IconButton>
            </Tooltip>
            <Text size="2" weight="medium" truncate title={rowTitle(selRow)} style={{ maxWidth: 150 }}>
              {rowTitle(selRow)}
            </Text>
            <Badge size="1" variant="soft" color={stateOf(selRow).color}>{stateOf(selRow).label}</Badge>
            {selRow?.pending_notes > 0 ? <Badge size="1" variant="soft" color="amber">待送达 {selRow.pending_notes}</Badge> : null}
            <Badge size="1" variant="outline">只读</Badge>
          </>
        ) : (
          <>
            <Users size={14} />
            <Text size="2" weight="medium">子智能体</Text>
            {runningItems.length ? <Badge size="1" variant="soft" color="amber">{runningItems.length} 进行中</Badge> : null}
          </>
        )}
        <Tooltip content="刷新">
          <IconButton size="1" variant="ghost" aria-label="刷新子智能体" style={{ marginLeft: "auto" }}
                      onClick={() => {
                        if (sel) void loadDetail(selRow);
                        else reload(false);
                      }}>
            <RefreshCw size={12} className={busy || detailBusy ? "spin" : ""} />
          </IconButton>
        </Tooltip>
        <Tooltip content="关闭">
          <IconButton size="1" variant="ghost" aria-label="关闭子代理面板" onClick={onClose}><X size={13} /></IconButton>
        </Tooltip>
      </Flex>

      {/* 主对话仍在跑：子代理的生命周期只由它自己的事实决定，父轮次结束不杀它。 */}
      {sel && (live === "streaming" || live === "connecting") ? (
        <Flex align="center" gap="2" px="3" py="1" style={{ borderBottom: "1px solid var(--c-divider)" }}>
          <Loader2 size={11} className="spin" color="var(--c-status-awaiting)" />
          <Text size="1" color="amber">主对话仍在运行；子代理状态只由它自己决定。</Text>
        </Flex>
      ) : null}

      <ScrollArea ref={scrollRef} onWheel={onDetailWheel} onScroll={onDetailScroll} style={{ flex: 1, minHeight: 0 }}>
        <Box p="3">
          {sel ? (
            <SubagentDetail
              row={selRow} detail={detail} err={detailErr} busy={detailBusy}
              thinkingOpen={thinkingOpen} onRetry={() => loadDetail(selRow)}
            />
          ) : (
            <SubagentDirectory
              rows={rows} err={err} busy={busy} runningItems={runningItems} endedItems={endedItems}
              endedOpen={endedOpen} onToggleEnded={() => setEndedOpen((v) => !v)}
              onRetry={() => reload(false)} onPick={pickRow} onOpen={open} onStop={stopDelegation}
            />
          )}
        </Box>
      </ScrollArea>
      {sel && selRow?.state === "running" && selRow?.delegation_id ? (
        <div className="subpanel-insert">
          <input
            value={insertText}
            onChange={(e) => setInsertText(e.target.value)}
            placeholder="向该子代理插队（下一个工具边界送达）"
            aria-label="向子代理插队指令"
            disabled={insertBusy}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                e.preventDefault();
                void insertInstruction();
              }
            }}
          />
          <Button size="1" variant="solid" disabled={insertBusy || !insertText.trim()} onClick={insertInstruction}>
            {insertBusy ? "发送中…" : "插队"}
          </Button>
        </div>
      ) : null}
    </div>
  );
}

/* ── 目录视图 ───────────────────────────────────────────────────────────── */
function SubagentDirectory({ rows, err, busy, runningItems, endedItems, endedOpen, onToggleEnded, onRetry, onPick, onOpen, onStop }) {
  const total = (rows || []).length;

  return (
    <>
      {err ? (
        <Card size="1" style={{ borderColor: "var(--c-status-bad)", marginBottom: 10 }}>
          <Flex direction="column" gap="2">
            <Flex gap="2" align="center"><XCircle size={13} /><Text size="1" color="red">无法加载子智能体</Text></Flex>
            <Text size="1" color="gray">{err}</Text>
            <Button size="1" variant="soft" color="red" onClick={onRetry}>重试</Button>
          </Flex>
        </Card>
      ) : null}

      {rows === null && !err ? (
        <Flex align="center" gap="2" py="3"><Loader2 size={13} className="spin" /><Text size="1" color="gray">正在加载子智能体…</Text></Flex>
      ) : null}

      {rows !== null && !total && !err ? (
        <Flex direction="column" gap="2">
          <Text size="1" weight="medium">暂无子智能体</Text>
          <Text size="1" color="gray" style={{ lineHeight: 1.6 }}>
            对话没有 worker 池：派不派由模型自己判断。它判定某块工作能独立完成时，
            才会调用 Agent 派一个通用、侦察或验证子代理；后台子代理完成后会把通知送回对话。
          </Text>
          <Separator size="4" />
          <Text size="1" color="gray" style={{ lineHeight: 1.6 }}>
            限制：子代理不能再派子代理；每个子代理有独立的 10 分钟预算，父轮次被取消不会杀掉已在跑的子代理。
          </Text>
        </Flex>
      ) : null}

      {runningItems.length ? (
        <Flex direction="column" gap="2" style={{ marginBottom: endedItems.length ? 10 : 0 }}>
          <Text size="1" color="gray" style={{ letterSpacing: ".06em" }}>运行中（{runningItems.length}）</Text>
          {runningItems.map((r) => (
            <SubagentRow key={r.delegation_id || ("act-" + r.activity_id)} row={r}
                         onPick={onPick} onOpen={onOpen} onStop={onStop} />
          ))}
        </Flex>
      ) : null}

      {endedItems.length ? (
        <Button size="1" variant="ghost" color="gray" onClick={onToggleEnded}
                style={{ paddingLeft: 0, marginBottom: 6 }}>
          <ChevronRight size={11} style={{ transform: endedOpen ? "rotate(90deg)" : "none" }} />
          <Text size="1" color="gray">已结束（{endedItems.length}）</Text>
        </Button>
      ) : null}
      {endedItems.length && endedOpen ? (
        <Flex direction="column" gap="2">
          {endedItems.map((r) => (
            <SubagentRow key={r.delegation_id || ("act-" + r.activity_id)} row={r}
                         onPick={onPick} onOpen={onOpen} onStop={onStop} />
          ))}
        </Flex>
      ) : null}
    </>
  );
}

/* 目录条目：两行。第一行是标题，第二行是类型·状态·耗时与入口箭头；
 * 运行中的后台委派附停止按钮。没有落盘记录的条目不可点，并写明原因。 */
function SubagentRow({ row: r, onPick, onOpen, onStop }) {
  const st = stateOf(r);
  const clickable = !!r.agent_id;
  return (
    <motion.div initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.16 }}>
      <Card size="1" style={{ cursor: clickable ? "pointer" : "default" }}
            onClick={clickable ? () => onPick(r) : undefined}>
        <Flex direction="column" gap="1">
          <Text size="1" weight="medium" truncate title={r.prompt || undefined}>{rowTitle(r)}</Text>
          <Flex align="center" gap="2">
            <Badge size="1" variant="soft" color={st.color}>
              {r.state === "running" ? <Loader2 size={10} className="spin" style={{ marginRight: 4 }} /> : null}
              {st.label}
            </Badge>
            <Text size="1" color="gray" truncate>{typeLabel(r)} · {fmtDuration(r.duration_ms)}</Text>
            {r.background ? <Badge size="1" variant="outline" color="purple">后台</Badge> : null}
            {clickable ? (
              <IconButton size="1" variant="ghost" color="gray" aria-label="打开子代理明细"
                          style={{ marginLeft: "auto" }}
                          onClick={(e) => { e.stopPropagation(); onOpen(r); }}>
                <ChevronRight size={13} />
              </IconButton>
            ) : null}
          </Flex>
          {r.delegation_id && r.state === "running" ? (
            <Button size="1" variant="soft" color="red"
                    onClick={(e) => { e.stopPropagation(); onStop?.(r.delegation_id); }}>
              <Square size={11} /> 停止后台委派
            </Button>
          ) : null}
          {!clickable ? (
            <Text size="1" color="gray" style={{ opacity: 0.75 }}>没有落盘记录（子代理未真正运行，或运行在旧版本上）</Text>
          ) : null}
        </Flex>
      </Card>
    </motion.div>
  );
}

/* ── 明细视图 ───────────────────────────────────────────────────────────── */
/* 只读：头部由容器承担（返回/标题/状态/只读标记），这里只管正文：
 * live 流、步骤记录、空态与错误重试。 */
function SubagentDetail({ row, detail, err, busy, onRetry, thinkingOpen = false }) {
  const steps = (detail && detail.steps) || [];
  const detailKey = row?.delegation_id || row?.agent_id || "";
  const completed = row.state !== "running";
  // 折叠状态按 child + 步骤身份保存：轮询刷新、切走再回来都不丢用户刚展开的
  // 详情。运行中思考按「外观」默认值；结束后默认收起，但 useDisclosure 会
  // 保留操作者手动展开的选择，不会被完成事件覆盖。
  return (
    <Flex direction="column" gap="3">
      {row.prompt ? (
        <Box p="2" style={{ background: "var(--c-hover-plate)", borderRadius: 8 }}>
          <Text size="1" color="gray" as="div" mb="1">派发提示词</Text>
          <Text size="1" style={{ lineHeight: 1.6, whiteSpace: "pre-wrap" }}>{row.prompt}</Text>
        </Box>
      ) : null}

      {err ? (
        <Card size="1" style={{ borderColor: "var(--c-status-bad)" }}>
          <Flex direction="column" gap="2">
            <Flex gap="2" align="center"><XCircle size={13} /><Text size="1" color="red">无法加载明细</Text></Flex>
            <Text size="1" color="gray">{err}</Text>
            <Button size="1" variant="soft" color="red" onClick={onRetry}>重试</Button>
          </Flex>
        </Card>
      ) : null}

      {busy ? (
        <Flex align="center" gap="2"><Loader2 size={13} className="spin" /><Text size="1" color="gray">正在读取子代理会话…</Text></Flex>
      ) : null}

      {/* Live preview while the child runs: the same experience as the main
       * transcript, so the operator does not have to refresh the page. */}
      {row.state === "running" ? (
        <Card size="1" style={{ borderColor: "var(--c-status-awaiting)" }}>
          <Flex direction="column" gap="1">
            <Flex align="center" gap="2">
              <Loader2 size={12} className="spin" />
              <Text size="1" weight="medium">实时</Text>
              {row.live_tool ? <Badge size="1" variant="soft" color="amber">{row.live_tool}</Badge> : null}
            </Flex>
            {row.live ? (
              row.live_kind === "thinking" ? (
                <ThinkingLine rowKey={`${detailKey}:live`} text={row.live} live />
              ) : (
                <div className="md">
                  <Markdown remarkPlugins={[remarkGfm]}>{row.live}</Markdown>
                </div>
              )
            ) : (
              <Text size="1" color="gray">{row.live_tool ? `正在执行 ${row.live_tool}…` : "等待子代理输出…"}</Text>
            )}
          </Flex>
        </Card>
      ) : null}

      {!busy && !err && detail && !steps.length && row.state !== "running" ? (
        <Text size="1" color="gray">{detail.note || "这个子代理没有可显示的内容。"}</Text>
      ) : null}

      {steps.map((s, i) => {
        const stepKey = `${detailKey}:step:${i}:${s.ts || ""}`;
        return (
        <Flex key={stepKey} direction="column" gap="1">
          <Flex align="center" gap="2">
            <Text size="1" color="gray" style={{ letterSpacing: ".06em" }}>
              {s.role === "user" ? "提示" : s.thinking ? "思考" : s.tool ? "工具" : "回复"}
            </Text>
            {s.ts ? <Text size="1" color="gray" style={{ opacity: 0.7 }}>{hhmmss(s.ts)}</Text> : null}
          </Flex>
          {s.text ? (s.role === "user" ? (
            <Box p="2" style={{ background: "var(--c-selected)", borderRadius: 8 }}>
              <Text size="1" style={{ lineHeight: 1.65, whiteSpace: "pre-wrap" }}>{s.text}</Text>
            </Box>
          ) : (
            <div className="md">
              <Markdown remarkPlugins={[remarkGfm]}>{s.text}</Markdown>
            </div>
          )) : null}
          {s.thinking ? <ThinkingLine rowKey={`${stepKey}:thinking`} text={s.thinking} defaultOpen={completed ? false : thinkingOpen} /> : null}
          {s.tool ? <SubagentToolStep s={s} stepKey={stepKey} /> : null}
          {!s.text && !s.thinking && !s.tool && s.result ? (
            <Code size="1" variant="ghost" className="mono" style={{ display: "block", maxHeight: 200, overflow: "auto" }}>{s.result}</Code>
          ) : null}
        </Flex>
        );
      })}
    </Flex>
  );
}

/* 子代理的工具调用与主对话流同一折叠习语：28px 条，展开看输入/输出，
 * 关闭时不截断任何内容。 */
function SubagentToolStep({ s, stepKey }) {
  const [open, setOpen] = useDisclosure(`subtool:${stepKey}`, false);
  const preview = String(s.args || "").replace(/\s+/g, " ").trim();
  const errorPreview = String(s.result || "").replace(/\s+/g, " ").trim();
  return (
    <motion.div initial={{ opacity: 0, y: 2 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.12 }}
                className="tool-call-wrap">
      <div className={"tool-call" + (s.is_error ? " tool-call--error" : "")}>
        <button type="button" className="tool-call__head" aria-expanded={open} onClick={() => setOpen((v) => !v, { user: true })}>
          <ChevronRight size={11} className="tool-call__chev" style={{ transform: open ? "rotate(90deg)" : "none" }} />
          <Wrench size={11} color="var(--c-ink-3)" />
          <Text size="1" weight="medium" className="tool-call__name">{s.tool}</Text>
          {preview ? <Text size="1" color="gray" className="tool-call__arg mono">{preview}</Text> : null}
          {s.is_error && errorPreview ? <Text size="1" className="tool-call__err mono">{errorPreview}</Text> : null}
          <Box style={{ marginLeft: "auto" }} />
          {s.result !== undefined
            ? (s.is_error ? <span className="tool-call__state is-error">失败</span> : null)
            : <span className="tool-call__state"><span className="tool-call__dot" aria-hidden="true" />运行中</span>}
        </button>
        {open ? (
          <div className="tool-call__body">
            <Flex align="center" gap="2">
              <Text size="1" color="gray">输入</Text>
              <Box style={{ marginLeft: "auto" }} />
              <IconButton size="1" variant="ghost" color="gray" aria-label="复制这次工具调用"
                          onClick={() => copyText(`${s.tool}\n${s.args}\n${s.result ?? ""}`)}>
                <Copy size={11} />
              </IconButton>
            </Flex>
            <Code size="1" variant="ghost" className="mono">{s.args || "(无参数)"}</Code>
            {s.result !== undefined ? (
              <>
                <Text size="1" color="gray" style={{ marginTop: 2 }}>输出</Text>
                <Code size="1" variant="ghost" color={s.is_error ? "red" : undefined} className="mono">{s.result || "(无输出)"}</Code>
              </>
            ) : null}
          </div>
        ) : null}
      </div>
    </motion.div>
  );
}
