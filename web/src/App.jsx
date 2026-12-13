import { UNAUTHORIZED_EVENT, authHeaders, authedFetch, devAuthBypass, errorText, tokenCandidates } from "./lib/auth.js";
import { requestJSON } from "./lib/request.js";
import { profileList } from "./lib/models.js";
import { useActivityFeed } from "./hooks/useActivityFeed.js";
import ErrorBoundary from "./ErrorBoundary.jsx";
import { ConnectionNotice, WorkspaceEmptyState } from "./WorkspaceFeedback.jsx";
import { conversationIsRunning, updateConversations, updateConversationTabs } from "./lib/conversations.js";
import LoginGate, { clearToken } from "./LoginGate.jsx";
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { Badge, Box, Button, Dialog, Flex, IconButton, Separator, Text, TextField as RTextField, Theme, Tooltip } from "./ui.jsx";
import { motion } from "motion/react";
import { Toaster, toast } from "./toast.jsx";
import Palette from "./Palette.jsx";
import { Globe, Menu, Plus, Search, ShieldAlert, ShieldCheck, Square, Users, Wrench } from "lucide-react";
import Sidebar from "./Sidebar.jsx";
import Composer from "./Composer.jsx";
import TodoStrip from "./TodoStrip.jsx";
import TranscriptRow from "./Transcript.jsx";
import { buildTranscript, createTranscriptProjector } from "./lib/process.js";
import { activityLocation } from "./lib/activity-location.js";
import { setDisclosure } from "./lib/disclosure.js";
import { useTranscriptScroll } from "./hooks/useTranscriptScroll.js";
const SettingsView = lazy(() => import("./SettingsView.jsx"));
const Findings = lazy(() => import("./Findings.jsx"));
const Subagents = lazy(() => import("./Subagents.jsx"));
const Workbench = lazy(() => import("./Workbench.jsx"));
const Browser = lazy(() => import("./Browser.jsx"));
const System = lazy(() => import("./System.jsx"));
const Trajectory = lazy(() => import("./Trajectory.jsx"));
import WorkspaceTabs from "./WorkspaceTabs.jsx";
import HeatGrid from "./HeatGrid.jsx";
import { useVirtualizer } from "@tanstack/react-virtual";
import { PANEL_TYPES, TabBar, TabContent, useTabManager } from "./TabManager.jsx";

/* Polls run on a timer; a payload that did not change must not repaint the tree.
 * Comparing the small JSON shapes here is far cheaper than reconciling the whole
 * console every five seconds. */
const sameJSON = (a, b) => JSON.stringify(a) === JSON.stringify(b);

/* 视觉层只有一个来源：tokens.css（Claude 主题：五种子色 + 一条色阶）。
 *   · 组件与排版：web/src/ui.jsx 的手写原语，只读 tokens，不自带调色板
 *   · 图标：lucide-react（几何图形，不带设计系统）
 *   · Markdown：react-markdown + remark-gfm + 本仓库的代码高亮规则
 *   · 动画：motion（仅过渡与位移，不定义颜色/圆角/阴影）
 *   · 图表：Sparkline.jsx（内联 SVG，用 --c-accent）
 *   · 命令面板 / 通知：Palette.jsx / toast.jsx（自有，样式在 styles.css）
 * 其余库（Radix / cmdk / sonner / recharts / highlight.js 主题）已移除——
 * 它们各自带着一套设计系统，与本仓库的令牌互相打架。 */

// Token handling lives in lib/auth.js so every panel agrees on which keys exist
// and on the 401-retry order. Reading a single key here used to leave whole
// screens unauthenticated when the session had logged in through the other one.
const token = () => tokenCandidates()[0] || "";
const DEV_AUTH_BYPASS = devAuthBypass();

// 401 由 authedFetch 统一派发 UNAUTHORIZED_EVENT：裸 fetch 面板和 api() 行为一致。
const api = requestJSON;

export default function App() {
  // 登录门：生产环境必须有令牌；Vite 开发态默认直接进入 HARNESS，方便只启动前端
  // 或调 UI 时不被 /api/auth/status 与密码表单挡住。VITE_DEV_NO_AUTH=0 可恢复。
  const [authed, setAuthed] = useState(() => DEV_AUTH_BYPASS || tokenCandidates().length > 0);
  // main.jsx owns the theme attribute; React mirrors it for themed controls.
  const [theme, setTheme] = useState(themeAppearance);
  useEffect(() => {
    const onTheme = () => setTheme(themeAppearance());
    window.addEventListener("artex:theme", onTheme);
    return () => window.removeEventListener("artex:theme", onTheme);
  }, []);

  if (!authed) {
    return (
      <Theme appearance={theme} accentColor="tomato" grayColor="sand" radius="large">
        <LoginGate onAuthed={() => setAuthed(true)} />
      </Theme>
    );
  }
  return <Console theme={theme} onLogout={() => { clearToken(); setAuthed(DEV_AUTH_BYPASS); }} />;
}

// main.jsx applies the token theme before the first render.
function themeAppearance() {
  const choice = document.documentElement.dataset.themeChoice || "inherit";
  if (choice === "light" || choice === "dark") return choice;
  return document.documentElement.dataset.theme === "dark" ? "dark" : "light";
}

function Console({ theme, onLogout }) {
  const [convs, setConvs] = useState([]);
  const [convId, setConvId] = useState(null);
  const [convTitle, setConvTitle] = useState("");
  const { rows, projectedRows, live, running: feedRunning, error: feedError, retry: retryNow, reset: feedReset, draft: feedDraft, ensureActivity } = useActivityFeed(convId);
  const currentConversation = convs.find(c => String(c.id) === String(convId));
  const conversationRunning = !!convId && conversationIsRunning(currentConversation, feedRunning);
  const [dataErrors, setDataErrors] = useState({});
  const [loading, setLoading] = useState(true);
  const selection = useRef({ convId });
  selection.current = { convId };
  const convsRef = useRef(convs);
  convsRef.current = convs;
  const feedRetry = useRef(retryNow);
  feedRetry.current = retryNow;
  const autoSelected = useRef(false);
  const autoCreated = useRef(false);
  const listRequest = useRef(null);
  const createPending = useRef(false);
  const [palette, setPalette] = useState(false);
  const [view, setView] = useState("chat"); // chat | settings | findings | usage | trajectory（检查点已并入气泡回滚，无独立视图）
  const [searchOpen, setSearchOpen] = useState(false);
  const [searchQ, setSearchQ] = useState("");
  const [searchHits, setSearchHits] = useState([]);
  const searchRequest = useRef(null);

  // 右侧面板标签页管理
  const tabManager = useTabManager([]);
  const { tabs: panelTabs, activeTabId, openTab, selectTab, closeTab, closeAllTabs } = tabManager;

  // 辅助函数：打开面板标签页
  const openPanelTab = useCallback((type, data = {}) => {
    return openTab(type, { convId, ...data });
  }, [openTab, convId]);

  // 切换面板（兼容旧版API）
  const toggleAside = useCallback((name) => {
    if (!name) {
      // 关闭所有标签页
      closeAllTabs();
      return;
    }

    if (panelTabs.length === 0) {
      // 如果当前没有标签页，打开一个新的
      openPanelTab(name);
    } else {
      // 如果有标签页，检查第一个标签页是否是相同的面板类型
      const firstTab = panelTabs[0];
      if (firstTab.type === name && firstTab.data.convId === convId) {
        // 如果是相同面板，关闭所有标签页
        closeAllTabs();
      } else {
        // 否则打开新标签页
        openPanelTab(name);
      }
    }
  }, [openPanelTab, closeAllTabs, panelTabs, convId]);

  const [settingsSection, setSettingsSection] = useState("models"); // 设置打开时定位到的分区
  const openSettings = useCallback((section) => { setSettingsSection(section || "models"); setView("settings"); }, []);
  const [conversationTabs, setConversationTabs] = useState([]);   // 打开过的对话标签（主区）
  const [pendingCount, setPendingCount] = useState(0);
  const [version, setVersion] = useState("");
  const [health, setHealth] = useState(null);
  const [appearance, setAppearance] = useState(() => { try { return localStorage.getItem("artex.appearance") || "inherit"; } catch { return "inherit"; } });
  // Resizable rails: widths are user-owned and persisted, clamped so the main
  // column always keeps a usable minimum.
  const [railW, setRailW] = useState(() => {
    try { const n = parseInt(localStorage.getItem("artex.railW"), 10); return n >= 200 && n <= 420 ? n : 252; } catch { return 252; }
  });
  const [panelW, setPanelW] = useState(() => {
    try { const n = parseInt(localStorage.getItem("artex.panelW"), 10); return n >= 260 && n <= 620 ? n : 340; } catch { return 340; }
  });
  const beginResize = useCallback((kind) => (e) => {
    e.preventDefault();
    const startX = e.clientX;
    const startW = kind === "rail" ? railW : panelW;
    const min = kind === "rail" ? 200 : 260;
    const max = Math.max(min, Math.min(kind === "rail" ? 420 : 620, window.innerWidth - 520));
    let width = startW;
    const move = (ev) => {
      const delta = kind === "rail" ? ev.clientX - startX : startX - ev.clientX;
      width = Math.max(min, Math.min(max, startW + delta));
      if (kind === "rail") setRailW(width); else setPanelW(width);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      try { localStorage.setItem(kind === "rail" ? "artex.railW" : "artex.panelW", String(width)); } catch { /* ignore */ }
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up, { once: true });
  }, [railW, panelW]);
  const layoutVars = {
    "--w-sidebar": railW + "px",
    "--w-panel": panelW + "px",
    "--w-panel-narrow": panelW + "px",
  };
  // Thinking blocks are collapsible; the default is a 外观 setting (expanded).
  // Single-line thinking is the default (Codex-Nex process-log idiom); the
  // appearance switch can still make finished thoughts open by default.
  const [thinkingOpen, setThinkingOpen] = useState(() => { try { return localStorage.getItem("artex.thinking") === "open"; } catch { return false; } });
  const changeThinking = (v) => {
    setThinkingOpen(!!v);
    try { localStorage.setItem("artex.thinking", v ? "open" : "collapsed"); } catch { /* ignore */ }
  };
  const changeAppearance = (v) => {
    setAppearance(v);
    try { localStorage.setItem("artex.appearance", v); } catch { /* ignore */ }
    // main.jsx owns the `data-theme` attribute; tell it the choice changed so the
    // token ladder flips without a reload, and it answers with "artex:theme".
    try { window.dispatchEvent(new CustomEvent("artex:appearance", { detail: v })); } catch { /* ignore */ }
  };
  const [profiles, setProfiles] = useState([]);
  const [modelsLoading, setModelsLoading] = useState(true);
  const [modelsError, setModelsError] = useState("");
  const modelRequest = useRef(null);
  const scroller = useRef(null);
  const streamContent = useRef(null);
  const scrollKey = convId ? `conv:${convId}` : "";
  // Preview and durable activity now share item identity and turn ownership.
  // The projector reuses completed turn objects; only the growing tail changes.
  const projectTranscript = useMemo(() => createTranscriptProjector(), [convId]);
  const displayRows = useMemo(
    () => projectTranscript(projectedRows || rows, { running: conversationRunning }),
    [projectTranscript, projectedRows, rows, conversationRunning],
  );
  const rowVirtualizer = useVirtualizer({
    count: displayRows.length,
    getScrollElement: () => scroller.current,
    estimateSize: () => 96,
    overscan: 10,
    getItemKey: (index) => displayRows[index]?.key ?? index,
    // RO 回调合进动画帧：虚拟行边测边渲染时同步回调会触发
    // "ResizeObserver loop completed with undelivered notifications"。
    useAnimationFrameWithResizeObserver: true,
  });
  const { showJump, jumpToBottom, detachForLocation, onStreamScroll, onStreamWheel, onStreamTouchStart, onStreamTouchMove, onStreamPointerDown, onStreamKeyDown } = useTranscriptScroll({
    scroller, contentRef: streamContent, scrollKey, version: displayRows, count: displayRows.length, virtualizer: rowVirtualizer, active: view === "chat",
  });
  const [locateTarget, setLocateTarget] = useState(null);
  const locateActivity = async (row) => {
    const owner = convId;
    const loaded = await ensureActivity(row.activity_id);
    if (selection.current.convId !== owner) throw new Error("会话已切换，请重新定位");
    const target = activityLocation(buildTranscript(loaded, { running: conversationRunning }), row.activity_id, convId);
    if (!target) throw new Error("此活动仅用于内部记账或结构边界，没有可显示的对话行");
    for (const key of target.disclosures) setDisclosure(key, true);
    setLocateTarget({ convId: owner, activityId: row.activity_id });
    setView("chat");
  };
  useLayoutEffect(() => {
    if (view !== "chat" || !locateTarget || locateTarget.convId !== convId) return;
    const target = activityLocation(displayRows, locateTarget.activityId, convId);
    if (!target) { setLocateTarget(null); toast.error("定位目标已不存在，请刷新轨迹"); return; }
    detachForLocation();
    let frame, attempts = 0, foundFrames = 0, cancelled = false;
    const cancel = () => { cancelled = true; cancelAnimationFrame(frame); setLocateTarget(null); };
    const el = scroller.current;
    const tick = () => {
      if (cancelled) return;
      const item = Array.from(el?.querySelectorAll("[data-item-key]") || []).find(node => node.dataset.itemKey === target.key);
      if (item) {
        item.scrollIntoView({ block: "center", behavior: "instant" });
        for (let ancestor = item.parentElement; ancestor && ancestor !== el; ancestor = ancestor.parentElement) {
          ancestor.dispatchEvent(new CustomEvent("artex:activity-locate"));
        }
        item.setAttribute("tabindex", "-1"); item.focus({ preventScroll: true });
        detachForLocation();
        // Stop once measured, not on every poll. Later streaming cannot re-pin.
        if (++foundFrames >= 4) setLocateTarget(null);
        else frame = requestAnimationFrame(tick);
        return;
      }
      rowVirtualizer.scrollToIndex(target.index, { align: "center" });
      if (++attempts < 90) frame = requestAnimationFrame(tick);
      else { setLocateTarget(null); toast.error("对话行暂未渲染，请返回轨迹重试定位"); }
    };
    frame = requestAnimationFrame(tick);
    for (const name of ["wheel", "touchstart", "pointerdown", "keydown"]) el?.addEventListener(name, cancel, { once: true });
    return () => {
      cancelled = true; cancelAnimationFrame(frame);
      for (const name of ["wheel", "touchstart", "pointerdown", "keydown"]) el?.removeEventListener(name, cancel);
    };
  }, [view, convId, locateTarget, displayRows, rowVirtualizer, detachForLocation]);
  const [stale, setStale] = useState(false);       // 页面跑的是旧包 → 提示刷新

  // 任何面板拿到 401（令牌过期、harness-jwt.key 被换过）都回到登录门，
  // 而不是让每个面板各显示一遍"事件流不可用"。
  useEffect(() => {
    const onUnauthorized = () => onLogout?.();
    window.addEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
    return () => window.removeEventListener(UNAUTHORIZED_EVENT, onUnauthorized);
  }, [onLogout]);

  // ── 对话（conversation）───────────────────────────────────────────────
  // 对话即任务本身：不设目标、不走建任务流程；模型与推理深度属于这条对话。
  // 列表为空时自动开一条，因此欢迎页可以直接输入。

  const openConversationTab = useCallback((tab) => {
    setConversationTabs((prev) => prev.some((x) => String(x.id) === String(tab.id))
      ? prev.map((x) => String(x.id) === String(tab.id) ? { ...x, ...tab } : x)
      : [...prev, tab]);
  }, []);

  const selectConversation = useCallback((c) => {
    setConvId(String(c.id)); setConvTitle(c.title || "新对话"); setView("chat");
    openConversationTab({ type: "conv", id: String(c.id), title: c.title || "新对话", status: "done" });
  }, [openTab]);

  const createConversation = useCallback(async ({ select = true } = {}) => {
    if (createPending.current) return null;
    createPending.current = true;
    try {
      const c = await api("/api/conversations", {
        method: "POST", body: JSON.stringify({ agent_key: "harness" }),
      });
      setConvs((prev) => [c, ...prev.filter((x) => String(x.id) !== String(c.id))]);
      if (select) selectConversation(c);
      return c;
    } catch (e) { toast.error("新建对话失败：" + e.message); return null; }
    finally { createPending.current = false; }
  }, [selectConversation]);

  const newConversation = useCallback(() => { void createConversation(); }, [createConversation]);

  const pickTab = useCallback((tab) => {
    setConvId(String(tab.id)); setConvTitle(tab.title || "对话"); setView("chat");
  }, []);

  const closeConversationTab = useCallback((tab) => {
    const remaining = conversationTabs.filter(x => String(x.id) !== String(tab.id));
    setConversationTabs(remaining);
    if (String(convId) === String(tab.id)) {
      const next = remaining.at(-1);
      if (next) pickTab(next);
      // Closing the last tab keeps the conversation selected; the strip just hides.
    }
  }, [panelTabs, convId, pickTab]);

  const pickConversation = useCallback((id) => {
    const c = convs.find((x) => String(x.id) === String(id));
    if (c) selectConversation(c);
    else {
      setConvId(String(id)); setConvTitle("对话"); setView("chat");
      openTab({ type: "conv", id: String(id), title: "对话", status: "done" });
    }
  }, [convs, selectConversation, openTab]);

  const conversationChanged = useCallback((conversation, { removed = false } = {}) => {
    listRequest.current?.abort(); setLoading(false);
    setConvs(previous => updateConversations(previous, conversation, removed));
    const remaining = updateConversationTabs(conversationTabs, conversation, removed);
    setConversationTabs(remaining);
    if (String(convId) === String(conversation.id)) {
      if (removed || conversation.archived) {
        const next = remaining.at(-1);
        if (next) pickTab(next);
        else { setConvId(null); setConvTitle(""); void createConversation(); }
      } else setConvTitle(conversation.title || "对话");
    }
  }, [panelTabs, convId, pickTab, createConversation]);

  const conversationForked = useCallback(conversation => {
    listRequest.current?.abort(); setLoading(false);
    setConvs(previous => updateConversations(previous, conversation));
    selectConversation(conversation);
  }, [selectConversation]);

  useEffect(() => {
    const current = convs.find(c => String(c.id) === String(convId));
    if (current) setConvTitle(current.title || "对话");
    setConversationTabs(previous => previous.map(tab => {
      const conversation = convs.find(c => String(c.id) === String(tab.id));
      return conversation ? { ...tab, title: conversation.title || tab.title } : tab;
    }));
  }, [convs, convId]);

  const reloadModels = useCallback(async () => {
    modelRequest.current?.abort();
    const ac = new AbortController(); modelRequest.current = ac;
    setModelsLoading(true); setModelsError("");
    try {
      const list = profileList(await api("/api/llm/profiles", { signal: ac.signal }));
      if (!ac.signal.aborted) setProfiles(list);
    } catch (e) { if (!ac.signal.aborted) setModelsError(e.message); }
    finally { if (!ac.signal.aborted) setModelsLoading(false); }
  }, []);

  const profilesChanged = useCallback(list => {
    modelRequest.current?.abort();
    setProfiles(list); setModelsLoading(false); setModelsError("");
  }, []);

  const loadTasks = useCallback(async () => {
    listRequest.current?.abort();
    const ac = new AbortController();
    listRequest.current = ac;
    // Background polls must not flash the welcome state's "connecting" copy.
    if (!convsRef.current.length) setLoading(true);
    const results = await Promise.allSettled([
      api("/api/conversations", { signal: ac.signal }),
      api("/api/health", { signal: ac.signal }),
    ]);
    if (ac.signal.aborted) return;
    const errors = {};
    const [convResult, healthResult] = results;
    const listOf = (data, fields) => Array.isArray(data) ? data : fields.map(f => data?.[f]).find(Array.isArray);
    if (convResult.status === "fulfilled") {
      const list = listOf(convResult.value, ["conversations", "items"]);
      if (list) {
        setConvs(prev => sameJSON(prev, list) ? prev : list);
        // If the open conversation no longer exists (deleted elsewhere / by a
        // cleanup), fall back to the first available thread instead of leaving
        // the tab pinned to a gone id that keeps 404ing.
        const openId = selection.current.convId;
        if (openId && !list.some(c => String(c.id) === String(openId))) {
          const next = list.find(c => !c.archived);
          if (next) selectConversation(next); else void createConversation();
        }
        if (!autoSelected.current && !selection.current.convId) {
          autoSelected.current = true;
          const first = list.find(c => !c.archived);
          if (first) selectConversation(first);
          else if (!autoCreated.current) {
            // Empty workspace: open one thread so the welcome page is chat-ready.
            autoCreated.current = true;
            void createConversation().finally(() => { autoCreated.current = false; });
          }
        }
      } else errors.convs = "对话列表格式无效";
    } else errors.convs = convResult.reason.message;
    if (healthResult.status === "fulfilled") {
      setHealth(prev => sameJSON(prev, healthResult.value) ? prev : healthResult.value);
      setVersion(healthResult.value?.version || "");
    }
    else errors.health = healthResult.reason.message;
    setDataErrors(prev => sameJSON(prev, errors) ? prev : errors);
    setLoading(false);
  }, [createConversation, selectConversation]);

  const reloadWorkspace = useCallback(() => { void loadTasks(); void reloadModels(); }, [loadTasks, reloadModels]);
  const refreshConversation = useCallback(() => { retryNow(); void loadTasks(); }, [retryNow, loadTasks]);
  const conversationTuned = useCallback(patch => {
    if (!patch?.id) return;
    setConvs(previous => previous.map(c => String(c.id) === String(patch.id) ? { ...c, ...patch } : c));
  }, []);

  // Conversation search lives in conversation_activities (summary + full detail).
  const runSearch = useCallback(async () => {
    const q = searchQ.trim();
    if (!q || !convId) { setSearchHits([]); return; }
    searchRequest.current?.abort();
    const ac = new AbortController(); searchRequest.current = ac;
    try {
      const d = await api(`/api/conversations/${encodeURIComponent(convId)}/search?q=${encodeURIComponent(q)}&limit=50`, { signal: ac.signal });
      if (!ac.signal.aborted) setSearchHits(d.results || []);
    } catch (e) { if (!ac.signal.aborted) toast.error("搜索失败：" + e.message); }
  }, [searchQ, convId]);

  const [stopBusy, setStopBusy] = useState(false);
  const [rollbackTarget, setRollbackTarget] = useState(null); // 被回滚的气泡行
  const [rollbackBusy, setRollbackBusy] = useState(false);
  const [rollbackNonce, setRollbackNonce] = useState(0);
  // 回滚到上一轮（ADR-0011）：撤回最近一条用户消息；restoreFiles 决定是否把
  // 会话文件恢复到该轮开始前。成功后重置轮询、把撤回文本放回草稿。
  const rollbackTurn = useCallback(async (restoreFiles) => {
    if (!convId || !rollbackTarget || rollbackBusy) return;
    setRollbackBusy(true);
    try {
      const d = await api(`/api/conversations/${encodeURIComponent(convId)}/rollback`, {
        method: "POST", body: JSON.stringify({ activity_id: rollbackTarget.seq, restore_files: restoreFiles }),
      });
      try { localStorage.setItem(`artex.draft.conv.${convId}`, d.draft || ""); } catch { /* 存储禁用 */ }
      setRollbackNonce((n) => n + 1); // 重挂 Composer 读回草稿
      feedReset();
      setRollbackTarget(null);
      if (d.warning) toast.info(d.warning);
      else toast.success("已撤回上一轮");
    } catch (e) { toast.error("回滚失败：" + e.message); }
    finally { setRollbackBusy(false); }
  }, [convId, rollbackTarget, rollbackBusy, feedReset]);
  const stopConversation = useCallback(async () => {
    if (!convId || stopBusy) return;
    setStopBusy(true);
    try { await api(`/api/conversations/${encodeURIComponent(convId)}/stop`, { method: "POST" }); retryNow(); }
    catch (e) { toast.error("停止失败：" + e.message); }
    finally { setStopBusy(false); }
  }, [convId, stopBusy, retryNow]);

  useEffect(() => { reloadWorkspace(); return () => { listRequest.current?.abort(); modelRequest.current?.abort(); }; }, [reloadWorkspace]);

  // 待处理审批的全局徽标：切到别的对话也不丢"有人在等我"。
  useEffect(() => {
    let dead = false;
    const tick = async () => {
      try {
        const r = await authedFetch("/api/intercept/pending", { headers: authHeaders(), credentials: "include" });
        if (r.ok && !dead) {
          const d = await r.json();
          const list = Array.isArray(d) ? d : (d.items || d.pending || []);
          setPendingCount(list.length);
        }
      } catch { /* 徽标不是关键路径 */ }
    };
    tick();
    const id = setInterval(tick, 15000);
    return () => { dead = true; clearInterval(id); };
  }, []);

  // 粘底：内容一变（含流式追加）就跟到底；用户主动上滑则立即脱离，不抢滚动位置。
  // 已经打开的标签页会一直跑旧包（入口 HTML 是 no-store，但已加载的 JS 不会自己换）。
  // 每次重建后行为都会变，用户却看不到，于是把"已经修好"当成"没修"。这里比对入口
  // HTML 引用的资源名，不一致就提示刷新。
  useEffect(() => {
    const mine = Array.from(document.querySelectorAll('script[type="module"]')).map((s) => s.src).join(",");
    let dead = false;
    const check = async () => {
      try {
        const r = await authedFetch("/app/index.html", { cache: "no-store" });
        if (!r.ok) return;
        const html = await r.text();
        const m = html.match(/assets\/index-[A-Za-z0-9_-]+\.js/);
        if (!dead && m && !mine.includes(m[0])) setStale(true);
      } catch { /* 离线就下次再说 */ }
    };
    const id = setInterval(check, 60000);
    check();
    return () => { dead = true; clearInterval(id); };
  }, []);

  useEffect(() => {
    setSearchOpen(false); setSearchQ(""); setSearchHits([]);
    searchRequest.current?.abort();
    closeAllTabs();
  }, [convId]);

  useEffect(() => {
    const onKey = (e) => {
      if (e.isComposing || e.defaultPrevented) return;
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") { e.preventDefault(); setPalette(v => !v); }
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "n" && !document.querySelector('[role="dialog"]')) { e.preventDefault(); void newConversation(); }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [newConversation]);

  // Background turns and their list state must update without a page reload.
  // The list is cheap; poll it always so a run started elsewhere also shows up,
  // and refresh once when the active turn reaches a resting state.
  useEffect(() => {
    const id = setInterval(() => { if (!document.hidden) void loadTasks(); }, 5000);
    return () => clearInterval(id);
  }, [loadTasks]);

  useEffect(() => {
    if (convId && live === "done") void loadTasks();
  }, [convId, live, loadTasks]);

  return (
    <Theme appearance={theme} accentColor="tomato" grayColor="sand" radius="large">
      <Toaster position="bottom-center" richColors closeButton />
      {view === "settings" ? <ErrorBoundary resetKey={view} onClose={() => setView("chat")}>
        <Suspense fallback={<Dialog.Root open onOpenChange={() => setView("chat")}><Dialog.Content><Dialog.Title>设置</Dialog.Title><Dialog.Description>正在加载设置…</Dialog.Description></Dialog.Content></Dialog.Root>}>
          <SettingsView open onOpenChange={(open) => { setView(open ? "settings" : "chat"); if (!open) reloadWorkspace(); }}
            initialSection={settingsSection} appearance={appearance} onAppearance={changeAppearance}
            thinkingOpen={thinkingOpen} onThinkingOpen={changeThinking}
            version={version} health={health} toast={toast} onProfilesChange={profilesChanged} />
        </Suspense>
      </ErrorBoundary> : null}
      <div className="app" style={layoutVars}>
        <div className="resize-handle resize-handle--rail" role="separator" aria-orientation="vertical"
             title="拖动调整左侧栏宽度" onPointerDown={beginResize("rail")} />
        {panelTabs.length > 0 ? (
          <div className="resize-handle resize-handle--panel" role="separator" aria-orientation="vertical"
               title="拖动调整右侧栏宽度" onPointerDown={beginResize("panel")} />
        ) : null}
        <Sidebar convs={convs} convId={convId} onPickConv={pickConversation}
                 onConversationChange={conversationChanged} onConversationFork={conversationForked}
                 onNew={newConversation}
                 onPalette={() => setPalette(true)} version={version}
                 toast={toast} onFilter={() => setPalette(true)}
                 onOpenSettings={() => openSettings()} onLogout={onLogout} />

        <main className="main" id="main-content" tabIndex={-1}>
          <WorkspaceTabs open={conversationTabs} active={convId ? { type: "conv", id: convId } : null}
                         onPick={pickTab} onClose={closeConversationTab} onNew={newConversation}
                         pendingByTask={pendingCount && convId ? { [String(convId)]: pendingCount } : {}} />
          <Flex align="center" gap="3" px="4" py="2" className="topband">
            <IconButton className="mobile-nav-toggle" aria-label="打开侧栏" onClick={() => window.dispatchEvent(new CustomEvent("artex:sidebar-toggle"))}><Menu size={18} /></IconButton>
            {/* Title is the first element in the band, so it sits flush left.
                The brand mark lives only in the sidebar. */}
            <Text className="title" truncate title={convTitle || "对话"}>
              {convTitle || "对话"}
            </Text>
            <Box style={{ marginLeft: "auto" }}>
              <Flex gap="1" align="center" className="topband-controls">
                <SegmentedView view={view} onChange={setView} />
                <Separator orientation="vertical" />
                <Tooltip content="搜索本对话正文">
                  <IconButton aria-label="搜索" disabled={!convId}
                              variant={searchOpen ? "soft" : "ghost"}
                              onClick={() => setSearchOpen((v) => !v)}><Search size={13} /></IconButton>
                </Tooltip>
                <Tooltip content="子代理：模型派出的 Agent、前后台状态与结果">
                  <IconButton aria-label="子代理" disabled={!convId} variant={panelTabs.some(t => t.type === PANEL_TYPES.SUBAGENTS && t.data.convId === convId) ? "soft" : "ghost"}
                              onClick={() => toggleAside("subagents")}><Users size={13} /></IconButton>
                </Tooltip>
                <Tooltip content="工作台：会话文件与终端">
                  <IconButton aria-label="工作台" disabled={!convId} variant={panelTabs.some(t => t.type === PANEL_TYPES.WORKBENCH && t.data.convId === convId) ? "soft" : "ghost"}
                              onClick={() => toggleAside("workbench")}><Wrench size={13} /></IconButton>
                </Tooltip>
                <Tooltip content="浏览器：会话 / 标签 / F12 / 截图">
                  <IconButton aria-label="浏览器" disabled={!convId} variant={panelTabs.some(t => t.type === PANEL_TYPES.BROWSER && t.data.convId === convId) ? "soft" : "ghost"}
                              onClick={() => toggleAside("browser")}><Globe size={13} /></IconButton>
                </Tooltip>
                <Tooltip content="系统：就绪自检 / 能力 / 证据">
                  <IconButton aria-label="系统" disabled={!convId} variant={panelTabs.some(t => t.type === PANEL_TYPES.SYSTEM && t.data.convId === convId) ? "soft" : "ghost"}
                              onClick={() => toggleAside("system")}><ShieldCheck size={13} /></IconButton>
                </Tooltip>
                <Separator orientation="vertical" />
                <Tooltip content="停止生成">
                  <IconButton aria-label="停止生成" color="red" disabled={!conversationRunning || stopBusy}
                              onClick={stopConversation}><Square size={13} /></IconButton>
                </Tooltip>
                {pendingCount > 0 ? (
                  <Tooltip content={`${pendingCount} 个审批等待处理`}>
                    <Badge color="amber"><ShieldAlert size={11} /> {pendingCount}</Badge>
                  </Tooltip>
                ) : null}
                <LiveBadge live={live} />
              </Flex>
            </Box>
          </Flex>

          {searchOpen ? (
            <Flex align="center" gap="2" px="4" py="2" style={{ borderBottom: "1px solid var(--c-divider)" }}>
              <Search size={13} />
              <RTextField.Root placeholder="搜索本对话正文…" value={searchQ}
                onChange={(e) => setSearchQ(e.target.value)}
                onKeyDown={(e) => { if (e.key === "Enter") runSearch(); }} style={{ flex: 1 }} />
              <Button size="1" variant="soft" onClick={runSearch}>搜索</Button>
              <Button size="1" variant="ghost" onClick={() => { setSearchOpen(false); setSearchHits([]); setSearchQ(""); }}>关闭</Button>
              {searchHits.length ? <Badge size="1" variant="soft">{searchHits.length} 命中</Badge> : null}
            </Flex>
          ) : null}
          {searchOpen && searchHits.length ? (
            <Box px="4" py="2" style={{ maxHeight: 180, overflow: "auto", borderBottom: "1px solid var(--c-divider)" }}>
              {searchHits.map((h) => (
                <Flex key={h.id} gap="2" py="1" align="start" style={{ borderBottom: "1px solid var(--c-hover-plate)" }}>
                  <Badge size="1" variant="soft">{h.kind}</Badge>
                  <Text size="1" className="mono" style={{ flex: 1, whiteSpace: "pre-wrap" }}>
                    {h.summary || h.detail?.slice(0, 160) || "(无正文)"}
                  </Text>
                  <Text size="1" color="gray">#{h.id}</Text>
                </Flex>
              ))}
            </Box>
          ) : null}

          <ErrorBoundary key={`${convId}:${view}`} resetKey={`${convId}:${view}`}>
          <Suspense fallback={<div className="empty-state" role="status"><p className="empty-state__description">正在加载视图…</p></div>}>
          {view === "findings" ? (
            <Findings onClose={() => setView("chat")} />
          ) : view === "usage" ? (
            <ConvUsageView convId={convId} onClose={() => setView("chat")} />
          ) : view === "trajectory" ? (
            <Trajectory convId={convId} onClose={() => setView("chat")} onLocate={locateActivity} />
          ) : (
          <>
          <div className="stream" ref={scroller} onScroll={onStreamScroll} onWheel={onStreamWheel}
                 onTouchStart={onStreamTouchStart} onTouchMove={onStreamTouchMove} onPointerDown={onStreamPointerDown} onKeyDown={onStreamKeyDown} tabIndex={0} aria-label="会话事件流">
            {Object.keys(dataErrors).length || modelsError ? (
              <ConnectionNotice title="部分数据暂时不可用" message={[...new Set([...Object.values(dataErrors), modelsError].filter(Boolean))].join("；")} onRetry={reloadWorkspace} busy={loading || modelsLoading} />
            ) : null}
            {feedError ? <ConnectionNotice title="会话连接中断" message={feedError} onRetry={retryNow} /> : null}
            {!rows.length ? <WorkspaceEmptyState conversation={!!convId}
              loading={loading} live={live} onNew={newConversation} onSettings={() => openSettings("models")} /> : null}
            <div ref={streamContent} style={{ height: rowVirtualizer.getTotalSize(), position: "relative", width: "100%" }}>
              {rowVirtualizer.getVirtualItems().map((vi) => {
                const r = displayRows[vi.index];
                if (!r) return null;
                return (
                  <div key={r.key} data-index={vi.index} ref={rowVirtualizer.measureElement}
                       style={{ position: "absolute", top: 0, left: 0, width: "100%", transform: `translateY(${vi.start}px)` }}>
                    <TranscriptRow row={r} convId={convId} thinkingOpen={thinkingOpen} onRollback={setRollbackTarget} />
                  </div>
                );
              })}
            </div>
          </div>
          {showJump ? (
            <motion.button className="jump-bottom" onClick={jumpToBottom}
                           initial={{ opacity: 0, y: 6 }} animate={{ opacity: 1, y: 0 }}>
              回到底部 ↓
            </motion.button>
          ) : null}
          <TodoStrip convId={convId} generating={conversationRunning} />
          <Composer key={convId ? `conv:${convId}:${rollbackNonce}` : "draft"} convId={convId}
                    conversation={currentConversation} archived={!!currentConversation?.archived}
                    profiles={profiles} profilesLoading={modelsLoading} profilesError={modelsError} onReloadModels={reloadModels}
                    conversationRunning={conversationRunning} runningKnown={typeof feedRunning === "boolean"}
                    draft={feedDraft}
                    feedRefreshing={live === "connecting" || live === "reconnecting" || !!feedError}
                    onSent={refreshConversation} onStopped={refreshConversation} onRefresh={refreshConversation} onTuned={conversationTuned}
                    onOpenPermissions={() => openSettings("perm")} />
          </>
          )}
          </Suspense>
          </ErrorBoundary>

          <Dialog.Root open={!!rollbackTarget} onOpenChange={(v) => { if (!rollbackBusy && !v) setRollbackTarget(null); }}>
            <Dialog.Content>
              <Dialog.Title>回滚到这条消息之前</Dialog.Title>
              <Dialog.Description size="1" color="gray">
                撤回这条消息及其后的全部回复，这条消息的文本会放回输入框。对话记录回到该条之前，
                模型下一轮从那里继续。检查点只覆盖当前会话目录：Shell 写到该目录之外的内容不回滚。
              </Dialog.Description>
              <Flex direction="column" gap="2" mt="3">
                <Button size="2" variant="solid" disabled={rollbackBusy} onClick={() => rollbackTurn(true)}>
                  {rollbackBusy ? "回滚中…" : "撤回消息并恢复文件"}
                </Button>
                <Text size="1" color="gray">把当前会话目录的文件恢复到该轮开始前（快照之后新增的文件会被删除）。</Text>
                <Separator />
                <Button size="2" variant="soft" disabled={rollbackBusy} onClick={() => rollbackTurn(false)}>
                  仅撤回消息，保留文件改动
                </Button>
                <Text size="1" color="gray">磁盘保持现状，只回退对话记录。</Text>
              </Flex>
            </Dialog.Content>
          </Dialog.Root>
        </main>

        {panelTabs.length > 0 ? (
          <ErrorBoundary key={`${convId}:${activeTabId}`} panel resetKey={`${convId}:${activeTabId}`} onClose={() => closeAllTabs()}>
            <div className="subpanel">
              <TabBar
                tabs={panelTabs}
                activeTabId={activeTabId}
                onSelectTab={selectTab}
                onCloseTab={closeTab}
                onCloseAll={closeAllTabs}
              />
              <Suspense fallback={<div className="empty-state" role="status">正在加载面板…</div>}>
                <TabContent
                  tab={panelTabs.find(t => t.id === activeTabId)}
                  convId={convId}
                  live={live}
                  thinkingOpen={thinkingOpen}
                  onTabClose={closeTab}
                  onTabChange={(newTab) => {
                    // 打开新标签页
                    const existingTab = panelTabs.find(tab => tab.equals(newTab));
                    if (existingTab) {
                      selectTab(existingTab.id);
                    } else {
                      openPanelTab(newTab.type, newTab.data);
                    }
                  }}
                />
              </Suspense>
            </div>
          </ErrorBoundary>
        ) : null}

        <Flex className="statusbar" align="center" gap="3">
          <Flex align="center" gap="1"><LiveDot live={live} /><Text size="1" color="gray">{liveLabel(live)}</Text></Flex>
          <Text size="1" color="gray">·</Text>
          <Text size="1" color="gray">{convId ? "对话 #" + convId : "无选择"}</Text>
          <Text size="1" color="gray">·</Text>
          <Text size="1" color="gray">{rows.length} 条事件</Text>
          {DEV_AUTH_BYPASS ? (<><Text size="1" color="amber">开发旁路：未校验令牌</Text><Text size="1" color="gray">·</Text></>) : null}
          <Box style={{ marginLeft: "auto" }}><Text size="1" color="gray">artex-harness</Text></Box>
        </Flex>

        {stale ? (
          <motion.button className="stale-pill" initial={{ opacity: 0, y: 8 }} animate={{ opacity: 1, y: 0 }}
                         onClick={() => location.reload()}>
            界面已更新 · 点此刷新
          </motion.button>
        ) : null}

        {palette ? (
          <CommandPalette onNew={newConversation}
                   onOpenFindings={() => { setView("findings"); setPalette(false); }}
                   onClose={() => setPalette(false)} />
        ) : null}
      </div>
    </Theme>
  );
}

function SegmentedView({ view, onChange }) {
  const items = [
    { key: "chat", label: "对话" },
    { key: "usage", label: "用量" },
    { key: "findings", label: "发现" },
    { key: "trajectory", label: "轨迹", hint: "按轮次查看发生了什么、花了多少" },
  ];
  return (
    <Flex gap="1" className="view-seg" role="tablist" aria-label="会话视图">
      {items.map((it) => (
        <button key={it.key} role="tab" aria-selected={view === it.key} title={it.hint}
                className={"view-seg-btn" + (view === it.key ? " active" : "")}
                disabled={it.disabled} onClick={() => onChange(it.key)}>{it.label}</button>
      ))}
    </Flex>
  );
}

/* Usage for a conversation: the same measured numbers as the composer meter. */
function ConvUsageView({ convId, onClose }) {
  const [data, setData] = useState(null);
  const [err, setErr] = useState("");
  useEffect(() => {
    if (!convId) return;
    setData(null); setErr("");
    let dead = false;
    let seq = 0;
    const load = async () => {
      const mine = ++seq;
      try { const d = await api(`/api/conversations/${encodeURIComponent(convId)}/budget`); if (!dead && mine === seq) { setData(d); setErr(""); } }
      catch (e) { if (!dead && mine === seq) setErr(e.message); }
    };
    load(); const id = setInterval(load, 2500);
    return () => { dead = true; clearInterval(id); };
  }, [convId]);
  const pct = Math.round(data?.pct || 0);
  const stats = [
    ["上下文占用", data ? pct + "%" : "—"],
    ["最近输入", data?.last_input ?? "—"],
    ["最近输出", data?.last_output ?? "—"],
    ["输出速度", data?.tps ? Math.round(data.tps) + " tok/s" : "—"],
  ];
  return (
    <div style={{ flex: 1, minHeight: 0, overflow: "auto", padding: "16px 22px" }}>
      <Flex align="center" gap="3" style={{ marginBottom: 12 }}>
        <Text size="3" weight="medium">用量</Text>
        <Text size="1" color="gray">实测，取最近一次真实 token 采样</Text>
        <Box style={{ marginLeft: "auto" }} />
        <Button size="1" variant="ghost" onClick={onClose}>关闭</Button>
      </Flex>
      {err ? <Text size="1" color="red" role="alert">{err}</Text> : null}
      <div style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(140px,1fr))", gap: 6, maxWidth: 720 }}>
        {stats.map(([label, value]) => (
          <div key={label} style={{ background: "var(--c-surface-2)", border: "1px solid var(--c-border-1)", borderRadius: 8, padding: "8px 10px" }}>
            <div style={{ fontSize: 11, color: "var(--c-ink-4)" }}>{label}</div>
            <div className="mono" style={{ fontSize: 16, marginTop: 2 }}>{value}</div>
          </div>
        ))}
      </div>
      {/* 实时热力图：近 26 周按天的真实 token 用量（任务 + 对话合并）。 */}
      <Box style={{ marginTop: 18, maxWidth: 720 }}>
        <HeatGrid weeks={26} days={182} />
      </Box>
      <p style={{ fontSize: 12, color: "var(--c-ink-4)", marginTop: 14 }}>
        占用按当前模型的上下文配置计算；到 80% 时自动压缩并继续对话，压缩过程不需要人工干预。
        热力图按 UTC 日聚合全部任务与对话的 result token（输入 + 输出 + 缓存读），悬停查看当天数值。
      </p>
      {!data?.measured ? <p style={{ fontSize: 12, color: "var(--c-ink-4)", marginTop: 6 }}>本对话还没有完成一次带 token 采样的调用。</p> : null}
    </div>
  );
}

/* 命令面板的调用适配层：对话即任务，所以入口只剩新建对话与全局发现。 */
function CommandPalette({ onNew, onOpenFindings, onClose }) {
  const sections = [
    {
      label: "操作",
      items: [
        {
          label: "新建对话", keywords: "新建会话 聊天 new chat 无目标",
          render: () => (
            <Flex align="center" gap="2" style={{ width: "100%" }}>
              <Plus size={13} />
              <Text size="2">新建对话</Text>
              <Box style={{ marginLeft: "auto" }}><Text size="1" color="gray">⌘N</Text></Box>
            </Flex>
          ),
          onSelect: () => onNew?.(),
        },
        {
          label: "发现列表", keywords: "漏洞 发现 findings 漏洞列表 渗透结果",
          render: () => (
            <Flex align="center" gap="2" style={{ width: "100%" }}>
              <ShieldAlert size={13} />
              <Text size="2">发现列表</Text>
              <Box style={{ marginLeft: "auto" }}><Text size="1" color="gray">漏洞与证据</Text></Box>
            </Flex>
          ),
          onSelect: () => onOpenFindings?.(),
        },
      ],
    },
  ];
  return (
    <Palette
      sections={sections}
      placeholder="输入操作…（↑↓ 选择，Enter 打开，Esc 关闭）"
      onClose={onClose}
      footer={<><Text size="1" color="gray">⌘K 打开</Text><Text size="1" color="gray">Esc 关闭</Text></>}
    />
  );
}

const LiveBadge = ({ live }) => (
  <Badge size="1" variant="soft" color={live === "streaming" ? "green" : (live === "error" || live === "gone") ? "red" : live === "reconnecting" ? "amber" : "gray"}>
    {liveLabel(live)}
  </Badge>
);

const LiveDot = ({ live }) => (
  <motion.span
    animate={live === "streaming" ? { opacity: [1, 0.35, 1] } : live === "reconnecting" ? { opacity: [1, 0.2, 1] } : { opacity: 1 }}
    transition={{ duration: live === "reconnecting" ? 0.9 : 2, repeat: live === "streaming" || live === "reconnecting" ? Infinity : 0 }}
    style={{ width: 6, height: 6, borderRadius: 99, display: "inline-block",
             // Status dots are literal colours in the reference, never the brand
             // accent: running is a muted neutral, waiting is the amber, failure
             // is the brick red.
             background: live === "streaming" ? "var(--c-status-ok)"
                       : live === "reconnecting" ? "var(--c-status-awaiting)"
                       : live === "error" ? "var(--c-status-bad)" : "var(--c-status-running)" }} />
);

// Conversation wording: an idle thread is ready, not "disconnected". `done` is
// the normal resting state after every poll, so it must not read like an end.
const liveLabel = (s) => ({
  idle: "就绪", connecting: "连接中", streaming: "生成中",
  reconnecting: "重连中", done: "就绪", error: "连接失败", gone: "会话已删除",
}[s] || s);

