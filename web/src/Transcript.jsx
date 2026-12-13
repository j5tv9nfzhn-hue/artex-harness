import { memo, useRef, useSyncExternalStore } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { CheckCircle2, ChevronRight, Copy, FileText, ShieldAlert, Undo2, Wrench } from "lucide-react";
import { Badge, Box, Button, Card, Code, Flex, IconButton, Text, Tooltip } from "./ui.jsx";
import ThinkingLine from "./ThinkingLine.jsx";
import { ProcessGroup, TurnWorklog } from "./Process.jsx";
import { useDisclosure } from "./hooks/useDisclosure.js";
import { useInnerFollow } from "./hooks/useInnerFollow.js";
import { approvals, approvalLabel } from "./lib/approvals.js";
import { toast } from "./toast.jsx";

export async function copyTranscriptText(text) {
  try {
    if (!navigator.clipboard?.writeText) throw new Error("浏览器不允许访问剪贴板");
    await navigator.clipboard.writeText(text);
    toast.success("已复制");
  } catch (e) { toast.error("复制失败：" + e.message); }
}

/** Main and child transcripts share rendering, never their state/usage scope. */
const TranscriptRow = memo(function TranscriptRow({ row, convId, scope = convId, thinkingOpen = false, onRollback }) {
  const renderRow = child => <TranscriptRow key={child.key} row={child} convId={convId} scope={scope} thinkingOpen={thinkingOpen} onRollback={onRollback} />;
  if (row.type === "turnlog") return <TurnWorklog row={row} scope={scope} renderRow={renderRow} />;
  if (row.type === "process") return <ProcessGroup row={row} scope={scope} renderRow={renderRow} />;
  if (row.type === "boundary" || row.structural) return null;
  if (row.type === "approval") return <ApprovalRow row={row} scope={scope} />;
  if (row.type === "toolgroup") return <ToolGroup row={row} scope={scope} />;
  if (row.type === "tool") return <ToolRow row={row} scope={scope} />;
  if (row.role === "thinking") return <ThinkingLine rowKey={`${scope}:${row.key}`} text={row.text} live={!!row.draft} defaultOpen={thinkingOpen} />;
  if (row.type === "notification" || (row.role === "user" && row.origin === "delegation") || (row.role === "user" && String(row.text || "").trimStart().startsWith("<task-notification>"))) return <DelegationNotice row={row} scope={scope} />;
  if (row.role === "notice" || row.type === "event") return <EventNotice row={row} scope={scope} />;
  if (row.role === "user") return <UserMessage row={row} convId={convId} onRollback={onRollback} />;
  return <AssistantMessage row={row} />;
});
export default TranscriptRow;

function UserMessage({ row, convId, onRollback }) {
  const delivery = row.insertState || row.insert_state || "queued";
  return <div className="user-row" data-item-key={row.key}>
    <Card size="1" style={{ background: "var(--c-selected)", maxWidth: "78%" }}>
      {row.insert ? <div style={{ marginBottom: 4 }}><Badge size="1" variant="soft" color={delivery === "delivered" ? "green" : "amber"}>
        {row.insert === "interrupt" ? "插队 · 打断请求" : "插队"} · {delivery === "delivered" ? "已送达" : "等待送达"}
      </Badge></div> : null}
      {row.text ? <Text size="2" style={{ whiteSpace: "pre-wrap", lineHeight: 1.6 }}>{row.text}</Text> : null}
      {(row.attachments || []).length ? <div className="user-atts">{row.attachments.map(a => {
        const url = `/api/conversations/${encodeURIComponent(convId)}/file?path=${encodeURIComponent(a.path)}`;
        return a.image || /\.(png|jpe?g|gif|webp)$/i.test(a.path)
          ? <a key={a.path} href={url} target="_blank" rel="noreferrer" className="user-att"><img className="user-att__img" alt={a.name} src={url} loading="lazy" /></a>
          : <a key={a.path} href={url} target="_blank" rel="noreferrer" className="user-att user-att--file"><FileText size={12} /><span className="user-att__name">{a.name}</span></a>;
      })}</div> : null}
    </Card>
    <div className="user-row__actions">
      <Tooltip content="复制这条消息"><IconButton size="1" variant="ghost" color="gray" aria-label="复制这条消息" onClick={() => copyTranscriptText(row.text || "")}><Copy size={12} /></IconButton></Tooltip>
      {onRollback && row.seq != null ? <Tooltip content="撤回这条消息及其后续内容，可选恢复文件"><IconButton size="1" variant="ghost" color="gray" aria-label="回滚到这条消息之前" onClick={() => onRollback(row)}><Undo2 size={12} /></IconButton></Tooltip> : null}
    </div>
  </div>;
}

function AssistantMessage({ row }) {
  return <div className="msg-wrap" data-item-key={row.key} data-streaming={row.draft || undefined}>
    <IconButton size="1" variant="ghost" color="gray" className="msg-copy" aria-label="复制这条消息" onClick={() => copyTranscriptText(row.text || "")}><Copy size={12} /></IconButton>
    {row.isError ? <Badge size="1" color="red" role="alert">生成失败，请查看原因后重试</Badge> : null}
    <div className="md"><Markdown remarkPlugins={[remarkGfm]} components={{ pre: CodeBlock }}>{row.text || ""}</Markdown></div>
  </div>;
}

export function EventNotice({ row, scope = "" }) {
  const [open, setOpen] = useDisclosure(`${scope}:notice:${row.key}`, false);
  const body = String(row.detail || row.text || "");
  const label = String(row.summary || row.text || row.kind || "系统事件").split("\n")[0];
  const hasDetails = !!body && (body !== label || row.type === "event");
  return <div className="event-notice" data-item-key={row.key}>
    <div className="notice-divider" role="status">
      <span className="notice-divider__line" aria-hidden="true" />
      <button type="button" className={"notice-divider__text" + (row.isError ? " is-error" : "")} title={label}
        disabled={!hasDetails} aria-expanded={hasDetails ? open : undefined} onClick={() => setOpen(v => !v, { user: true })}>
        {label}{hasDetails ? <ChevronRight size={11} className={"process-chev" + (open ? " is-open" : "")} /> : null}
      </button>
      <span className="notice-divider__line" aria-hidden="true" />
    </div>
    {hasDetails && open ? <pre className="event-notice__detail">{body}</pre> : null}
  </div>;
}

function DelegationNotice({ row, scope }) {
  const [open, setOpen] = useDisclosure(`${scope}:task:${row.key}`, false);
  const text = String(row.text || "");
  const tag = name => {
    const start = text.indexOf(`<${name}>`), end = text.indexOf(`</${name}>`, start + name.length + 2);
    return start >= 0 && end >= 0 ? text.slice(start + name.length + 2, end).trim() : "";
  };
  const status = tag("status") || row.status;
  return <div className="task-note" data-item-key={row.key}>
    <button type="button" className="task-note__head" aria-expanded={open} onClick={() => setOpen(v => !v, { user: true })}>
      <CheckCircle2 size={12} /><Text size="1" weight="medium">子代理完成通知</Text>
      {status ? <Badge size="1" variant="soft" color={status === "done" || status === "completed" ? "green" : "red"}>{status}</Badge> : null}
      <Text size="1" color="gray" className="task-note__summary">{tag("summary") || row.summary || "后台子代理已完成"}</Text>
      <ChevronRight size={11} className={"process-chev" + (open ? " is-open" : "")} />
    </button>
    {open ? <Code size="1" variant="ghost" className="mono task-note__body">{text}</Code> : null}
  </div>;
}

const stopInnerGesture = event => event.stopPropagation();

export function ToolRow({ row, scope = "" }) {
  const [open, setOpen] = useDisclosure(`${scope}:tool:${row.key}`, false);
  const preview = String(row.args || "").replace(/\s+/g, " ").trim();
  const error = String(row.result || "").replace(/\s+/g, " ").trim();
  return <div className="tool-call-wrap" data-item-key={row.key}>
    <div className={"tool-call" + (row.isError ? " tool-call--error" : "")}>
      <button type="button" className="tool-call__head" aria-expanded={open} onClick={() => setOpen(v => !v, { user: true })}>
        <ChevronRight size={11} className={"process-chev" + (open ? " is-open" : "")} /><Wrench size={11} />
        <Text size="1" weight="medium" className="tool-call__name">{row.name || "工具"}</Text>
        {preview ? <Text size="1" color="gray" className="tool-call__arg mono" title={preview}>{preview}</Text> : null}
        {row.isError && error ? <Text size="1" className="tool-call__err mono" title={error}>{error}</Text> : null}
        <Box style={{ marginLeft: "auto" }} />
        {row.done ? row.isError ? <span className="tool-call__state is-error">{row.status === "denied" ? "已拒绝" : "失败"}</span> : null
          : <span className="tool-call__state"><span className="tool-call__dot" aria-hidden="true" />运行中</span>}
      </button>
      {open ? <div className="tool-call__body">
        <Flex align="center" gap="2"><Text size="1" color="gray">输入</Text><Box style={{ marginLeft: "auto" }} /><IconButton size="1" variant="ghost" color="gray" aria-label="复制这次工具调用" onClick={() => copyTranscriptText(`${row.name}\n${row.args || ""}\n${row.result ?? ""}`)}><Copy size={11} /></IconButton></Flex>
        <Code size="1" variant="ghost" className="mono" onWheel={stopInnerGesture} onTouchMove={stopInnerGesture}>{row.args || "(无参数)"}</Code>
        {row.result !== undefined ? <><Text size="1" color="gray">输出</Text><Code size="1" variant="ghost" className="mono" onWheel={stopInnerGesture} onTouchMove={stopInnerGesture} style={row.isError ? { color: "var(--c-status-bad)" } : undefined}>{row.result || "(无输出)"}</Code></> : null}
      </div> : null}
    </div>
  </div>;
}

function ToolGroup({ row, scope }) {
  const [open, setOpen] = useDisclosure(`${scope}:toolgroup:${row.key}`, false);
  const follow = useInnerFollow(open, row.items, `${scope}:toolgroup:${row.key}`);
  return <div className="tool-call-wrap"><div className="tool-call">
    <button type="button" className="tool-call__head" aria-expanded={open} onClick={() => setOpen(v => !v, { user: true })}>
      <ChevronRight size={11} className={"process-chev" + (open ? " is-open" : "")} /><Wrench size={11} /><Text size="1" className="tool-call__name">{row.name || "工具"} × {row.items.length}</Text>
    </button>
    {open ? <div className="tool-call__scroll" ref={follow.ref} onScroll={follow.onScroll} onWheel={follow.onWheel} onTouchStart={follow.onTouchStart} onTouchMove={follow.onTouchMove} onPointerDown={follow.onPointerDown} onKeyDown={follow.onKeyDown} tabIndex={0}>
      {row.items.map(item => <ToolRow key={item.key} row={item} scope={scope} />)}
    </div> : null}
  </div></div>;
}

function ApprovalRow({ row, scope }) {
  const store = approvals.entry(row.pendingId);
  const state = useSyncExternalStore(store.subscribe, store.getSnapshot, store.getSnapshot);
  const [showInput, setShowInput] = useDisclosure(`${scope}:approval:${row.key}`, false);
  const pending = state.status === "pending";
  const enabled = !!row.pendingId && !!state.record && pending && !state.loading && !state.deciding;
  let pretty = row.input || "";
  try { pretty = JSON.stringify(JSON.parse(pretty), null, 2); } catch { /* Non-JSON inputs remain complete plain text. */ }
  return <Card size="1" className="approval-card" data-item-key={row.key}>
    <Flex direction="column" gap="2">
      <Flex align="center" gap="2"><ShieldAlert size={13} /><Text size="1" weight="medium">需要审批：{row.tool || "工具"}</Text><Badge size="1" color={pending ? "amber" : "gray"}>{approvalLabel(state.status)}</Badge></Flex>
      <Code size="1" className="mono" onWheel={stopInnerGesture} onTouchMove={stopInnerGesture} style={{ display: "block", maxHeight: showInput ? 300 : 52, overflow: "auto", whiteSpace: "pre-wrap" }}>{pretty || "(无参数)"}</Code>
      {state.record?.reason ? <Text size="1" color="gray">{state.record.reason}</Text> : null}
      {state.error ? <div role="alert"><Text size="1" color="red">{state.error}</Text><Button size="1" variant="ghost" onClick={store.refresh}>重试核对状态</Button></div> : null}
      {!row.pendingId ? <Text size="1" color="amber">审批编号尚未同步，请重试加载会话。</Text> : null}
      <Flex gap="2" align="center">
        <Button size="1" variant="soft" onClick={() => setShowInput(v => !v, { user: true })}>{showInput ? "收起完整输入" : "显示完整输入"}</Button><Box style={{ marginLeft: "auto" }} />
        {pending ? <><Button size="1" variant="soft" color="red" disabled={!enabled} onClick={() => store.decide("deny")}>拒绝</Button><Button size="1" variant="solid" color="green" disabled={!enabled} onClick={() => store.decide("allow")}>{state.deciding ? "核对中…" : "允许"}</Button></> : null}
      </Flex>
    </Flex>
  </Card>;
}

function CodeBlock({ children }) {
  const ref = useRef(null);
  return <div style={{ position: "relative" }}>
    <IconButton size="1" variant="ghost" color="gray" aria-label="复制代码" style={{ position: "absolute", top: 6, right: 6 }} onClick={() => copyTranscriptText(ref.current?.innerText || "")}><Copy size={12} /></IconButton>
    <pre ref={ref}>{children}</pre>
  </div>;
}
