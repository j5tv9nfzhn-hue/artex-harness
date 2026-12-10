import { requestJSON } from "./lib/request.js";
import { useEffect, useId, useRef, useState } from "react";
import { Button, Dialog, Flex, IconButton, Select, Text, TextArea, Tooltip } from "./ui.jsx";
import { ArrowUp, CornerDownLeft, FileText, LoaderCircle, OctagonX, Paperclip, ShieldCheck, SlidersHorizontal, Square, X, Zap } from "lucide-react";
import { modelLabel } from "./lib/providers.js";
import { conversationProfileId, effortValidForProfile, reasoningOptionsForProfile } from "./lib/models.js";
import { conversationControls, draftAfterSend } from "./lib/conversations.js";
import { looksLikeTaskIntent } from "./lib/subagentOpening.js";
import { toast } from "./toast.jsx";

const EFFORT_LABEL = { low: "低", medium: "中", high: "高", minimal: "极低", xhigh: "极高", max: "最高" };

export default function Composer({
  convId, conversation, profiles = [], profilesLoading = false, profilesError = "", onReloadModels,
  conversationRunning = false, runningKnown = false, feedRefreshing = false, draft = null,
  onSent, onStopped, onRefresh, onTuned, onOpenPermissions, archived = false,
}) {
  const draftKey = convId ? `artex.draft.conv.${convId}` : "";
  const [text, setText] = useState(() => { try { return draftKey ? localStorage.getItem(draftKey) || "" : ""; } catch { return ""; } });
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const [runPending, setRunPending] = useState(false);
  const runLatch = useRef(false);
  const [stopPhase, setStopPhase] = useState("");
  const stopping = useRef(false);
  const [tuning, setTuning] = useState("");
  const tuningRequest = useRef(null);
  const [optimisticProfile, setOptimisticProfile] = useState(null);
  const [optimisticEffort, setOptimisticEffort] = useState(null);
  const [usage, setUsage] = useState(null);
  // Live token-rate estimate derived from the streaming draft. The provider only
  // reports usage at the END of a model turn, so without this the meter would sit
  // frozen (and tok/s would read 0) for the whole turn. It runs alongside the
  // measured value and is replaced the moment real usage lands.
  const liveRef = useRef({ chars: 0, at: 0, tps: 0, start: 0 });
  const [live, setLive] = useState(null);
  const taRef = useRef(null);
  const [files] = useState([]);
  // 附件：上传落会话目录，发送时随消息交给服务端；图片在模型声明视觉时内联。
  const [atts, setAtts] = useState([]);
  const [uploading, setUploading] = useState(false);
  const fileRef = useRef(null);
  const [mention, setMention] = useState(null);
  const sending = useRef(false);
  const composing = useRef(false);
  // 开局派发策略（设置 → 运行开关）：auto=模型自主；confirm=首条任务型消息先弹窗；
  // off=服务端直接不给 Agent 工具。模式在挂载时读一次设置即可（改后新会话生效）。
  const [openingMode, setOpeningMode] = useState("auto");
  const [openingAsk, setOpeningAsk] = useState(false);
  const [interruptAsk, setInterruptAsk] = useState(false);
  const openingResolve = useRef(null);
  useEffect(() => {
    let dead = false;
    requestJSON("/api/settings").then((d) => { if (!dead) setOpeningMode(d?.subagent_opening_mode || "auto"); }).catch(() => {});
    return () => { dead = true; };
  }, []);
  const chooseOpening = (allow) => {
    setOpeningAsk(false);
    const resolve = openingResolve.current;
    openingResolve.current = null;
    resolve?.(allow);
  };
  const hintId = useId();
  const errorId = useId();
  const mounted = useRef(false);
  const requests = useRef(new Set());
  const sessionKey = convId ? `conv:${convId}` : "draft";
  const session = useRef(sessionKey);
  session.current = sessionKey;
  useEffect(() => {
    mounted.current = true;
    const pending = requests.current;
    return () => { mounted.current = false; pending.forEach(ac => ac.abort()); pending.clear(); };
  }, []);
  useEffect(() => {
    try {
      if (draftKey) { if (text) localStorage.setItem(draftKey, text); else localStorage.removeItem(draftKey); }
    } catch { /* Editing remains available when browser storage is full. */ }
  }, [draftKey, text]);

  // Only a completed observation can release the local latch after POST. A
  // connecting/reconnecting feed says nothing about whether a turn is running.
  useEffect(() => {
    if (!convId || busy || !runningKnown || feedRefreshing) return;
    runLatch.current = false;
    setRunPending(false);
    if (!conversationRunning && stopPhase === "waiting") setStopPhase("");
  }, [convId, busy, runningKnown, feedRefreshing, conversationRunning, stopPhase]);

  useEffect(() => {
    if (stopPhase !== "waiting") return;
    const timer = setTimeout(() => {
      setStopPhase("");
      setErr("尚未确认生成已停止，请检查连接后重试停止。草稿已保留。");
    }, 15000);
    return () => clearTimeout(timer);
  }, [stopPhase]);

  function beginRequest() {
    const ac = new AbortController();
    const key = sessionKey;
    requests.current.add(ac);
    return { ac, current: () => mounted.current && !ac.signal.aborted && session.current === key };
  }

  // The conversation owns model + depth: no task is needed for either.
  const inheritedProfile = conversationProfileId(conversation, profiles);
  const profileId = optimisticProfile ?? inheritedProfile;
  const effort = optimisticEffort ?? conversation?.reasoning_effort ?? "";
  const current = profiles.find(p => String(p.id) === profileId);
  const effortOptions = reasoningOptionsForProfile(current);
  const generating = !!convId && (conversationRunning || runPending);
  const controls = conversationControls({ selected: convId, archived, running: generating, sending: busy, stopping: !!stopPhase });
  const active = controls.canEdit;

  // Live meter: real usage rows only. Poll faster while a turn streams.
  // Switching conversations must not keep showing the previous one's meter
  // until the first fetch lands (that stale value rode along with the 100%
  // flash), and overlapping polls are sequence-guarded so a slow response
  // issued during the inter-run gap cannot overwrite a newer normal one.
  useEffect(() => { setUsage(null); }, [convId]);
  useEffect(() => {
    if (!convId) { setUsage(null); return; }
    let dead = false;
    let seq = 0;
    const load = async () => {
      const mine = ++seq;
      try {
        const d = await requestJSON(`/api/conversations/${encodeURIComponent(convId)}/budget`);
        if (!dead && mine === seq) setUsage(d);
      } catch { /* meter is supplemental */ }
    };
    load();
    const id = setInterval(load, generating ? 900 : 3000);
    return () => { dead = true; clearInterval(id); };
  }, [convId, generating]);

  // Streaming draft → live rate. Count characters actually streamed and derive
  // tok/s over a short sliding window (~3.5 chars/token for English/code). This
  // is an estimate; the measured value takes over when a usage row arrives and
  // is always preferred in the label.
  useEffect(() => {
    const now = performance.now();
    const chars = draft?.text ? draft.text.length : 0;
    const s = liveRef.current;
    if (!chars) { s.chars = 0; s.at = 0; s.tps = 0; s.start = 0; setLive(null); return; }
    if (!s.start) s.start = now;
    if (s.at && chars > s.chars) {
      const dt = (now - s.at) / 1000;
      if (dt >= 0.35) {
        const tok = (chars - s.chars) / 3.5;
        const inst = tok / dt;
        // Exponential smoothing so the readout is steady, not jittery.
        s.tps = s.tps ? s.tps * 0.6 + inst * 0.4 : inst;
      }
    }
    s.chars = chars;
    s.at = now;
    setLive({ tps: s.tps, chars });
  }, [draft?.text]);

  // Clear the live estimate once the turn stops (measured usage takes over).
  useEffect(() => {
    if (!generating) { liveRef.current = { chars: 0, at: 0, tps: 0, start: 0 }; setLive(null); }
  }, [generating]);

  async function uploadFiles(list) {
    if (!convId || !list?.length) return;
    setUploading(true);
    try {
      const fd = new FormData();
      for (const f of list) fd.append("file", f);
      const d = await requestJSON(`/api/conversations/${encodeURIComponent(convId)}/upload`, { method: "POST", body: fd }, { timeoutMs: 120000 });
      setAtts(prev => [...prev, ...(d.attachments || [])].slice(0, 10));
    } catch (e) { toast.error("上传失败：" + e.message); }
    finally { setUploading(false); }
  }

  // postMessage is the one send surface. insertMode "" = ordinary turn;
  // "steer" = deliver inside the running turn at its next tool boundary;
  // "interrupt" = abort the running generation first, then run the text as a
  // fresh turn. Insertion never pauses the UI and never starts a new conversation.
  async function postMessage(insertMode) {
    const inserting = insertMode === "steer" || insertMode === "interrupt";
    const submitted = text;
    const message = submitted.trim();
    if ((!message && !atts.length) || !convId || sending.current || stopping.current || composing.current) return;
    if (inserting ? !controls.canInsert : (!controls.canSend || runLatch.current)) return;
    sending.current = true;
    // confirm 模式：本对话首条任务型消息先弹窗问是否允许开局派发（每对话只问一次，
    // 选择记在 localStorage；未命中判据则记 auto 不再打扰）。答案随发送送服务端，
    // deny 时本轮直接不给 Agent 工具（强制面在服务端，不只靠提示词）。插队不触发。
    let openingFlag;
    if (!inserting && openingMode === "confirm" && convId) {
      const key = `artex.subagentOpen.${convId}`;
      let decided = null;
      try { decided = localStorage.getItem(key); } catch { /* storage unavailable: ask again next time */ }
      if (!decided) {
        if (looksLikeTaskIntent(message)) {
          openingFlag = await new Promise((resolve) => { openingResolve.current = resolve; setOpeningAsk(true); });
          try { localStorage.setItem(key, openingFlag ? "allow" : "deny"); } catch { /* ignore */ }
        } else {
          try { localStorage.setItem(key, "auto"); } catch { /* ignore */ }
        }
      } else if (decided === "allow") openingFlag = true;
      else if (decided === "deny") openingFlag = false;
    }
    const request = beginRequest();
    setBusy(true); setErr("");
    try {
      const result = await requestJSON(`/api/conversations/${encodeURIComponent(convId)}/messages`, {
        method: "POST", signal: request.ac.signal,
        body: JSON.stringify({
          message,
          ...(atts.length ? { attachments: atts } : {}),
          ...(openingFlag !== undefined ? { subagent_opening: openingFlag } : {}),
          ...(inserting ? { insert: insertMode } : {}),
        }),
      });
      if (!request.current()) return;
      try { if (draftKey && localStorage.getItem(draftKey) === submitted) localStorage.removeItem(draftKey); } catch { /* ignore */ }
      setText(value => draftAfterSend(value, submitted));
      if (inserting) {
        setAtts([]);
        if (result?.downgraded) {
          // The server refuses to kill a side-effecting tool silently: the
          // explicit interrupt became a boundary steer. Say so instead of
          // claiming the generation was stopped.
          toast.info(result.reason || "当前工具不可安全取消；已改为插队，将在其结束后送达");
        } else {
          toast.success(insertMode === "interrupt"
            ? "已打断当前生成；插入的指令将作为新一轮执行"
            : "已插队：将在下一个工具边界送达");
        }
      } else {
        runLatch.current = true; setRunPending(true);
      }
      onSent?.();
    } catch (e) {
      if (!request.current()) return;
      setErr(e.message || String(e));
      if (!inserting) {
        // A timed-out POST may already have been accepted. Refresh before allowing
        // another message, and keep the unsent draft intact.
        runLatch.current = true; setRunPending(true); onRefresh?.();
      }
    } finally {
      requests.current.delete(request.ac);
      if (request.current()) { sending.current = false; setBusy(false); }
    }
  }

  function send() { return postMessage(""); }
  function insert(mode) { return postMessage(mode); }

  async function stopGeneration() {
    if (!convId || sending.current || stopping.current || !controls.canStop) return;
    stopping.current = true;
    const request = beginRequest();
    setStopPhase("request"); setErr("");
    try {
      const result = await requestJSON(`/api/conversations/${encodeURIComponent(convId)}/stop`, { method: "POST", signal: request.ac.signal });
      if (!request.current()) return;
      const waiting = result?.status !== "idle";
      runLatch.current = waiting;
      setRunPending(waiting);
      setStopPhase(waiting ? "waiting" : "");
      onStopped?.();
    } catch (e) {
      if (request.current()) { setStopPhase(""); setErr("停止生成失败：" + e.message); onRefresh?.(); }
    } finally {
      requests.current.delete(request.ac);
      if (request.current()) stopping.current = false;
    }
  }

  async function tuneProfile(profile) {
    if (!convId || tuningRequest.current) return;
    const request = beginRequest();
    tuningRequest.current = request.ac;
    setTuning("model"); setErr("");
    try {
      await requestJSON(`/api/conversations/${encodeURIComponent(convId)}/profile`, {
        method: "PATCH", signal: request.ac.signal,
        body: JSON.stringify({ llm_profile_id: Number(profile.id) }),
      });
      if (request.current()) onTuned?.({ id: convId, llm_profile_id: Number(profile.id) });
    } catch (e) {
      if (request.current()) setErr("切换模型失败：" + e.message);
    } finally {
      requests.current.delete(request.ac);
      if (request.current()) {
        tuningRequest.current = null;
        setTuning(""); setOptimisticProfile(null);
      }
    }
  }

  async function tuneEffort(next) {
    if (!convId || tuningRequest.current) return;
    const request = beginRequest();
    tuningRequest.current = request.ac;
    setTuning("effort"); setErr("");
    try {
      const updated = await requestJSON(`/api/conversations/${encodeURIComponent(convId)}`, {
        method: "PATCH", signal: request.ac.signal,
        body: JSON.stringify({ reasoning_effort: next }),
      });
      if (request.current()) onTuned?.(updated);
    } catch (e) {
      if (request.current()) setErr("设置思考等级失败：" + e.message);
    } finally {
      requests.current.delete(request.ac);
      if (request.current()) {
        tuningRequest.current = null;
        setTuning(""); setOptimisticEffort(null);
      }
    }
  }

  async function changeModel(id) {
    if (!convId || tuningRequest.current) return;
    const profile = profiles.find(p => String(p.id) === String(id));
    if (!profile) { setErr("所选模型已不可用，请刷新模型列表"); return; }
    setOptimisticProfile(String(id));
    await tuneProfile(profile);
    // 新模型不支持当前显式档位时回落「跟随模型」，避免把上个模型的档位发给新端点。
    if (effort && !effortValidForProfile(effort, profile)) {
      setOptimisticEffort("");
      await tuneEffort("");
    }
  }

  function changeEffort(value) {
    if (!convId || tuningRequest.current) return;
    const next = value === "inherit" ? "" : value;
    setOptimisticEffort(next);
    void tuneEffort(next);
  }

  const placeholder = archived ? "已归档对话：恢复后可继续发送"
    : !convId ? "正在准备会话…"
    : generating ? "正在生成；输入即插队（下个工具边界生效）"
    : active ? "今天要我做什么？"
    : "先新建一个对话，或在左侧选择会话";
  const sendHint = archived ? "请从对话菜单选择“恢复对话”后继续"
    : !convId ? "正在准备新对话…"
    : !active ? "先新建或选择一个会话"
    : stopPhase === "request" ? "正在请求停止生成，草稿可继续编辑"
    : stopPhase === "waiting" ? "正在停止生成，等待服务端确认；草稿已保留"
    : busy ? "正在发送，草稿可继续编辑"
    : generating ? "Enter 插队（工具边界送达）· 另可停止或立即打断"
    : !text.trim() ? "输入消息后即可发送" : "Enter 发送 · Shift + Enter 换行";
  const modelPlaceholder = profilesLoading ? "加载模型中…" : profiles.length ? "未选择可用模型" : "未配置模型";
  const pct = Math.max(0, Math.min(100, Math.round(usage?.pct || 0)));
  const pctColor = pct >= 90 ? "var(--c-status-bad)" : pct >= 70 ? "var(--c-status-awaiting)" : "var(--c-status-ok)";
  const tps = usage?.tps > 0 ? Math.round(usage.tps) : 0;

  return (
    <div className="composer-seat">
      <div className={"composer" + (!active ? " composer--inactive" : "")} aria-busy={busy || !!stopPhase || !!tuning}>
        <div style={{ position: "relative" }}>
          <TextArea
            ref={taRef} className="composer-input" placeholder={placeholder} aria-label="消息"
            aria-describedby={`${hintId}${err ? " " + errorId : ""}`} aria-invalid={!!err}
            value={text} disabled={!controls.canEdit} rows={2}
            onCompositionStart={() => { composing.current = true; }}
            onCompositionEnd={() => { composing.current = false; }}
            onChange={(e) => {
              const value = e.target.value;
              setText(value);
              const match = /@([\w./-]*)$/.exec(value);
              setMention(match ? { q: match[1].toLowerCase(), start: value.length - match[0].length } : null);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !composing.current && !e.nativeEvent.isComposing && e.keyCode !== 229) {
                e.preventDefault();
                // While a turn runs, Enter inserts at the next safe boundary
                // instead of doing nothing; stopping stays an explicit button.
                if (generating && controls.canInsert) void insert("steer");
                else void send();
              }
            }}
          />
          {mention && files.length ? (
            <div className="mention-list">
              {files.filter(f => !mention.q || f.toLowerCase().includes(mention.q)).slice(0, 8).map(f => (
                <div key={f} className="mention-item" onClick={() => {
                  setText(text.slice(0, mention.start) + "@" + f + " "); setMention(null); taRef.current?.focus();
                }}>{f}</div>
              ))}
            </div>
          ) : null}
        </div>
        {atts.length ? (
          <div className="composer-atts">
            {atts.map((a, i) => (
              <span key={a.path} className="composer-att">
                {a.image
                  ? <img className="composer-att__img" alt={a.name} src={`/api/conversations/${encodeURIComponent(convId)}/file?path=${encodeURIComponent(a.path)}`} />
                  : <FileText size={12} />}
                <span className="composer-att__name" title={a.name}>{a.name}</span>
                <button type="button" className="composer-att__x" aria-label={`移除 ${a.name}`}
                        onClick={() => setAtts(prev => prev.filter((_, j) => j !== i))}><X size={11} /></button>
              </span>
            ))}
          </div>
        ) : null}
        <div className="composer-tools">
          <div className="composer-tools__left">
            <Tooltip content="上传文件（可多选；输入 @ 引用会话文件）">
              <button type="button" className="tool-icon" aria-label="上传文件" disabled={!convId || !active || !controls.canEdit || uploading}
                onClick={() => fileRef.current?.click()}>
                {uploading ? <LoaderCircle size={13} className="composer-send__busy" /> : <Paperclip size={13} />}
              </button>
            </Tooltip>
            <input ref={fileRef} type="file" multiple hidden
                   accept="image/*,.txt,.md,.pdf,.csv,.json,.log,.xml,.yml,.yaml,.zip,.tar,.gz,.sh,.py,.js,.html"
                   onChange={(e) => { void uploadFiles([...e.target.files]); e.target.value = ""; }} />
            <Tooltip content="选择本对话使用的模型，后续调用生效">
              <span className="tool-chip">
                <Zap size={12} />
                <Select.Root value={profileId} onValueChange={changeModel} aria-label="对话模型" disabled={!profiles.length || profilesLoading || !convId || busy || !!tuning}>
                  <Select.Trigger placeholder={modelPlaceholder}>
                    {current ? `${modelLabel(current)}${current.is_default ? " · 默认" : ""}` : null}
                  </Select.Trigger>
                  <Select.Content>
                    {profiles.map(p => <Select.Item key={p.id} value={String(p.id)}>{modelLabel(p)}{p.is_default ? " · 默认" : ""}</Select.Item>)}
                  </Select.Content>
                </Select.Root>
              </span>
            </Tooltip>
            <Tooltip content="思考等级只作用于当前对话">
              <span className="tool-chip">
                <SlidersHorizontal size={12} />
                <Select.Root value={effort || "inherit"} onValueChange={changeEffort} aria-label="对话思考强度" disabled={!convId || busy || !!tuning || (!effortOptions.length && !effort)}>
                  <Select.Trigger>
                    {effort ? (EFFORT_LABEL[effort] || effort)
                      : ("跟随模型" + (current?.reasoning_effort ? `（${EFFORT_LABEL[current.reasoning_effort] || current.reasoning_effort}）` : ""))}
                  </Select.Trigger>
                  <Select.Content>
                    <Select.Item value="inherit">跟随模型{current?.reasoning_effort ? `（${EFFORT_LABEL[current.reasoning_effort] || current.reasoning_effort}）` : ""}</Select.Item>
                    {effortOptions.map(value => <Select.Item key={value} value={value}>{EFFORT_LABEL[value] || value}</Select.Item>)}
                  </Select.Content>
                </Select.Root>
              </span>
            </Tooltip>
            <Tooltip content="查看平台拦截规则与审批配置">
              <button type="button" className="tool-chip" onClick={() => onOpenPermissions?.()}><ShieldCheck size={12} />平台管控</button>
            </Tooltip>
          </div>
          <div className="composer-tools__right">
            {usage?.measured || live ? (
              <Tooltip content={live
                ? `本轮已流式输出 ${live.chars} 字符 · 约 ${Math.round(live.tps)} tok/s（估算，回合结束后以实测为准）`
                : `上下文 ${pct}% · 最近输入 ${usage.last_input || 0} tokens · 输出 ${tps} tok/s（实测）`}>
                <span className="tool-chip tool-chip--static mono ctx-meter">
                  <span className="ctx-bar"><i style={{ width: pct + "%", background: pctColor }} /></span>
                  {pct}%
                  {tps ? <span className="ctx-tps">实测 {tps} tok/s</span>
                    : live?.tps > 0 ? <span className="ctx-tps ctx-tps--live">≈{Math.round(live.tps)} tok/s</span>
                    : null}
                </span>
              </Tooltip>
            ) : null}
            {convId && (generating || stopPhase) ? (
              <Flex align="center" gap="1">
                {text.trim() || atts.length ? (
                  <>
                    <Tooltip content="插队：在下一个工具边界送达，不打断正在跑的工具">
                      <IconButton variant="soft" size="1" aria-label="插队发送（下一工具边界送达）"
                                  disabled={!controls.canInsert} onClick={() => insert("steer")}>
                        <CornerDownLeft size={15} />
                      </IconButton>
                    </Tooltip>
                    <Tooltip content="立即打断：取消当前生成与正在跑的工具，再把这条指令作为新一轮执行">
                      <IconButton variant="soft" size="1" color="red" aria-label="立即打断并发送"
                                  disabled={!controls.canInterrupt} onClick={() => setInterruptAsk(true)}>
                        <OctagonX size={15} />
                      </IconButton>
                    </Tooltip>
                  </>
                ) : null}
                <Tooltip content={sendHint}>
                  <IconButton className="composer-send" variant="solid" aria-label={stopPhase ? "正在停止生成" : "停止生成"} disabled={!controls.canStop} onClick={stopGeneration}>
                    {stopPhase ? <LoaderCircle className="composer-send__busy" size={17} /> : <Square size={17} />}
                  </IconButton>
                </Tooltip>
              </Flex>
            ) : (
              <Tooltip content={sendHint}>
                <IconButton className="composer-send" variant="solid" aria-label={busy ? "正在发送" : "发送消息"} disabled={!controls.canSend || (!text.trim() && !atts.length)} onClick={send}>
                  {busy ? <LoaderCircle className="composer-send__busy" size={17} /> : <ArrowUp size={18} />}
                </IconButton>
              </Tooltip>
            )}
          </div>
        </div>
        {profilesError ? <div className="composer-err" role="alert">{profilesError} <button type="button" className="tool-chip" disabled={profilesLoading} onClick={() => onReloadModels?.()}>重试加载模型</button></div> : null}
        {err ? <div id={errorId} className="composer-err" role="alert">{err}</div> : null}
      </div>
      <div id={hintId} className="composer-hint" role="status">{sendHint}</div>
      <Dialog.Root open={interruptAsk} onOpenChange={setInterruptAsk}>
        <Dialog.Content maxWidth={440}>
          <Dialog.Title>立即打断并发送？</Dialog.Title>
          <Dialog.Description>
            当前生成会被取消，正在执行的工具也会随之中断，可能留下未完成的副作用（例如写了一半的文件或未返回的请求）。
            插入的指令随后会作为新一轮执行；如果不想承担这个风险，请改用「插队」，它在下一个工具边界生效。
            若当前正在执行不可安全取消的工具（如 Bash、写入或子代理），服务端会自动降级为插队，并在该工具结束后送达。
          </Dialog.Description>
          <Flex gap="2" justify="end">
            <Button size="1" variant="ghost" onClick={() => setInterruptAsk(false)}>取消</Button>
            <Button size="1" variant="solid" color="red" onClick={() => { setInterruptAsk(false); void insert("interrupt"); }}>打断并发送</Button>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>
      <Dialog.Root open={openingAsk} onOpenChange={(o) => { if (!o) chooseOpening(false); }}>
        <Dialog.Content maxWidth={440}>
          <Dialog.Title>开局派发子代理？</Dialog.Title>
          <Dialog.Description>这条消息看起来像任务型指令。允许 AI 开局就并行派发子代理分头侦察/验证吗？你的选择只对这个对话生效，之后可在设置里调整策略。</Dialog.Description>
          <Flex gap="2" justify="end">
            <Button size="1" variant="ghost" onClick={() => chooseOpening(false)}>自己单线程完成</Button>
            <Button size="1" variant="solid" onClick={() => chooseOpening(true)}>允许并行派发</Button>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>
    </div>
  );
}
