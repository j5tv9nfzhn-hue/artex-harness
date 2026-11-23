import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { useVirtualizer } from "@tanstack/react-virtual";
import { formatDistanceToNowStrict, isThisWeek, isToday, isYesterday } from "date-fns";
import { zhCN } from "date-fns/locale";
import {
  Archive, Bell, Copy, Info, LogOut, MoreHorizontal, PanelLeftClose, PanelLeftOpen,
  Pencil, Pin, Plus, Search, Settings, ShieldAlert, SlidersHorizontal, FolderPlus, X,
} from "lucide-react";
import { Avatar, Badge, Box, Button, Checkbox, ContextMenu, Dialog, DropdownMenu, Flex, IconButton, Separator, BrandMark, Text, TextField, Tooltip } from "./ui.jsx";
import { assertOk, authHeaders, authedFetch, errorText } from "./lib/auth.js";
import ConversationHistoryRow from "./ConversationHistoryRow.jsx";
import { conversationGroups } from "./lib/conversations.js";

/* Virtualized workspace navigation. Desktop collapse is persisted separately
 * from the mobile overlay, so opening the drawer always shows full labels. */

const ROW_H = 36;
const HEAD_H = 32;

/** 分组：今天 / 昨天 / 本周 / 更早。 */
function groupOf(t) {
  const ts = t.created_at ? new Date(t.created_at) : null;
  if (!ts || Number.isNaN(+ts)) return "更早";
  if (isToday(ts)) return "今天";
  if (isYesterday(ts)) return "昨天";
  if (isThisWeek(ts, { weekStartsOn: 1 })) return "本周";
  return "更早";
}

/** 行尾的相对时间，参考产品用「19 分钟」这种短写法。 */
function relTime(t) {
  const ts = t.last_activity_unix ? new Date(t.last_activity_unix * 1000)
    : t.created_at ? new Date(t.created_at) : null;
  if (!ts || Number.isNaN(+ts)) return "";
  return formatDistanceToNowStrict(ts, { locale: zhCN, addSuffix: false })
    .replace(" seconds", " 秒").replace(" second", " 秒")
    .replace(" minutes", " 分钟").replace(" minute", " 分钟")
    .replace(" hours", " 小时").replace(" hour", " 小时")
    .replace(" days", " 天").replace(" day", " 天")
    .replace(" months", " 个月").replace(" month", " 个月")
    .replace(" years", " 年").replace(" year", " 年");
}

/** 最近活动时间戳（毫秒），用于目录分组内的排序。 */
function activityTs(t) {
  if (t.last_activity_unix) return t.last_activity_unix * 1000;
  const ts = t.created_at ? new Date(t.created_at) : null;
  return ts && !Number.isNaN(+ts) ? +ts : 0;
}

const statusColor = (s) =>
  s === "running" ? "var(--c-status-awaiting)"
    : s === "done" || s === "achieved" ? "var(--c-status-ok)"
    : s === "failed" || s === "timeout" ? "var(--c-status-bad)"
    : "var(--c-ink-4)";

export default function Sidebar({
  tasks, legacy = [], taskId, convs = [], convId, onPickConv, onPick, onNew, onPalette,
  onFilter, profiles = [], version, toast, onReload, onOpenSettings, onLogout, onConversationChange, onConversationFork,
}) {
  const [hover, setHover] = useState(null);
  const [about, setAbout] = useState(false);
  const [collapsed, setCollapsed] = useState(() => { try { return localStorage.getItem("artex.rail") === "collapsed"; } catch { return false; } });
  const [pending, setPending] = useState([]);
  const [notif, setNotif] = useState(false);
  const [renaming, setRenaming] = useState(null);
  const [newName, setNewName] = useState("");
  const [showArchived, setShowArchived] = useState(false);
  /* 对话多选：批量删除（3.33）。行首复选框 + 底部操作条，确认后按每批
   * 100 条调已有批量删除接口；删完经 onConversationChange 逐条通知 App，
   * 由它关掉已打开的对话标签并更新列表。 */
  const [convSelecting, setConvSelecting] = useState(false);
  const [selectedConvIds, setSelectedConvIds] = useState(() => new Set());
  const [confirmBatchDelete, setConfirmBatchDelete] = useState(false);
  const [batchDeleting, setBatchDeleting] = useState(false);
  const conversationSections = useMemo(() => conversationGroups(convs, showArchived), [convs, showArchived]);
  useEffect(() => { try { localStorage.setItem("artex.rail", collapsed ? "collapsed" : "open"); } catch { /* ignore */ } }, [collapsed]);
  const scrollRef = useRef(null);
  const railRef = useRef(null);
  const [mobileOpen, setMobileOpen] = useState(false);
  const railCollapsed = collapsed && !mobileOpen;
  const pickTask = (id) => { onPick?.(id); setMobileOpen(false); };
  const pickConv = (id) => { onPickConv?.(id); setMobileOpen(false); };
  const newConversation = () => { onNew?.(); setMobileOpen(false); };

  useEffect(() => {
    const media = window.matchMedia("(max-width: 900px)");
    const toggle = () => { if (media.matches) setMobileOpen((open) => !open); };
    const resize = () => { if (!media.matches) setMobileOpen(false); };
    window.addEventListener("artex:sidebar-toggle", toggle);
    media.addEventListener("change", resize);
    return () => {
      window.removeEventListener("artex:sidebar-toggle", toggle);
      media.removeEventListener("change", resize);
    };
  }, []);

  useEffect(() => {
    if (!mobileOpen) return;
    const previousFocus = document.activeElement;
    const rail = railRef.current;
    const mainSurfaces = [...rail.parentElement.children].filter((el) =>
      el.matches(".main, .subpanel, .statusbar"));
    const previousInert = mainSurfaces.map((el) => el.inert);
    mainSurfaces.forEach((el) => { el.inert = true; });
    rail.querySelector(".rail-mobile-close")?.focus();
    const onKey = (event) => {
      // Portaled settings and menus own their keyboard handling while open.
      if (document.querySelector('[role="dialog"], [role="menu"], [role="listbox"]')) return;
      if (event.key === "Escape") { event.preventDefault(); setMobileOpen(false); }
      if (event.key !== "Tab") return;
      const controls = [...rail.querySelectorAll('button:not(:disabled), [tabindex="0"], input:not(:disabled)')]
        .filter((el) => el.getClientRects().length);
      const first = controls[0], last = controls[controls.length - 1];
      if (event.shiftKey && document.activeElement === first) { event.preventDefault(); last?.focus(); }
      else if (!event.shiftKey && document.activeElement === last) { event.preventDefault(); first?.focus(); }
    };
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      mainSurfaces.forEach((el, i) => { el.inert = previousInert[i]; });
      if (previousFocus?.isConnected) previousFocus.focus();
    };
  }, [mobileOpen]);

  const loadPending = useCallback(async () => {
    try {
      const r = await authedFetch("/api/intercept/pending", { credentials: "include", headers: authHeaders() });
      if (r.ok) { const d = await r.json(); setPending(Array.isArray(d) ? d : (d.items || d.pending || [])); }
    } catch { /* 通知不是关键路径 */ }
  }, []);
  useEffect(() => { loadPending(); const id = setInterval(loadPending, 15000); return () => clearInterval(id); }, [loadPending]);

  async function decide(id, decision) {
    // The endpoint's vocabulary is "allowed" | "denied"; the buttons say
    // allow/deny. Sending the button wording straight through returned 400 and
    // left the run blocked.
    const body = decision === "allow" || decision === "allowed" ? "allowed" : "denied";
    try {
      const r = await authedFetch(`/api/intercept/pending/${encodeURIComponent(id)}/decide`, {
        method: "POST", credentials: "include",
        headers: { ...authHeaders(), "Content-Type": "application/json" },
        body: JSON.stringify({ decision: body }),
      });
      if (!r.ok) throw new Error(await errorText(r));
      toast.success(decision === "allow" ? "已允许" : "已拒绝");
      loadPending();
    } catch (e) { toast.error(e.message); }
  }

  async function patchTask(id, body) {
    const r = await authedFetch(`/api/tasks/${encodeURIComponent(id)}`, {
      method: "PATCH", credentials: "include",
      headers: { ...authHeaders(), "Content-Type": "application/json" }, body: JSON.stringify(body),
    });
    if (!r.ok) throw new Error(await errorText(r));
    onReload?.();
  }

  /* 多选状态跟随列表：对话被别处删掉后，已选项里不再有它。 */
  useEffect(() => {
    setSelectedConvIds((prev) => {
      const valid = new Set(convs.map((c) => Number(c.id)));
      if ([...prev].every((id) => valid.has(id))) return prev;
      return new Set([...prev].filter((id) => valid.has(id)));
    });
  }, [convs]);

  function toggleSelectedConv(id) {
    const n = Number(id);
    setSelectedConvIds((prev) => {
      const next = new Set(prev);
      if (next.has(n)) next.delete(n); else next.add(n);
      return next;
    });
  }
  const allConvsSelected = convs.length > 0 && selectedConvIds.size === convs.length;
  function toggleSelectAllConvs() {
    if (allConvsSelected) setSelectedConvIds(new Set());
    else setSelectedConvIds(new Set(convs.map((c) => Number(c.id))));
  }
  function exitConvSelecting() {
    setConvSelecting(false);
    setSelectedConvIds(new Set());
    setConfirmBatchDelete(false);
  }
  /* 批量删除：后端一次最多 100 条，超过就分批调；逐条回执里 ok=false 的
   * 单独计失败数。删完逐条走 onConversationChange({removed: true})，App
   * 侧会关掉已打开的对话标签并从列表里去掉它。 */
  async function deleteSelectedConvs() {
    const ids = [...selectedConvIds].map(Number).filter((n) => n > 0).sort((a, b) => a - b);
    if (!ids.length) return;
    setBatchDeleting(true);
    try {
      let deleted = 0;
      const failed = [];
      for (let i = 0; i < ids.length; i += 100) {
        const chunk = ids.slice(i, i + 100);
        const r = await authedFetch("/api/conversations/delete/batch", {
          method: "POST", credentials: "include",
          headers: { ...authHeaders(), "Content-Type": "application/json" },
          body: JSON.stringify({ ids: chunk }),
        });
        if (!r.ok) throw new Error(await errorText(r));
        const d = await r.json();
        for (const it of (d.items || [])) {
          if (it.ok) { deleted++; onConversationChange?.({ id: it.id }, { removed: true }); }
          else failed.push(it.id);
        }
      }
      exitConvSelecting();
      if (failed.length) toast.error(`已删除 ${deleted} 条，${failed.length} 条失败`);
      else toast.success(`已删除 ${deleted} 条对话`);
    } catch (e) {
      toast.error(e.message);
    } finally {
      setBatchDeleting(false);
    }
  }

  /* Flat list: pinned first, then recency. Directory choice is not part of this UI;
   * every run uses its own task-owned directory. The legacy pipeline stays separate. */
  const flat = useMemo(() => {
    const out = [];
    if (conversationSections.visible.length) {
      out.push({ kind: "sechead", key: "h-conv", label: "对话", count: conversationSections.visible.length });
      for (const c of conversationSections.visible) out.push({ kind: "conv", key: "c-" + c.id, conv: c });
    }
    if (conversationSections.archived.length) {
      out.push({ kind: "sechead", key: "h-archived-conv", label: "已归档对话", count: conversationSections.archived.length });
      for (const c of conversationSections.archived) out.push({ kind: "conv", key: "c-" + c.id, conv: c });
    }
    if (tasks.length) {
      out.push({ kind: "sechead", key: "h-runs", label: "HARNESS 运行", count: tasks.length });
      const sorted = [...tasks].sort((a, b) => (b.pinned ? 1 : 0) - (a.pinned ? 1 : 0) || activityTs(b) - activityTs(a));
      const groups = new Map();
      for (const t of sorted) {
        const g = t.pinned ? "置顶" : groupOf(t);
        if (!groups.has(g)) groups.set(g, []);
        groups.get(g).push(t);
      }
      for (const g of ["置顶", "今天", "昨天", "本周", "更早"]) {
        const list = groups.get(g);
        if (!list?.length) continue;
        out.push({ kind: "head", key: "h-" + g, label: g, count: list.length });
        for (const t of list) out.push({ kind: "task", key: "t-" + t.id, task: t });
      }
    }
    if (legacy.length) {
      out.push({ kind: "sechead", key: "h-legacy", label: "旧管线任务", count: legacy.length });
      for (const t of legacy) out.push({ kind: "task", key: "t-" + t.id, task: t, legacy: true });
    }
    return out;
  }, [tasks, legacy, conversationSections]);

  const virt = useVirtualizer({
    count: flat.length,
    getScrollElement: () => scrollRef.current,
    estimateSize: (i) => (flat[i].kind === "task" || flat[i].kind === "conv" ? ROW_H : HEAD_H),
    overscan: 12,
    getItemKey: i => flat[i]?.key ?? i,
  });

  const activeConv = convs.find((c) => String(c.id) === String(convId));

  return (
    <>
    {mobileOpen ? <button type="button" className="rail-scrim" aria-label="关闭侧栏遮罩" tabIndex={-1} onClick={() => setMobileOpen(false)} /> : null}
    <aside ref={railRef} aria-label="会话导航" className={"rail" + (railCollapsed ? " collapsed" : "") + (mobileOpen ? " rail--mobile-open" : "")}>
      {/* Brand row: the artex-harness mark + serif wordmark. Collapsed keeps only the mark. */}
      <div className="rail-head">
        {railCollapsed ? (
          <Tooltip content="展开侧栏" side="right">
            <IconButton size="1" aria-label="展开侧栏" onClick={() => setCollapsed(false)}>
              <PanelLeftOpen size={15} />
            </IconButton>
          </Tooltip>
        ) : (
          <>
            <span className="rail-brand"><BrandMark size={20} />artex-harness</span>
            <Box style={{ marginLeft: "auto", display: "flex", gap: 2 }}>
              <Tooltip content="命令面板 ⌘K">
                <IconButton size="1" aria-label="命令面板" onClick={onPalette}><Search size={14} /></IconButton>
              </Tooltip>
              <Tooltip content="收起侧栏">
                <IconButton className="rail-desktop-collapse" size="1" aria-label="收起侧栏" onClick={() => setCollapsed(true)}><PanelLeftClose size={14} /></IconButton>
              </Tooltip>
              <IconButton className="rail-mobile-close" aria-label="关闭侧栏" onClick={() => setMobileOpen(false)}><X size={18} /></IconButton>
            </Box>
          </>
        )}
      </div>

      {/* New conversation: the reference's circular plus chip on a full-width row. */}
      {railCollapsed ? (
        <Box px="2" pb="2" style={{ display: "flex", justifyContent: "center" }}>
          <Tooltip content="新建对话">
            <IconButton variant="soft" aria-label="新建对话" onClick={newConversation}><Plus size={15} /></IconButton>
          </Tooltip>
        </Box>
      ) : (
        <button type="button" className="new-row" onClick={newConversation}>
          <span className="plus-chip"><Plus size={13} /></span>
          新对话
        </button>
      )}

      {/* Session section: label + its two quiet actions, then the list. */}
      {!railCollapsed ? (
        <div className="group-head" style={{ paddingTop: 18 }}>
          会话
          <span className="group-actions">
            <Tooltip content="筛选">
              <IconButton size="1" aria-label="筛选" onClick={onFilter}><SlidersHorizontal size={12} /></IconButton>
            </Tooltip>
            <Tooltip content="新建任务（带目标）">
              <IconButton size="1" aria-label="新建任务" onClick={newConversation}><FolderPlus size={12} /></IconButton>
            </Tooltip>
            <Tooltip content={convSelecting ? "退出多选" : "多选删除对话"}>
              <Button size="1" variant={convSelecting ? "solid" : "ghost"}
                      onClick={() => { if (convSelecting) exitConvSelecting(); else setConvSelecting(true); }}>
                {convSelecting ? "退出多选" : "多选"}
              </Button>
            </Tooltip>
          </span>
        </div>
      ) : null}
      {!railCollapsed && (conversationSections.archivedCount > 0 || showArchived) ? (
        <button type="button" className="rail-archive-toggle" aria-pressed={showArchived} onClick={() => setShowArchived(value => !value)}>
          <Archive size={13} />{showArchived ? "隐藏已归档" : "查看已归档"} ({conversationSections.archivedCount})
        </button>
      ) : null}

      <div ref={scrollRef} className="ui-scroll" style={{ flex: 1, minHeight: 0, position: "relative" }}>
        <div style={{ height: virt.getTotalSize(), position: "relative" }}>
          {virt.getVirtualItems().map((vi) => {
            const item = flat[vi.index];
            const style = {
              position: "absolute", top: 0, left: 0, right: 0,
              transform: `translateY(${vi.start}px)`, height: vi.size,
            };
            if (item.kind === "head" || item.kind === "sechead" || item.kind === "dirhead") {
              return (
                <div key={item.key} style={style}
                     className={"group-head" + (item.kind === "sechead" ? " group-head--section" : item.kind === "dirhead" ? " group-head--dir" : "")}
                     title={item.title || undefined}>
                  <span className="group-head__label">{item.label}</span>
                  <span style={{ marginLeft: "auto", fontSize: 10, color: "var(--c-ink-4)" }}>{item.count}</span>
                </div>
              );
            }
            const t = item.task;
            if (item.kind === "conv") {
              const c = item.conv;
              return <ConversationHistoryRow key={item.key} conversation={c} style={style}
                active={String(c.id) === String(convId)} collapsed={railCollapsed}
                time={relTime({ created_at: c.updated_at || c.created_at })} onPick={pickConv}
                selecting={convSelecting} selected={selectedConvIds.has(Number(c.id))}
                onToggleSelect={() => toggleSelectedConv(c.id)}
                onChange={onConversationChange} onFork={branch => { onConversationFork?.(branch); setMobileOpen(false); }} />;
            }
            const active = String(t.id) === String(taskId);
            const isHover = hover === t.id;
            return (
              <ContextMenu.Root key={item.key}>
                <ContextMenu.Trigger>
                  <div style={style}
                       className={"row" + (active ? " active" : "")}
                       title={t.name || t.goal || t.description || "task " + t.id}
                       aria-label={railCollapsed ? (t.name || t.goal || t.description || "task " + t.id) : undefined}
                       aria-current={active ? "page" : undefined}
                       onMouseEnter={() => setHover(t.id)}
                       onMouseLeave={() => setHover((h) => (h === t.id ? null : h))}
                       onClick={() => pickTask(String(t.id))}
                       role="button" tabIndex={0}
                       onKeyDown={(e) => { if (e.target === e.currentTarget && (e.key === "Enter" || e.key === " ")) { e.preventDefault(); pickTask(String(t.id)); } }}>
                    <span className="dot" style={{ color: statusColor(t.status) }} />
                    {railCollapsed ? null : (
                      <span className="row-title">{t.name || t.goal || t.description || "task " + t.id}</span>
                    )}
                    {railCollapsed ? null : (
                      <span className="row-tail">
                        {isHover || active ? (
                          <DropdownMenu.Root>
                            <DropdownMenu.Trigger>
                              <IconButton size="1" aria-label="会话操作" onClick={(e) => e.stopPropagation()}>
                                <MoreHorizontal size={13} />
                              </IconButton>
                            </DropdownMenu.Trigger>
                            <DropdownMenu.Content align="end">
                              <DropdownMenu.Item onSelect={() => pickTask(String(t.id))}>打开</DropdownMenu.Item>
                              <DropdownMenu.Item onSelect={() => navigator.clipboard?.writeText(String(t.id))}>
                                <Copy size={12} /> 复制 ID #{t.id}
                              </DropdownMenu.Item>
                              <DropdownMenu.Item onSelect={() => patchTask(t.id, { pinned: !t.pinned }).catch((e) => toast.error(e.message))}>
                                <Pin size={12} /> {t.pinned ? "取消置顶" : "置顶"}
                              </DropdownMenu.Item>
                              <DropdownMenu.Item onSelect={() => { setRenaming(t); setNewName(t.name || ""); }}>
                                <Pencil size={12} /> 重命名
                              </DropdownMenu.Item>
                              <DropdownMenu.Separator />
                              <DropdownMenu.Item onSelect={() => authedFetch(`/api/tasks/${encodeURIComponent(t.id)}/archive`, { method: "POST", credentials: "include", headers: authHeaders() }).then((r) => assertOk(r, "归档失败")).then(() => onReload?.()).catch((e) => toast.error(e.message))}>
                                <Archive size={12} /> 归档
                              </DropdownMenu.Item>
                              <DropdownMenu.Item color="red"
                                                 onSelect={() => authedFetch(`/api/tasks/${encodeURIComponent(t.id)}`, { method: "DELETE", credentials: "include", headers: authHeaders() }).then((r) => assertOk(r, "删除失败")).then(() => onReload?.()).catch((e) => toast.error(e.message))}>
                                删除
                              </DropdownMenu.Item>
                            </DropdownMenu.Content>
                          </DropdownMenu.Root>
                        ) : null}
                        {(() => {
                          const f = t.findings || {};
                          const total = (f.critical || 0) + (f.high || 0) + (f.medium || 0) + (f.low || 0);
                          if (!total) return null;
                          return (
                            <span className="row-time"
                                  title={`发现 ${total} 条（严重 ${f.critical || 0} / 高 ${f.high || 0} / 中 ${f.medium || 0} / 低 ${f.low || 0}）`}
                                  style={{ color: f.critical ? "var(--red-9)" : "var(--c-ink-4)" }}>
                              发现 {total}
                            </span>
                          );
                        })()}
                        <span className="row-time">{relTime(t)}</span>
                      </span>
                    )}
                  </div>
                </ContextMenu.Trigger>
                <ContextMenu.Content>
                  <ContextMenu.Item onSelect={() => pickTask(String(t.id))}>打开</ContextMenu.Item>
                  <ContextMenu.Item onSelect={() => navigator.clipboard?.writeText(String(t.id))}>复制 ID</ContextMenu.Item>
                  <ContextMenu.Item onSelect={() => patchTask(t.id, { pinned: !t.pinned }).catch((e) => toast.error(e.message))}>
                    {t.pinned ? "取消置顶" : "置顶"}
                  </ContextMenu.Item>
                  <ContextMenu.Item onSelect={() => { setRenaming(t); setNewName(t.name || ""); }}>重命名</ContextMenu.Item>
                  <ContextMenu.Separator />
                                  <ContextMenu.Item onSelect={() => authedFetch(`/api/tasks/${encodeURIComponent(t.id)}/archive`, { method: "POST", credentials: "include", headers: authHeaders() }).then((r) => assertOk(r, "归档失败")).then(() => onReload?.()).catch((e) => toast.error(e.message))}>
                    归档
                  </ContextMenu.Item>
                  <ContextMenu.Item color="red"
                                                   onSelect={() => authedFetch(`/api/tasks/${encodeURIComponent(t.id)}`, { method: "DELETE", credentials: "include", headers: authHeaders() }).then((r) => assertOk(r, "删除失败")).then(() => onReload?.()).catch((e) => toast.error(e.message))}>
                    删除
                  </ContextMenu.Item>
                </ContextMenu.Content>
              </ContextMenu.Root>
            );
          })}
        </div>
      </div>

      {/* 对话多选操作条：全选 / 删除已选 / 取消。只在多选模式下出现。 */}
      {convSelecting && !railCollapsed ? (
        <div style={{ display: "flex", alignItems: "center", gap: 6, padding: "8px 10px", borderTop: "0.5px solid var(--c-border-1)" }}>
          <Text size="1">已选 {selectedConvIds.size} / {convs.length}</Text>
          <Box style={{ marginLeft: "auto", display: "flex", gap: 6 }}>
            <Button size="1" variant="ghost" onClick={toggleSelectAllConvs}>{allConvsSelected ? "取消全选" : "全选"}</Button>
            <Button size="1" variant="solid" color="red" disabled={!selectedConvIds.size || batchDeleting} onClick={() => setConfirmBatchDelete(true)}>删除</Button>
            <Button size="1" variant="ghost" onClick={exitConvSelecting}>取消</Button>
          </Box>
        </div>
      ) : null}

      {/* Foot: the account row, and the pending-approval bell beside it. */}
      <div className="rail-foot">
        {railCollapsed ? (
          <div className="rail-foot-row rail-foot-row--collapsed">
            <Tooltip content={pending.length ? `${pending.length} 个待审批` : "没有待审批"} side="right">
              <IconButton size="1" aria-label="通知" onClick={() => setNotif(true)}>
                <span style={{ position: "relative", display: "inline-flex" }}>
                  <Bell size={18} />
                  {pending.length ? <span className="notif-dot">{pending.length > 9 ? "9+" : pending.length}</span> : null}
                </span>
              </IconButton>
            </Tooltip>
            <Tooltip content="设置" side="right">
              <IconButton size="1" aria-label="设置" onClick={() => onOpenSettings?.()}><Settings size={18} /></IconButton>
            </Tooltip>
            <button className="avatar-btn" aria-label="账户与菜单" onClick={() => setAbout(true)}>
              <Avatar fallback="A" />
            </button>
          </div>
        ) : (
          <div className="rail-foot-row">
            <button className="avatar-btn" aria-label="账户与菜单" onClick={() => setAbout(true)}>
              <Avatar fallback="A" />
            </button>
            <Box style={{ minWidth: 0, flex: 1 }}>
              <div className="rail-account-name">artex-harness</div>
              <div className="rail-account-version">
                {version ? "v" + version : "本地"}
              </div>
            </Box>
            <Tooltip content={pending.length ? `${pending.length} 个待审批` : "没有待审批"}>
              <IconButton size="1" aria-label="通知" onClick={() => setNotif(true)}>
                <span style={{ position: "relative", display: "inline-flex" }}>
                  <Bell size={18} />
                  {pending.length ? <span className="notif-dot">{pending.length > 9 ? "9+" : pending.length}</span> : null}
                </span>
              </IconButton>
            </Tooltip>
            <Tooltip content="设置">
              <IconButton size="1" aria-label="设置" onClick={() => onOpenSettings?.()}><Settings size={18} /></IconButton>
            </Tooltip>
          </div>
        )}
      </div>

      {/* Rename dialog */}
      <Dialog.Root open={!!renaming} onOpenChange={(o) => !o && setRenaming(null)}>
        <Dialog.Content>
          <Dialog.Title>重命名会话</Dialog.Title>
          <Dialog.Description>名称只影响列表里的显示。</Dialog.Description>
          <TextField.Root value={newName} onChange={(e) => setNewName(e.target.value)} placeholder="例如：内网 8899 存活侦察" />
          <Flex gap="2" mt="4" justify="end">
            <Dialog.Close><Button variant="ghost">取消</Button></Dialog.Close>
            <Button variant="solid" onClick={async () => {
              try { await patchTask(renaming.id, { name: newName.trim() }); setRenaming(null); toast.success("已重命名"); }
              catch (e) { toast.error(e.message); }
            }}>保存</Button>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>

      {/* Approval queue */}
      <Dialog.Root open={notif} onOpenChange={setNotif}>
        <Dialog.Content>
          <Dialog.Title>待审批</Dialog.Title>
          <Dialog.Description>
            {pending.length ? `${pending.length} 个调用等待裁决；超过时限会按规则自动处理。` : "没有等待处理的审批。"}
          </Dialog.Description>
          {pending.map((p) => (
            <Box key={p.id} style={{ borderTop: "0.5px solid var(--c-border-1)", padding: "10px 0" }}>
              <Flex align="center" gap="2">
                <ShieldAlert size={13} color="var(--c-status-awaiting)" />
                <Text size="2" weight="medium">{p.tool || "工具"}</Text>
                <Badge variant="outline">#{p.id}</Badge>
                <Box style={{ marginLeft: "auto" }} />
                <Button size="1" variant="soft" color="red" onClick={() => decide(p.id, "deny")}>拒绝</Button>
                <Button size="1" variant="solid" onClick={() => decide(p.id, "allow")}>允许</Button>
              </Flex>
              <Text size="1" color="gray" as="div" className="mono" style={{ marginTop: 6, maxHeight: 80, overflow: "auto" }}>
                {p.input || p.detail || ""}
              </Text>
            </Box>
          ))}
        </Dialog.Content>
      </Dialog.Root>

      {/* 对话批量删除确认 */}
      <Dialog.Root open={confirmBatchDelete} onOpenChange={(o) => !o && setConfirmBatchDelete(false)}>
        <Dialog.Content>
          <Dialog.Title>删除 {selectedConvIds.size} 条对话？</Dialog.Title>
          <Dialog.Description>将删除所选对话及其消息记录，无法恢复。正在执行的轮次会停止。</Dialog.Description>
          <Flex gap="2" mt="4" justify="end">
            <Dialog.Close><Button variant="ghost">取消</Button></Dialog.Close>
            <Button variant="solid" color="red" disabled={batchDeleting} onClick={deleteSelectedConvs}>{batchDeleting ? "删除中…" : "删除"}</Button>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>

      {/* About */}
      <Dialog.Root open={about} onOpenChange={setAbout}>
        <Dialog.Content>
          <Dialog.Title>artex-harness</Dialog.Title>
          <Dialog.Description>单 agent 的渗透执行骨架：循环、状态、调度、留痕、干预、评测。</Dialog.Description>
          <Flex direction="column" gap="2">
            <Flex justify="between"><Text size="2" color="gray">版本</Text><Text size="2" className="mono">{version || "dev"}</Text></Flex>
            <Flex justify="between"><Text size="2" color="gray">会话</Text><Text size="2" className="mono">{tasks.length}</Text></Flex>
            <Flex justify="between"><Text size="2" color="gray">待审批</Text><Text size="2" className="mono">{pending.length}</Text></Flex>
          </Flex>
          <Separator style={{ margin: "14px 0" }} />
          <Text size="1" color="gray" as="div" style={{ lineHeight: 1.6 }}>
            仅限已获明确书面授权的系统使用。完整条款见仓库 DISCLAIMER.md。
          </Text>
          <Flex gap="2" mt="4" justify="end">
            <Button variant="ghost" onClick={() => setAbout(false)}>关闭</Button>
            <Button variant="soft" onClick={() => { onLogout?.(); setAbout(false); }}>
              <LogOut size={12} /> 退出登录
            </Button>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>
    </aside>
    </>
  );
}
