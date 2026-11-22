import { authHeaders, authedFetch, errorText } from "./lib/auth.js";
import { useEffect, useId, useRef, useState } from "react";
import { IconButton, Select, TextArea, Tooltip } from "./ui.jsx";
import { ArrowUp, LoaderCircle, Plus, ShieldCheck, SlidersHorizontal, Zap } from "lucide-react";
import { modelLabel } from "./lib/providers.js";

/* 输入卡片。
 *
 * 结构照参考产品的截图重建，自上而下三行：
 *   ① 芯片行：平台审批模式（只读事实），
 *   ② 输入区：无边框，卡片本身是唯一轮廓；占位文案与参考同形，
 *   ③ 工具条：左 = 模式段（只读/可写/全自动 → 真实对应审批规则档位），右 =
 *      模型名 + 上下文占用 + 发送按钮。
 *
 * 只有后端真的提供的选项才出现：
 *   模型      GET /api/llm/profiles + PUT /api/tasks/{id}/llm；触发面显示当前模型名
 *   思考等级  来自当前 profile 的 reasoning_effort（任务级覆盖）
 *   上下文    来自后端提供的预算窗口；无记录时不显示占用
 *   权限      后端未暴露任务级开关 —— 芯片点开设置 → 权限与审批（拦截规则），不做假控件
 */

const EFFORT_LABEL = { low: "低", medium: "中", high: "高", minimal: "极低", xhigh: "极高" };

export default function Composer({ taskId, convId, budget, task, onSent, onTuned, onOpenPermissions, archived = false }) {
  const [profiles, setProfiles] = useState([]);
  const [profileId, setProfileId] = useState("");
  const draftKey = taskId ? `artex.draft.${taskId}` : convId ? `artex.draft.conv.${convId}` : "";
  const [text, setText] = useState(() => { try { return draftKey ? localStorage.getItem(draftKey) || "" : ""; } catch { return ""; } });
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState("");
  const taRef = useRef(null);
  const [files, setFiles] = useState([]);
  const [mention, setMention] = useState(null); // {q, start} | null
  const [effort, setEffort] = useState("");     // 任务级思考深度；"" = 跟随模型
  const [efforts, setEfforts] = useState(["low", "medium", "high"]);
  const sending = useRef(false);
  const composing = useRef(false);
  const hintId = useId();
  const errorId = useId();
  const mounted = useRef(false);
  useEffect(() => { mounted.current = true; return () => { mounted.current = false; }; }, []);
  useEffect(() => {
    try {
      if (draftKey) { if (text) localStorage.setItem(draftKey, text); else localStorage.removeItem(draftKey); }
    } catch { /* Editing remains available when browser storage is full. */ }
  }, [draftKey, text]);

  useEffect(() => { setEffort(task?.reasoning_effort || ""); }, [task?.reasoning_effort, taskId]);

  useEffect(() => {
    (async () => {
      try {
        const r = await authedFetch("/api/llm/profiles", { headers: authHeaders(), credentials: "include" });
        if (!r.ok) return;
        const d = await r.json();
        const list = Array.isArray(d) ? d : (d.profiles || []);
        setProfiles(list);
        const active = list.find((p) => p.is_default) || list[0];
        if (active) setProfileId(String(active.id));
      } catch { /* 选择器为空时只是不显示 */ }
    })();
  }, []);

  const current = profiles.find((p) => String(p.id) === String(profileId));
  const pct = Math.max(0, Math.min(100, Math.round(budget?.pct || 0)));
  const pctColor = pct >= 90 ? "var(--c-status-bad)" : pct >= 70 ? "var(--c-status-awaiting)" : "var(--c-status-ok)";

  async function send() {
    const msg = text.trim();
    if (!msg || sending.current || !(taskId || convId) || archived || composing.current) return;
    sending.current = true;
    setBusy(true); setErr("");
    try {
      const path = convId
        ? `/api/conversations/${encodeURIComponent(convId)}/messages`
        : taskId ? `/api/tasks/${encodeURIComponent(taskId)}/say` : "";
      if (!path) throw new Error("先新建一个对话，或在左侧选择会话");
      const r = await authedFetch(path, {
        method: "POST", credentials: "include",
        headers: { ...authHeaders(), "Content-Type": "application/json" },
        body: JSON.stringify({ message: msg }),
      });
      if (!r.ok) throw new Error(await errorText(r));
      try { if (draftKey && localStorage.getItem(draftKey) === text) localStorage.removeItem(draftKey); } catch { /* ignore */ }
      if (!mounted.current) return;
      setText("");
      onSent?.();
    } catch (e) { if (mounted.current) setErr(e.message || String(e)); }
    finally { sending.current = false; if (mounted.current) setBusy(false); }
  }

  async function changeModel(id) {
    setProfileId(id);
    if (!taskId) return;
    try {
      const r = await authedFetch(`/api/tasks/${encodeURIComponent(taskId)}/llm`, {
        method: "PUT", credentials: "include",
        headers: { ...authHeaders(), "Content-Type": "application/json" },
        body: JSON.stringify({ llm_profile_id: Number(id) }),
      });
      if (!r.ok) throw new Error(await errorText(r));
      onTuned?.();
    } catch (e) { setErr("切换模型失败：" + e.message); }
  }

  async function changeEffort(v) {
    setEffort(v === "inherit" ? "" : v);
    if (!taskId) return;
    try {
      const r = await authedFetch(`/api/tasks/${encodeURIComponent(taskId)}/llm`, {
        method: "PUT", credentials: "include",
        headers: { ...authHeaders(), "Content-Type": "application/json" },
        body: JSON.stringify({ reasoning_effort: v === "inherit" ? "" : v }),
      });
      if (!r.ok) throw new Error(await errorText(r));
      onTuned?.();
    } catch (e) { setErr("设置思考等级失败：" + e.message); }
  }

  const active = !!(taskId || convId) && !archived;
  const placeholder = archived ? "已归档对话：恢复后可继续发送" : active ? "今天要我做什么？" : "先新建一个对话，或在左侧选择会话";
  const sendHint = archived ? "请从对话菜单选择“恢复对话”后继续" : !active ? "先新建或选择一个会话" : busy ? "正在发送，请稍候" : !text.trim() ? "输入消息后即可发送" : "Enter 发送 · Shift + Enter 换行";

  return (
    <div className="composer-seat">
      <div className={"composer" + (!active ? " composer--inactive" : "")} aria-busy={busy}>
        {/* ① 芯片行：平台审批模式（只读事实）。 */}
        <div className="composer-chips">
          <span className="chip" title="平台管控：内置破坏性命令拦截始终生效；转人工审批由拦截规则决定">
            <ShieldCheck size={12} />
            标准模式
          </span>
        </div>

        {/* ② 输入区：无边框，卡片本身就是轮廓。 */}
        <div style={{ position: "relative" }}>
          <TextArea
            ref={taRef}
            className="composer-input"
            placeholder={placeholder}
            aria-label="消息"
            aria-describedby={`${hintId}${err ? " " + errorId : ""}`}
            aria-invalid={!!err}
            value={text} disabled={!active || busy} rows={2}
            onCompositionStart={() => { composing.current = true; }}
            onCompositionEnd={() => { composing.current = false; }}
            onChange={(e) => {
              const v = e.target.value;
              setText(v);
              const m = /@([\w./-]*)$/.exec(v);
              setMention(m ? { q: m[1].toLowerCase(), start: v.length - m[0].length } : null);
            }}
            onKeyDown={(e) => {
              if (e.key === "Enter" && !e.shiftKey && !composing.current && !e.nativeEvent.isComposing && e.keyCode !== 229) { e.preventDefault(); send(); }
            }}
          />
          {mention && files.length ? (
            <div className="mention-list">
              {files.filter((f) => !mention.q || f.toLowerCase().includes(mention.q)).slice(0, 8).map((f) => (
                <div key={f} className="mention-item" onClick={() => {
                  const next = text.slice(0, mention.start) + "@" + f + " ";
                  setText(next); setMention(null); taRef.current?.focus();
                }}>{f}</div>
              ))}
            </div>
          ) : null}
        </div>

        {/* ③ 工具条：左 = 只读事实（模型/思考/权限），右 = 占用 + 发送。 */}
        <div className="composer-tools">
          <div className="composer-tools__left">
            <Tooltip content={!taskId ? "选择任务后可设置模型；对话使用全局默认模型" : "选择本任务使用的模型"}>
              <span className="tool-chip">
                <Zap size={12} />
                <Select.Root value={profileId} onValueChange={changeModel} aria-label="任务模型" disabled={!profiles.length || !taskId || !!convId || busy}>
                  {/* 触发面显示当前模型名：只给 placeholder 时它永远写着“选择模型”，看着像没选 */}
                  <Select.Trigger placeholder={profiles.length ? "选择模型" : "未配置模型"}>
                    {current ? modelLabel(current) : null}
                  </Select.Trigger>
                  <Select.Content>
                    {profiles.map((p) => (
                      <Select.Item key={p.id} value={String(p.id)}>{modelLabel(p)}</Select.Item>
                    ))}
                  </Select.Content>
                </Select.Root>
              </span>
            </Tooltip>

            <Tooltip content={!taskId ? "选择任务后可设置思考等级" : "思考等级只作用于当前任务"}>
              <span className="tool-chip">
                <SlidersHorizontal size={12} />
                <Select.Root value={effort || "inherit"} onValueChange={changeEffort} aria-label="任务思考强度" disabled={!taskId || busy}>
                  <Select.Trigger>
                    {effort ? (EFFORT_LABEL[effort] || effort)
                            : ("跟随模型" + (current?.reasoning_effort ? `（${EFFORT_LABEL[current.reasoning_effort] || current.reasoning_effort}）` : ""))}
                  </Select.Trigger>
                  <Select.Content>
                    <Select.Item value="inherit">
                      跟随模型{current?.reasoning_effort ? `（${EFFORT_LABEL[current.reasoning_effort] || current.reasoning_effort}）` : ""}
                    </Select.Item>
                    {efforts.map((e) => <Select.Item key={e} value={e}>{EFFORT_LABEL[e] || e}</Select.Item>)}
                  </Select.Content>
                </Select.Root>
              </span>
            </Tooltip>

            <Tooltip content="查看平台拦截规则与审批配置">
              <button type="button" className="tool-chip" onClick={() => onOpenPermissions?.()}>
                <ShieldCheck size={12} />
                平台管控
              </button>
            </Tooltip>

            <Tooltip content="插入任务文件引用（@）">
              <button type="button" className="tool-icon" aria-label="插入文件引用" disabled={!taskId || busy}
                      onClick={() => { setText((t) => t + "@"); taRef.current?.focus(); }}>
                <Plus size={13} />
              </button>
            </Tooltip>
          </div>

          <div className="composer-tools__right">
            {budget && budget.window ? (
              <Tooltip content={`最近一轮输入 ${budget.last_input ?? 0} tokens · 窗口 ${budget.window} · 压缩按窗口比例触发`}>
                <span className="tool-chip tool-chip--static mono" style={{ gap: 6 }}>
                  <span className="ctx-bar"><i style={{ width: pct + "%", background: pctColor }} /></span>
                  {pct}%
                </span>
              </Tooltip>
            ) : null}
            <Tooltip content={sendHint}>
              <IconButton className="composer-send" variant="solid" aria-label={busy ? "正在发送" : "发送消息"} disabled={!active || !text.trim() || busy} onClick={send}>
                {busy ? <LoaderCircle className="composer-send__busy" size={17} /> : <ArrowUp size={18} />}
              </IconButton>
            </Tooltip>
          </div>
        </div>

        {err ? <div id={errorId} className="composer-err" role="alert">{err}</div> : null}
      </div>
      <div id={hintId} className="composer-hint" role="status">{sendHint}</div>
    </div>
  );
}
