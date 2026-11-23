import { useRef, useState } from "react";
import { Archive, ArchiveRestore, Copy, GitBranch, MoreHorizontal, Pencil, Pin, Trash2 } from "lucide-react";
import { Button, Checkbox, ContextMenu, Dialog, DropdownMenu, Flex, IconButton, TextField } from "./ui.jsx";
import { requestJSON } from "./lib/request.js";
import { toast } from "./toast.jsx";

/** Both menu entry points share actions, request locking and recovery feedback.
 *  多选态（3.33）：selecting 时行首改复选框，点行/回车/空格切换勾选，不打开
 *  对话、不弹右键菜单；行尾的 "…" 菜单也一并隐藏。 */
export default function ConversationHistoryRow({ conversation: c, active, collapsed, style, time, onPick, onChange, onFork, selecting, selected, onToggleSelect }) {
  const [dialog, setDialog] = useState(null);
  const [title, setTitle] = useState(c.title || "");
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const locked = useRef(false);
  const rowRef = useRef(null);
  const path = `/api/conversations/${encodeURIComponent(c.id)}`;
  const label = c.title || "新对话";
  const openDialog = kind => { setTitle(c.title || ""); setError(""); setDialog(kind); };

  async function mutate(kind, patch) {
    if (locked.current) return;
    locked.current = true; setBusy(true); setError("");
    try {
      if (kind === "delete") {
        await requestJSON(path, { method: "DELETE" });
        onChange?.(c, { removed: true });
        toast.success("已删除对话");
      } else if (kind === "fork") {
        const branch = await requestJSON(`${path}/fork`, { method: "POST", body: "{}" }, { timeoutMs: 60000 });
        onFork?.(branch);
        toast.success("已创建独立分支");
      } else {
        const updated = await requestJSON(path, { method: "PATCH", body: JSON.stringify(patch) });
        onChange?.(updated);
        toast.success(kind === "rename" ? "已重命名对话" : kind === "archive" ? (patch.archived ? "已归档，可在已归档对话中恢复" : "已恢复对话") : patch.pinned ? "已置顶对话" : "已取消置顶");
      }
      setDialog(null);
    } catch (e) {
      setError(e.message);
      toast.error(e.message);
    } finally { locked.current = false; setBusy(false); }
  }

  const items = Menu => <>
    <Menu.Item onSelect={() => onPick(String(c.id))}>打开对话</Menu.Item>
    <Menu.Item onSelect={async () => {
      try { await navigator.clipboard.writeText(String(c.id)); toast.success("已复制对话 ID"); }
      catch { toast.error("复制失败，请检查浏览器剪贴板权限"); }
    }}><Copy size={13} />复制 ID</Menu.Item>
    <Menu.Separator />
    <Menu.Item disabled={busy} onSelect={() => mutate("pin", { pinned: !c.pinned })}><Pin size={13} />{c.pinned ? "取消置顶" : "置顶"}</Menu.Item>
    <Menu.Item disabled={busy} onSelect={() => openDialog("rename")}><Pencil size={13} />重命名</Menu.Item>
    <Menu.Item disabled={busy || c.running} title={c.running ? "请先停止正在运行的对话" : "从当前完整历史创建独立分支"} onSelect={() => openDialog("fork")}>
      <GitBranch size={13} />{c.running ? "分支（请先停止对话）" : "创建分支"}
    </Menu.Item>
    <Menu.Item disabled={busy || (c.running && !c.archived)} title={c.running && !c.archived ? "请先停止正在运行的对话" : undefined}
      onSelect={() => mutate("archive", { archived: !c.archived })}>
      {c.archived ? <ArchiveRestore size={13} /> : <Archive size={13} />}{c.archived ? "恢复对话" : c.running ? "归档（请先停止对话）" : "归档"}
    </Menu.Item>
    <Menu.Separator />
    <Menu.Item color="red" disabled={busy} onSelect={() => openDialog("delete")}><Trash2 size={13} />删除</Menu.Item>
  </>;

  return <>
    <ContextMenu.Root>
      <ContextMenu.Trigger>
        <div ref={rowRef} style={style} className={`row conversation-row${active ? " active" : ""}${selected ? " selected" : ""}`} role="button" tabIndex={0}
          data-conversation-id={c.id} aria-current={active ? "page" : undefined} aria-busy={busy}
          aria-label={collapsed ? label : undefined} title={`${label}${c.parent_id ? ` · 分支自 #${c.parent_id}` : ""}${c.archived ? " · 已归档" : ""}`}
          onClick={() => { if (selecting) onToggleSelect?.(); else onPick(String(c.id)); }}
          onContextMenu={selecting ? (e) => { e.preventDefault(); e.stopPropagation(); } : undefined}
          onKeyDown={e => { if (e.target === e.currentTarget && (e.key === "Enter" || e.key === " ")) { e.preventDefault(); if (selecting) onToggleSelect?.(); else onPick(String(c.id)); } }}>
          {selecting
            ? <Checkbox checked={selected} onCheckedChange={() => onToggleSelect?.()} onClick={(e) => e.stopPropagation()} aria-label={`选择对话 ${label}`} />
            : <span className="dot" style={{ color: c.running ? "var(--c-status-running)" : "var(--c-ink-4)" }} />}
          {!collapsed ? <>
            <span className="row-title">{label}</span>
            {c.pinned ? <Pin size={11} aria-label="已置顶" /> : null}
            {c.parent_id ? <GitBranch size={11} aria-label="分支对话" /> : null}
            {c.archived ? <Archive size={11} aria-label="已归档" /> : null}
            <span className="row-tail">
              {selecting ? null : (
              <DropdownMenu.Root>
                <DropdownMenu.Trigger>
                  <IconButton size="1" aria-label={`对话操作：${label}`} className="conversation-row__menu" onClick={e => e.stopPropagation()}><MoreHorizontal size={14} /></IconButton>
                </DropdownMenu.Trigger>
                <DropdownMenu.Content align="end">{items(DropdownMenu)}</DropdownMenu.Content>
              </DropdownMenu.Root>
              )}
              <span className="row-time">{time}</span>
            </span>
          </> : null}
        </div>
      </ContextMenu.Trigger>
      <ContextMenu.Content>{items(ContextMenu)}</ContextMenu.Content>
    </ContextMenu.Root>
    <Dialog.Root open={!!dialog} onOpenChange={open => { if (!open && !busy) setDialog(null); }}>
      <Dialog.Content maxWidth="440px">
        <Dialog.Title>{dialog === "rename" ? "重命名对话" : dialog === "fork" ? "创建对话分支" : "删除对话"}</Dialog.Title>
        <Dialog.Description>
          {dialog === "rename" ? "名称只影响对话列表和标签显示，最多 200 个字符。" : dialog === "fork"
            ? `从「${label}」的完整历史创建独立对话。新分支保留上下文，不会自动运行；后续消息互不影响。`
            : `将删除「${label}」及其消息记录，无法恢复。${c.running ? "正在执行的轮次会停止。" : ""}需要保留记录时可选择归档。`}
        </Dialog.Description>
        {dialog === "rename" ? <TextField.Root aria-label="对话名称" value={title} onChange={e => setTitle(e.target.value)} disabled={busy} maxLength={200}
          onKeyDown={e => { if (e.key === "Enter" && !e.nativeEvent.isComposing && title.trim()) { e.preventDefault(); void mutate("rename", { title: title.trim() }); } }} /> : null}
        {error ? <p className="conversation-action-error" role="alert">{error}</p> : null}
        <Flex justify="end" gap="2" mt="4">
          <Button variant="ghost" disabled={busy} onClick={() => setDialog(null)}>取消</Button>
          <Button variant={dialog === "delete" ? "soft" : "solid"} color={dialog === "delete" ? "red" : undefined} disabled={busy || (dialog === "rename" && !title.trim())}
            onClick={() => mutate(dialog, dialog === "rename" ? { title: title.trim() } : undefined)}>
            {busy ? "处理中…" : dialog === "rename" ? "保存名称" : dialog === "fork" ? "创建分支" : "删除对话"}
          </Button>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  </>;
}
