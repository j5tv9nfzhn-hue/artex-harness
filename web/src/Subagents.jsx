import { authedFetch, errorText } from "./lib/auth.js";
import { useCallback, useEffect, useRef, useState } from "react";
import Markdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { Badge, Box, Button, Card, Code, Flex, IconButton, ScrollArea, Separator, Text, Tooltip } from "./ui.jsx";
import { motion } from "motion/react";
import { ArrowLeft, CheckCircle2, ChevronRight, Clock, Loader2, RefreshCw, Square, Users, Wrench, X, XCircle } from "lucide-react";
import { toast } from "./toast.jsx";
import ThinkingBlock from "./ThinkingBlock.jsx";

/* 子代理侧栏（对照 DSH packages/client/ui-subagent）：
 *   section.title / section.empty   —— 分节标题与空态
 *   progress.*                      —— 进行中 / 已完成 / 失败 计数
 *   列表项                          —— 类型、状态、耗时、提示词
 *   点进去                          —— 该子代理自己的会话：思考 / 文本 / 工具调用与结果
 *   load.error / retry              —— 加载失败可重试，绝不静默
 *
 * 触发时机（读代码得出的，不是猜的）：
 *   · HARNESS 模式下没有 worker 池；派不派子代理由模型自己判断（Agent 工具）
 *   · 子代理定义里不含 Agent 工具 → 不会再派第三代（深度守卫见 agent/harness.go）
 *   · 每个子代理有自己的 10 分钟预算，父轮次被取消不会连带杀掉已在跑的子代理
 *
 * 数据：
 *   GET /api/harness/workers/{id}            → 去重后的委派列表（含 agent_id、耗时）
 *   GET /api/harness/subagent/{agent}?task=N → 该子代理的步骤（来自磁盘 sidechain）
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

const STATE = {
  running: { label: "运行中", color: "amber" },
  done: { label: "已完成", color: "green" },
  error: { label: "失败", color: "red" },
  interrupted: { label: "重启中断·待恢复", color: "amber" },
};

const AGENT_LABEL = { recon: "侦察", verify: "验证", general: "通用", explore: "侦察" };

export default function Subagents({ taskId, live, thinkingOpen = true, onClose }) {
  const [rows, setRows] = useState(null);       // null = 未加载
  const [err, setErr] = useState("");
  const [busy, setBusy] = useState(false);
  const [sel, setSel] = useState(null);         // 选中的委派
  const [detail, setDetail] = useState(null);   // {steps, note}
  const [detailErr, setDetailErr] = useState("");
  const [detailBusy, setDetailBusy] = useState(false);
  const alive = useRef(true);
  // 明细贴底跟随：打开明细默认贴底，新行到达时跟随；用户上滑读历史则立即脱离
  // （与主对话流同一套语义），滚回底部自动重连。列表视图不贴底（保持顶部）。
  const scrollRef = useRef(null);
  const stickRef = useRef(true);
  useEffect(() => { stickRef.current = true; }, [sel?.delegation_id, sel?.agent_id]);
  useEffect(() => {
    if (!sel || !stickRef.current) return;
    const el = scrollRef.current;
    if (!el) return;
    const raf = requestAnimationFrame(() => {
      if (stickRef.current && scrollRef.current) scrollRef.current.scrollTop = scrollRef.current.scrollHeight;
    });
    return () => cancelAnimationFrame(raf);
  });
  const onDetailWheel = (e) => {
    if (!sel) return;
    if (e.deltaY < 0) { stickRef.current = false; return; }
    const el = scrollRef.current;
    if (e.deltaY > 0 && el && el.scrollHeight - el.scrollTop - el.clientHeight < 24) stickRef.current = true;
  };
  const onDetailScroll = () => {
    if (!sel) return;
    const el = scrollRef.current;
    if (!el) return;
    stickRef.current = el.scrollHeight - el.scrollTop - el.clientHeight < 24;
  };

  const load = useCallback(async (silent) => {
    if (!taskId) { setRows([]); return; }
    if (!silent) setBusy(true);
    try {
      const d = await jget(`/api/harness/workers/${encodeURIComponent(taskId)}`);
      if (!alive.current) return;
      setRows(Array.isArray(d.delegations) ? d.delegations : []);
      setErr("");
    } catch (e) {
      if (!alive.current) return;
      setErr(e.message || "无法加载子智能体");
      if (!silent) setRows(null);
    } finally {
      if (alive.current && !silent) setBusy(false);
    }
  }, [taskId]);

  useEffect(() => { alive.current = true; load(false); return () => { alive.current = false; }; }, [load]);
  useEffect(() => { setSel(null); setDetail(null); setDetailErr(""); }, [taskId]);

  // 有子代理在跑、或主事件流还在跑时轮询；都停下就不再打扰后端。
  // 看明细时也继续刷新列表（不重置选中项），这样明细里的状态与实时预览能跟上。
  const anyRunning = (rows || []).some((r) => r.state === "running");
  useEffect(() => {
    if (!taskId) return;
    if (!anyRunning && live !== "streaming" && live !== "connecting") return;
    const t = setInterval(() => load(true), anyRunning ? 2000 : 4000);
    return () => clearInterval(t);
  }, [taskId, anyRunning, live, load]);

  const openDetail = useCallback(async (row, silent) => {
    if (!row?.agent_id && !row?.delegation_id) { setSel(row); setDetail(null); return; }
    if (!silent) { setSel(row); setDetail(null); setDetailErr(""); setDetailBusy(true); }
    try {
      // Live rows are read from the registry (no sidechain yet); finished rows
      // read their sidechain transcript. Both accept the same endpoint.
      const d = await jget(`/api/harness/subagent/${encodeURIComponent(row.agent_id || row.delegation_id)}?task=${encodeURIComponent(taskId)}&delegation=${encodeURIComponent(row.delegation_id || "")}`);
      if (!alive.current) return;
      setDetail(d);
    } catch (e) {
      if (alive.current && !silent) setDetailErr(e.message || "无法加载子代理明细");
    } finally {
      if (alive.current && !silent) setDetailBusy(false);
    }
  }, [taskId]);

  // The list refreshes every 2s while a child runs; the DETAIL pane must too,
  // or the operator has to refresh the browser to see progress. Poll the
  // selected row silently while it is running.
  useEffect(() => {
    if (!sel) return;
    const runningRow = (rows || []).find((r) => r.delegation_id && r.delegation_id === sel.delegation_id);
    if (!runningRow || runningRow.state !== "running") return;
    const t = setInterval(() => openDetail(runningRow, true), 1500);
    return () => clearInterval(t);
  }, [sel, rows, openDetail]);

  const total = (rows || []).length;
  const running = (rows || []).filter((r) => r.state === "running").length;
  const done = (rows || []).filter((r) => r.state === "done").length;
  const failed = (rows || []).filter((r) => r.state === "error").length;

  // 后台委派可单独停止（Sprint 3）。停止只影响这一个委派；同步委派随父轮次走，
  // 不在这里提供停止入口。
  async function stopDelegation(did) {
    try {
      const r = await authedFetch(`/api/harness/delegations/${encodeURIComponent(taskId)}/${encodeURIComponent(did)}/stop`, { method: "POST" });
      if (!r.ok) throw new Error(await errorText(r));
      toast.success(`已停止后台委派 #${did}`);
      load(true);
    } catch (e) { toast.error("停止失败：" + e.message); }
  }

  return (
    <div className="subpanel">
      <Flex align="center" gap="2" px="3" py="2" style={{ borderBottom: "1px solid var(--c-divider)" }}>
        {sel ? (
          <>
            <Tooltip content="返回子代理列表">
              <IconButton size="1" variant="ghost" aria-label="返回子代理列表"
                          onClick={() => { setSel(null); setDetail(null); setDetailErr(""); }}>
                <ArrowLeft size={13} />
              </IconButton>
            </Tooltip>
            <Text size="2" weight="medium">子代理明细</Text>
          </>
        ) : (
          <>
            <Users size={14} />
            <Text size="2" weight="medium">子智能体</Text>
          </>
        )}
        {!sel && total ? (
          <Flex gap="2" align="center" style={{ marginLeft: "auto" }}>
            {running ? <Badge size="1" variant="soft" color="amber">{running} 进行中</Badge> : null}
            {done ? <Badge size="1" variant="soft" color="green">{done} 已完成</Badge> : null}
            {failed ? <Badge size="1" variant="soft" color="red">{failed} 失败</Badge> : null}
          </Flex>
        ) : null}
        <Tooltip content="刷新">
          <IconButton size="1" variant="ghost" aria-label="刷新子智能体" style={{ marginLeft: sel || !total ? "auto" : 0 }}
                      onClick={() => {
                        if (sel?.agent_id) openDetail(sel);
                        else load(false);
                      }}>
            <RefreshCw size={12} className={busy || detailBusy ? "spin" : ""} />
          </IconButton>
        </Tooltip>
        <Tooltip content="关闭">
          <IconButton size="1" variant="ghost" aria-label="关闭子代理面板" onClick={onClose}><X size={13} /></IconButton>
        </Tooltip>
      </Flex>

      <ScrollArea ref={scrollRef} onWheel={onDetailWheel} onScroll={onDetailScroll} style={{ flex: 1, minHeight: 0 }}>
        <Box p="3">
          {sel ? (
            <SubagentDetail row={(rows || []).find((r) => r.delegation_id && r.delegation_id === sel.delegation_id) || sel}
                            detail={detail} err={detailErr} busy={detailBusy} thinkingOpen={thinkingOpen} onRetry={() => openDetail(sel)} />
          ) : (
            <SubagentList
              rows={rows} err={err} busy={busy} onRetry={() => load(false)}
              onOpen={openDetail} onStop={stopDelegation} anyRunning={anyRunning}
            />
          )}
        </Box>
      </ScrollArea>
    </div>
  );
}

function SubagentList({ rows, err, busy, onRetry, onOpen, onStop }) {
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

      {rows !== null && !total ? (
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

      <Flex direction="column" gap="2">
        {(rows || []).map((r) => {
          const st = STATE[r.state] || STATE.running;
          const clickable = !!r.agent_id;
          return (
            <motion.div key={r.delegation_id || ("act-" + r.activity_id)} initial={{ opacity: 0, y: 4 }} animate={{ opacity: 1, y: 0 }} transition={{ duration: 0.16 }}>
              <Card size="1" style={{ cursor: clickable ? "pointer" : "default" }}
                    onClick={clickable ? () => onOpen(r) : undefined}>
                <Flex direction="column" gap="2">
                  <Flex align="center" gap="2" wrap="wrap">
                    <Badge size="1" variant="soft" color="iris">{AGENT_LABEL[r.agent_type] || r.agent_type || "子代理"}</Badge>
                    {r.background ? <Badge size="1" variant="outline" color="purple">后台</Badge> : null}
                    <Badge size="1" variant="soft" color={st.color}>
                      {r.state === "running" ? <Loader2 size={10} className="spin" style={{ marginRight: 4 }} /> : null}
                      {st.label}
                    </Badge>
                    <Flex align="center" gap="1" style={{ marginLeft: "auto" }}>
                      <Clock size={11} color="var(--c-status-running)" />
                      <Text size="1" color="gray">{fmtDuration(r.duration_ms)}</Text>
                      {clickable ? <ChevronRight size={13} color="var(--c-ink-3)" /> : null}
                    </Flex>
                  </Flex>
                  {r.delegation_id && r.state === "running" ? (
                    <Button size="1" variant="soft" color="red"
                            onClick={(e) => { e.stopPropagation(); onStop?.(r.delegation_id); }}>
                      <Square size={11} /> 停止后台委派
                    </Button>
                  ) : null}
                  {r.prompt ? (
                    <Text size="1" color="gray" style={{ lineHeight: 1.55, display: "-webkit-box", WebkitLineClamp: 3, WebkitBoxOrient: "vertical", overflow: "hidden" }}>
                      {r.prompt}
                    </Text>
                  ) : null}
                  {!clickable ? (
                    <Text size="1" color="gray" style={{ opacity: 0.75 }}>没有落盘记录（子代理未真正运行，或运行在旧版本上）</Text>
                  ) : null}
                </Flex>
              </Card>
            </motion.div>
          );
        })}
      </Flex>
    </>
  );
}

/* A subagent's tool call uses the same folded idiom as the parent transcript:
 * 28px bar, expand for input/output. Nothing is truncated while closed. */
function SubagentToolStep({ s }) {
  const [open, setOpen] = useState(false);
  const preview = String(s.args || "").replace(/\s+/g, " ").trim();
  return (
    <div className={"tool-call" + (s.is_error ? " tool-call--error" : "")}>
      <button type="button" className="tool-call__head" aria-expanded={open} onClick={() => setOpen((v) => !v)}>
        <ChevronRight size={11} className="tool-call__chev" style={{ transform: open ? "rotate(90deg)" : "none" }} />
        <Wrench size={11} color="var(--c-accent)" />
        <Text size="1" weight="medium" className="tool-call__name">{s.tool}</Text>
        {preview ? <Text size="1" color="gray" className="tool-call__arg mono">{preview}</Text> : null}
        <Box style={{ marginLeft: "auto" }} />
        {s.result !== undefined ? <CheckCircle2 size={11} color={s.is_error ? "var(--c-status-bad)" : "var(--c-status-ok)"} /> : <Badge size="1" variant="soft" color="amber">running</Badge>}
      </button>
      {open ? (
        <div className="tool-call__body">
          <Text size="1" color="gray">输入</Text>
          <Code size="1" variant="ghost" className="mono">{s.args || "(无参数)"}</Code>
          {s.result !== undefined ? (
            <>
              <Text size="1" color="gray">输出</Text>
              <Code size="1" variant="ghost" color={s.is_error ? "red" : undefined} className="mono">{s.result || "(无输出)"}</Code>
            </>
          ) : null}
        </div>
      ) : null}
    </div>
  );
}

function SubagentDetail({ row, detail, err, busy, onRetry, thinkingOpen = true }) {
  const st = STATE[row.state] || STATE.running;
  const steps = (detail && detail.steps) || [];
  return (
    <Flex direction="column" gap="3">
      <Flex align="center" gap="2" wrap="wrap">
        <Badge size="1" variant="soft" color="iris">{AGENT_LABEL[row.agent_type] || row.agent_type || "子代理"}</Badge>
        <Badge size="1" variant="soft" color={st.color}>{st.label}</Badge>
        <Flex align="center" gap="1" style={{ marginLeft: "auto" }}>
          <Clock size={11} color="var(--c-status-running)" />
          <Text size="1" color="gray">{fmtDuration(row.duration_ms)}</Text>
        </Flex>
      </Flex>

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
                <ThinkingBlock text={row.live} defaultOpen={thinkingOpen} />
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

      {steps.map((s, i) => (
        <Flex key={i} direction="column" gap="1">
          <Flex align="center" gap="2">
            <Text size="1" color="gray" style={{ letterSpacing: ".06em" }}>
              {s.role === "user" ? "提示" : s.thinking ? "思考" : s.tool ? "工具" : "回复"}
            </Text>
            {s.ts ? <Text size="1" color="gray" style={{ opacity: 0.7 }}>{hhmmss(s.ts)}</Text> : null}
          </Flex>
          {s.text ? (s.role === "user" ? (
            <Text size="1" style={{ lineHeight: 1.65, whiteSpace: "pre-wrap" }}>{s.text}</Text>
          ) : (
            <div className="md">
              <Markdown remarkPlugins={[remarkGfm]}>{s.text}</Markdown>
            </div>
          )) : null}
          {s.thinking ? <ThinkingBlock text={s.thinking} defaultOpen={thinkingOpen} /> : null}
          {s.tool ? <SubagentToolStep s={s} /> : null}
          {!s.text && !s.thinking && !s.tool && s.result ? (
            <Code size="1" variant="ghost" className="mono" style={{ display: "block", maxHeight: 200, overflow: "auto" }}>{s.result}</Code>
          ) : null}
        </Flex>
      ))}
    </Flex>
  );
}
