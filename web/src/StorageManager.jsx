import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Badge, Box, Button, Card, Checkbox, Code, Dialog, Flex, ScrollArea, Text, TextField, Tooltip } from "./ui.jsx";
import { Copy, FolderOpen, HardDrive, RefreshCw, Trash2, Undo2 } from "lucide-react";
import { requestJSON } from "./lib/request.js";

/* 存储管理：数据目录的磁盘占用与批量文件操作。
 * 只管理 <data> 下的文件：永久删除不会删数据库里的对话/任务记录。
 * 时间线按最后修改时间倒序，占用按分类汇总，逐项显示大小。 */

const CATEGORY_LABEL = {
  sessions: "会话文件", tasks: "任务文件", transcripts: "转录", browser: "浏览器截图",
  delegations: "委派产物", traffic: "流量记录", evidence: "证据", checkpoints: "检查点", baselines: "基线",
};

function fmtSize(n) {
  if (!n) return "0 B";
  if (n >= 1 << 30) return (n / (1 << 30)).toFixed(2) + " GB";
  if (n >= 1 << 20) return (n / (1 << 20)).toFixed(1) + " MB";
  if (n >= 1 << 10) return (n / (1 << 10)).toFixed(1) + " KB";
  return n + " B";
}
function fmtTime(ts) {
  if (!ts) return "—";
  const d = new Date(ts);
  if (Number.isNaN(d.getTime())) return "—";
  return d.toLocaleString();
}

export default function StorageManager({ toast }) {
  const [data, setData] = useState(null);
  const [trash, setTrash] = useState([]);
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [selected, setSelected] = useState(() => new Set());
  const [target, setTarget] = useState("");
  const [confirm, setConfirm] = useState(null); // { kind: "delete"|"trash", count }
  const [tab, setTab] = useState("files");       // files | trash
  const alive = useRef(true);

  const load = useCallback(async () => {
    if (!alive.current) return;
    setBusy(true); setErr("");
    try {
      const [list, tr] = await Promise.all([
        requestJSON("/api/storage/list"),
        requestJSON("/api/storage/trash"),
      ]);
      if (!alive.current) return;
      setData(list);
      setTrash(tr.items || []);
    } catch (e) { if (alive.current) setErr(e.message); }
    finally { if (alive.current) setBusy(false); }
  }, []);
  useEffect(() => { alive.current = true; load(); const id = setInterval(load, 15000); return () => { alive.current = false; clearInterval(id); }; }, [load]);

  const items = data?.items || [];
  const keyOf = (it) => `${it.category}/${it.name}`;
  const selectedItems = useMemo(() => items.filter((it) => selected.has(keyOf(it))), [items, selected]);

  function toggle(it) {
    const k = keyOf(it);
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(k)) next.delete(k); else next.add(k);
      return next;
    });
  }
  const allSelected = items.length > 0 && selected.size === items.length;
  function toggleAll() { setSelected(allSelected ? new Set() : new Set(items.map(keyOf))); }

  const refs = () => selectedItems.map((it) => ({ category: it.category, name: it.name }));

  async function act(kind, extra = {}) {
    if (!resolve_ok(kind)) return;
    setBusy(true);
    try {
      const body = JSON.stringify({ items: refs(), ...extra });
      const r = await requestJSON(`/api/storage/${kind}`, { method: "POST", body });
      const done = r.deleted ?? r.trashed ?? r.copied ?? r.moved ?? 0;
      const failed = (r.failed || []).length;
      toast.success(`${done} 项已${kind === "delete" ? "永久删除" : kind === "trash" ? "移入垃圾桶" : kind === "copy" ? "复制" : "移动"}${failed ? `，${failed} 项失败` : ""}`);
      // The server pauses the embedded traffic recorder around traffic entries;
      // a restart failure must not be silent (capture would stay off).
      if (r.warning) toast.info(r.warning);
      setSelected(new Set());
      await load();
    } catch (e) { toast.error(e.message); }
    finally { setBusy(false); setConfirm(null); }
  }
  function resolve_ok(kind) {
    if (!selectedItems.length) { toast.error("请先选择条目"); return false; }
    if ((kind === "copy" || kind === "move") && !target.trim()) { toast.error("请先选择目标目录"); return false; }
    return true;
  }

  async function pickDir() {
    try {
      const d = await requestJSON("/api/storage/pick-dir", { method: "POST", body: "{}" });
      if (d.path) setTarget(d.path);
    } catch (e) { toast.error(e.message); }
  }

  async function emptyTrash(ids) {
    setBusy(true);
    try {
      const r = await requestJSON("/api/storage/trash/empty", { method: "POST", body: JSON.stringify({ ids: ids || [] }) });
      toast.success(`已清理 ${r.removed} 项`);
      await load();
    } catch (e) { toast.error(e.message); }
    finally { setBusy(false); }
  }
  async function restoreTrash(ids) {
    setBusy(true);
    try {
      const r = await requestJSON("/api/storage/trash/restore", { method: "POST", body: JSON.stringify({ ids }) });
      toast.success(`已恢复 ${r.restored} 项${(r.failed || []).length ? `，${r.failed.length} 项失败` : ""}`);
      if (r.warning) toast.info(r.warning);
      await load();
    } catch (e) { toast.error(e.message); }
    finally { setBusy(false); }
  }

  return (
    <Flex direction="column" gap="3">
      <Text size="1" color="gray">
        数据目录：<Code size="1">{data?.data_dir || "…"}</Code> · 合计 {fmtSize(data?.total)} · 垃圾桶 {fmtSize(data?.trash?.size)}（{data?.trash?.count || 0} 项）
      </Text>
      {err ? <Text size="1" color="red" role="alert">{err} <Button size="1" variant="soft" onClick={load}>重试</Button></Text> : null}

      {/* Occupancy by category */}
      <Card size="1">
        <Flex direction="column" gap="2">
          <Flex align="center" gap="2"><HardDrive size={13} /><Text size="2" weight="medium">占用分布</Text>
            <Box style={{ marginLeft: "auto" }} />
            <Button size="1" variant="ghost" disabled={busy} onClick={load}><RefreshCw size={12} className={busy ? "spin" : ""} /> 刷新</Button>
          </Flex>
          {(data?.categories || []).map((c) => {
            const size = data?.by_category?.[c.key] || 0;
            const pct = data?.total ? Math.round((size / data.total) * 100) : 0;
            return (
              <Flex key={c.key} align="center" gap="2">
                <Text size="1" style={{ width: 88 }}>{c.label}</Text>
                <span className="ctx-bar" style={{ flex: 1 }}><i style={{ width: pct + "%", background: "var(--c-accent)" }} /></span>
                <Text size="1" color="gray" className="mono" style={{ width: 90, textAlign: "right" }}>{fmtSize(size)}</Text>
              </Flex>
            );
          })}
        </Flex>
      </Card>

      {/* Tabs */}
      <Flex align="center" gap="2">
        <Button size="1" variant={tab === "files" ? "solid" : "soft"} onClick={() => setTab("files")}>文件</Button>
        <Button size="1" variant={tab === "trash" ? "solid" : "soft"} onClick={() => setTab("trash")}>垃圾桶 ({trash.length})</Button>
        <Box style={{ marginLeft: "auto" }} />
        {tab === "files" ? (
          <Flex gap="2" align="center" wrap="wrap" justify="end">
            <Button size="1" variant="ghost" onClick={toggleAll}>{allSelected ? "取消全选" : "全选"}</Button>
            <TextField.Root size="1" style={{ width: 260 }} placeholder="目标目录（绝对路径）" value={target} onChange={(e) => setTarget(e.target.value)} />
            <Tooltip content="浏览选择目标目录"><Button size="1" variant="ghost" onClick={pickDir}><FolderOpen size={12} /></Button></Tooltip>
            <Button size="1" variant="soft" disabled={busy} onClick={() => act("copy")}><Copy size={12} /> 复制</Button>
            <Button size="1" variant="soft" disabled={busy} onClick={() => act("move")}>移动</Button>
            <Button size="1" variant="soft" color="amber" disabled={busy} onClick={() => setConfirm({ kind: "trash", count: selected.size })}><Trash2 size={12} /> 垃圾桶</Button>
            <Button size="1" variant="solid" color="red" disabled={busy} onClick={() => setConfirm({ kind: "delete", count: selected.size })}>永久删除</Button>
          </Flex>
        ) : (
          <Flex gap="2">
            <Button size="1" variant="soft" disabled={busy || !trash.length} onClick={() => { restoreTrash(trash.map((t) => t.id)); }}><Undo2 size={12} /> 全部恢复</Button>
            <Button size="1" variant="solid" color="red" disabled={busy || !trash.length} onClick={() => emptyTrash([])}>清空垃圾桶</Button>
          </Flex>
        )}
      </Flex>

      {tab === "files" ? (
        <ScrollArea style={{ maxHeight: 420 }}>
          {items.map((it) => {
            const k = keyOf(it);
            const on = selected.has(k);
            return (
              <Flex key={k} align="center" gap="2" py="1" style={{ borderBottom: "1px solid var(--c-hover-plate)" }}>
                <Checkbox checked={on} onCheckedChange={() => toggle(it)} aria-label={`选择 ${it.name}`} />
                <Badge size="1" variant="soft">{CATEGORY_LABEL[it.category] || it.category}</Badge>
                <Text size="1" className="mono" truncate style={{ flex: 1 }} title={it.path}>{it.name}</Text>
                {it.conversation_id ? <Badge size="1" variant="outline">对话 #{it.conversation_id}</Badge> : null}
                <Text size="1" color="gray" className="mono">{fmtSize(it.size)}</Text>
                <Text size="1" color="gray" style={{ width: 150, textAlign: "right" }}>{fmtTime(it.mod_time)}</Text>
              </Flex>
            );
          })}
          {!items.length && !busy ? <Text size="1" color="gray" style={{ padding: 12 }}>数据目录是空的。</Text> : null}
        </ScrollArea>
      ) : (
        <ScrollArea style={{ maxHeight: 420 }}>
          {trash.map((t) => (
            <Flex key={t.id} align="center" gap="2" py="1" style={{ borderBottom: "1px solid var(--c-hover-plate)" }}>
              <Badge size="1" variant="soft">{CATEGORY_LABEL[t.category] || t.category || "—"}</Badge>
              <Text size="1" className="mono" truncate style={{ flex: 1 }}>{t.name}</Text>
              <Text size="1" color="gray" className="mono">{fmtSize(t.size)}</Text>
              <Text size="1" color="gray" style={{ width: 150, textAlign: "right" }}>{fmtTime(t.trashed_at)}</Text>
              <Button size="1" variant="ghost" disabled={busy} onClick={() => restoreTrash([t.id])}>恢复</Button>
            </Flex>
          ))}
          {!trash.length ? <Text size="1" color="gray" style={{ padding: 12 }}>垃圾桶是空的。</Text> : null}
        </ScrollArea>
      )}

      <Text size="1" color="gray">永久删除只删磁盘文件，不删除数据库里的对话/任务记录；彻底清理请到对话菜单删除记录。</Text>

      <Dialog.Root open={!!confirm} onOpenChange={(o) => !o && setConfirm(null)}>
        <Dialog.Content maxWidth="440px">
          <Dialog.Title>{confirm?.kind === "delete" ? `永久删除 ${confirm?.count} 项？` : `移入垃圾桶 ${confirm?.count} 项？`}</Dialog.Title>
          <Dialog.Description>
            {confirm?.kind === "delete"
              ? "文件将被立即删除且不可恢复。"
              : "将移动到数据目录下的垃圾桶，可恢复或再次清空。"}
          </Dialog.Description>
          <Flex gap="2" mt="4" justify="end">
            <Dialog.Close><Button variant="ghost">取消</Button></Dialog.Close>
            <Button variant="solid" color={confirm?.kind === "delete" ? "red" : undefined}
                    disabled={busy} onClick={() => act(confirm?.kind === "delete" ? "delete" : "trash")}>
              {confirm?.kind === "delete" ? "永久删除" : "移入垃圾桶"}
            </Button>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>
    </Flex>
  );
}
