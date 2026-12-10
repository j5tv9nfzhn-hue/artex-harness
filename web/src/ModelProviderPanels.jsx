import { cloneElement, useEffect, useId, useRef, useState } from "react";
import { Check, Cpu, Globe, KeyRound, RefreshCw, Search, Server, Wand2, X, Zap } from "lucide-react";
import { Badge, Button, Dialog, IconButton } from "./ui.jsx";
import { requestJSON } from "./lib/request.js";
import { normalizeMaxTokens } from "./lib/models.js";
import ThemeSelect from "./ThemeSelect.jsx";
import { formatLabel, providerDisplayName } from "./lib/providers.js";
export { formatLabel } from "./lib/providers.js";

function Field({ label, hint, children, wide = false }) {
  const id = useId();
  return <div className={`provider-field${wide ? " provider-field--wide" : ""}`}>
    <label htmlFor={id} className="provider-field__label">{label}</label>
    {cloneElement(children, { id, "aria-describedby": hint ? `${id}-hint` : undefined, className: `provider-control ${children.props.className || ""}` })}
    {hint ? <p id={`${id}-hint`} className="provider-field__hint">{hint}</p> : null}
  </div>;
}

function Editor({ open, onClose, title, description, icon: Icon = Server, children, footer, onSubmit, busy, compact = false }) {
  return <Dialog.Root open={open} onOpenChange={value => { if (!value && !busy) onClose(); }}>
    <Dialog.Content className={`provider-editor${compact ? " provider-editor--compact" : ""}`} maxWidth="none">
      <form className="provider-editor__form" onSubmit={event => { event.preventDefault(); onSubmit?.(); }} aria-busy={busy}>
        <header className="provider-editor__header">
          <span className="provider-editor__icon"><Icon size={21} aria-hidden="true" /></span>
          <div className="provider-editor__heading"><Dialog.Title>{title}</Dialog.Title><Dialog.Description>{description}</Dialog.Description></div>
          <IconButton size="3" aria-label={`关闭${title}`} disabled={busy} onClick={onClose}><X size={18} /></IconButton>
        </header>
        <div className="provider-editor__body">{children}</div>
        <footer className="provider-editor__footer">{footer}</footer>
      </form>
    </Dialog.Content>
  </Dialog.Root>;
}

function Section({ step, title, description, children }) {
  return <section className="provider-form-section">
    <div className="provider-section-heading">{step ? <span className="provider-step">{step}</span> : null}<h3>{title}</h3></div>
    {description ? <p className="provider-section-description">{description}</p> : null}
    {children}
  </section>;
}
const ErrorMessage = ({ children }) => children ? <p className="provider-form-error" role="alert">{children}</p> : null;

export function ProviderDialog({ open, seed, onClose, onSave }) {
  const [providerName, setProviderName] = useState("");
  const isNew = !seed;
  const [format, setFormat] = useState("openai");
  const [baseURL, setBaseURL] = useState("");
  const [apiKey, setAPIKey] = useState("");
  const [proxy, setProxy] = useState("");
  const [manual, setManual] = useState("");
  const [probe, setProbe] = useState(null);
  const [list, setList] = useState(null);
  const [picked, setPicked] = useState({});
  const [query, setQuery] = useState("");
  const [discovering, setDiscovering] = useState(false);
  const [testing, setTesting] = useState(false);
  const [testResult, setTestResult] = useState(null);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const operation = useRef(false);
  const discovery = useRef(null);
  useEffect(() => {
    discovery.current?.abort();
    if (!open) return;
    setProviderName(seed?.name || "");
    setFormat(seed?.format || "openai"); setBaseURL(seed?.base_url || "");
    setAPIKey(""); setProxy(seed?.proxy || ""); setManual(""); setList(null); setPicked({});
    setProbe(null); setQuery(""); setError(""); setDiscovering(false); setTesting(false); setTestResult(null);
    return () => discovery.current?.abort();
  }, [open, seed]);

  async function discover() {
    if (discovering || saving) return;
    discovery.current?.abort();
    const ac = new AbortController(); discovery.current = ac;
    setDiscovering(true); setProbe(null);
    try {
      const result = await requestJSON("/api/llm/models", { method: "POST", signal: ac.signal, body: JSON.stringify({
        provider: format, base_url: baseURL.trim(), api_key: apiKey, proxy: proxy.trim(),
        profile_id: seed?.models?.[0]?.id, provider_id: seed?.id,
      }) });
      if (ac.signal.aborted) return;
      if (!result?.ok) throw new Error(result?.error || "未获取到模型列表");
      const details = new Map((result.details || []).map(detail => [detail.model, detail]));
      const models = [...new Set(result.models || [])].map(model => details.get(model) || { model, context_source: "unknown" });
      setList(models); setPicked(Object.fromEntries(models.map(detail => [detail.model, detail])));
      setProbe({ ok: true, count: models.length });
    } catch (e) { if (!ac.signal.aborted) { setProbe({ error: e.message }); setList(null); } }
    finally { if (!ac.signal.aborted) setDiscovering(false); }
  }
  const chosen = Object.values(picked);
  const visible = (list || []).filter(detail => detail.model.toLowerCase().includes(query.trim().toLowerCase()));
  const rows = chosen.length ? chosen : manual.trim() ? [{ model: manual.trim() }] : [];
  const valid = rows.length > 0 && (!isNew || providerName.trim().length > 0);
  const toggle = detail => setPicked(previous => { const next = { ...previous }; if (next[detail.model]) delete next[detail.model]; else next[detail.model] = detail; return next; });
  // 真实连接测试：发一轮最小补全（POST /api/llm/test），能区分「列表拉得到、补全连不上」
  // （格式/路径错配、代理劫持回环）——获取模型按钮给不出这个信号。
  async function testConnection() {
    const model = chosen[0]?.model || manual.trim() || seed?.models?.[0]?.model || rows[0]?.model;
    if (testing || discovering || saving || !model) return;
    setTesting(true); setTestResult(null);
    try {
      const result = await requestJSON("/api/llm/test", { method: "POST", body: JSON.stringify({
        provider: format, model, base_url: baseURL.trim(), api_key: apiKey, proxy: proxy.trim(),
        profile_id: seed?.models?.[0]?.id, provider_id: seed?.id,
      }) });
      if (!result?.ok) throw new Error(result?.error || "连接测试失败");
      setTestResult({ ok: true, latencyMs: result.latency_ms, reply: result.reply || "" });
    } catch (e) { setTestResult({ error: e.message }); }
    finally { setTesting(false); }
  }
  async function save() {
    if (operation.current || discovering || !valid) return;
    operation.current = true; setSaving(true); setError("");
    try { await onSave({ provider_name: providerName.trim(), format, base_url: baseURL.trim(), api_key: apiKey, proxy: proxy.trim(), models: rows.map(detail => ({
      model: detail.model, context_window_k: detail.context_window_k || 0,
      thinking_type: detail.thinking_type || "", reasoning_effort: detail.reasoning_effort || "",
    })) }); } catch (e) { setError(e.message); }
    finally { operation.current = false; setSaving(false); }
  }
  return <Editor open={open} onClose={onClose} title={isNew ? "添加供应商" : "添加模型"} busy={saving}
    description={isNew ? "先为供应商命名，再连接模型服务并选择要使用的模型。" : "沿用供应商连接与已保存的密钥，为它添加可用模型。"} onSubmit={save}
    footer={<><p className="provider-footer-summary">{isNew && !providerName.trim() ? "先填写供应商名称" : rows.length ? <><Check size={14} />将添加 {rows.length} 个模型</> : "选择模型，或手动输入模型 ID"}</p><div className="provider-footer-actions"><Button variant="ghost" disabled={saving} onClick={onClose}>取消</Button><Button type="submit" disabled={saving || discovering || !valid}>{saving ? "正在保存…" : isNew ? "保存供应商与模型" : "添加模型"}</Button></div></>}>
    <div className={`provider-setup-grid${isNew ? "" : " provider-setup-grid--models"}`}>
      {isNew ? <Section step="01" title="连接设置" description="使用供应商提供的 API 地址和访问密钥。">
        <div className="provider-fields-grid">
          <Field label="供应商名称" hint="用于区分同一端点的多个账号或环境；不同账号请使用不同名称。" wide><input value={providerName} onChange={e => setProviderName(e.target.value)} maxLength={120} placeholder="例如 工作室主账号、国内中转、开发环境" autoComplete="off" required aria-invalid={isNew && !providerName.trim() ? true : undefined} disabled={saving || discovering} /></Field>
          <Field label="API 协议" wide><ThemeSelect value={format} onValueChange={setFormat} disabled={saving || discovering}
            options={["openai", "anthropic", "openai-responses"].map(value => ({ value, label: formatLabel(value) }))} /></Field>
          <Field label="Base URL" hint="填写 API 根地址；留空时沿用协议的默认端点。" wide><input type="url" value={baseURL} onChange={e => setBaseURL(e.target.value)} placeholder="https://api.example.com/v1" autoComplete="off" disabled={saving || discovering} /></Field>
          <Field label="API Key" hint="按供应商要求填写；本地服务可留空，密钥不会在列表中明文显示。" wide><input type="password" value={apiKey} onChange={e => setAPIKey(e.target.value)} placeholder="输入供应商密钥" autoComplete="new-password" disabled={saving || discovering} /></Field>
          <Field label="出站代理（可选）" hint="留空时沿用服务端的网络配置。" wide><input value={proxy} onChange={e => setProxy(e.target.value)} placeholder="http://127.0.0.1:3128" autoComplete="off" disabled={saving || discovering} /></Field>
        </div>
      </Section> : null}
      <Section step={isNew ? "02" : undefined} title="选择模型" description="可从端点获取模型，也可直接填写供应商的模型 ID。">
        {!isNew ? <div className="provider-connection-summary"><Globe size={16} /><div><strong>{providerDisplayName(seed)}</strong><span>{formatLabel(format)} · {baseURL || "默认端点"}</span></div><Badge color="green"><KeyRound size={11} />使用已保存密钥</Badge></div> : null}
        <div className="provider-discovery-bar"><Button variant="soft" onClick={discover} disabled={discovering || saving || testing || !baseURL || (isNew && !apiKey)}><RefreshCw size={14} className={discovering ? "spin" : ""} />{discovering ? "正在获取…" : "获取可用模型"}</Button>{probe?.ok ? <span role="status">发现 {probe.count} 个模型</span> : null}<Button variant="ghost" onClick={testConnection} disabled={testing || discovering || saving || !(chosen[0]?.model || manual.trim() || seed?.models?.[0]?.model)}><Zap size={14} className={testing ? "spin" : ""} />{testing ? "测试中…" : "测试连接"}</Button>{testResult?.ok ? <span role="status">连接成功（{testResult.latencyMs}ms）{testResult.reply ? `：${testResult.reply}` : ""}</span> : null}</div>
        <ErrorMessage>{testResult?.error ? `连接测试失败：${testResult.error}` : ""}</ErrorMessage>
        <ErrorMessage>{probe?.error ? `获取失败：${probe.error}。可检查连接后重试，或手动输入模型 ID。` : ""}</ErrorMessage>
        {list ? <div className="provider-model-picker">
          <label className="provider-model-search"><Search size={15} /><input aria-label="搜索可用模型" value={query} onChange={e => setQuery(e.target.value)} placeholder="搜索模型名称…" disabled={saving} /></label>
          <div className="provider-model-list" aria-label="可用模型">
            {visible.map(detail => <label key={detail.model} className={`provider-model-option${picked[detail.model] ? " is-selected" : ""}`}>
              <input type="checkbox" checked={!!picked[detail.model]} onChange={() => toggle(detail)} disabled={saving} />
              <span className="provider-model-option__name">{detail.model}</span>
              {detail.context_window_k ? <span className="provider-context">{detail.context_window_k}K</span> : null}
            </label>)}
            {!visible.length ? <p className="provider-picker-empty">{list.length ? "没有匹配的模型" : "端点未返回模型，可在下方手动添加。"}</p> : null}
          </div>
          <div className="provider-picker-actions"><span>已选 {chosen.length} 个</span><Button size="1" variant="ghost" disabled={saving} onClick={() => setPicked({})}>清空</Button><Button size="1" variant="ghost" disabled={saving || !visible.length} onClick={() => setPicked(Object.fromEntries(visible.map(detail => [detail.model, detail])))}>选择当前结果</Button></div>
        </div> : <div className="provider-discovery-empty"><Cpu size={23} /><strong>添加你需要的模型</strong><p>获取列表后勾选，或直接输入准确的模型 ID。</p></div>}
        <div className="provider-manual-model"><Field label="手动填写模型 ID" hint={chosen.length ? "当前优先保存已勾选的模型；清空勾选后可保存手动模型。" : "模型 ID 必须与供应商提供的名称一致。"}><input value={manual} onChange={e => setManual(e.target.value)} placeholder="例如 deepseek-chat" disabled={saving} /></Field></div>
      </Section>
    </div>
    <ErrorMessage>{error}</ErrorMessage>
  </Editor>;
}

export function EditProviderDialog({ pv, onClose, onSave }) {
  const [providerName, setProviderName] = useState("");
  const [baseURL, setBaseURL] = useState("");
  const [apiKey, setAPIKey] = useState("");
  const [proxy, setProxy] = useState("");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const lock = useRef(false);
  useEffect(() => { if (pv) { setProviderName(pv.name || ""); setBaseURL(pv.base_url || ""); setProxy(pv.proxy || ""); setAPIKey(""); setError(""); } }, [pv]);
  async function save() {
    if (lock.current) return;
    lock.current = true; setSaving(true); setError("");
    try { await onSave({ name: providerName.trim(), base_url: baseURL.trim(), api_key: apiKey, proxy: proxy.trim() }); }
    catch (e) { setError(e.message); }
    finally { lock.current = false; setSaving(false); }
  }
  return <Editor open={!!pv} onClose={onClose} compact busy={saving} title="编辑供应商" description={`修改显示名称、连接地址与凭据；连接配置将应用到此供应商下的 ${pv?.models?.length || 0} 个模型。`} onSubmit={save}
    footer={<><p className="provider-footer-summary"><KeyRound size={14} />密钥留空即保留原值</p><div className="provider-footer-actions"><Button variant="ghost" disabled={saving} onClick={onClose}>取消</Button><Button type="submit" disabled={saving}>{saving ? "正在保存…" : "保存供应商"}</Button></div></>}>
    <Section title="名称与连接" description={formatLabel(pv?.format)}><div className="provider-fields-grid">
      <Field label="供应商名称" hint="留空时显示端点域名；同名同端点的配置会归为同一个供应商。" wide><input value={providerName} onChange={e => setProviderName(e.target.value)} maxLength={120} placeholder="例如 工作室主账号、国内中转、开发环境" autoComplete="off" disabled={saving} /></Field>
      <Field label="Base URL" wide><input type="url" value={baseURL} onChange={e => setBaseURL(e.target.value)} placeholder="https://api.example.com/v1" disabled={saving} /></Field>
      <Field label="API Key" hint="仅需更换密钥时填写。"><input type="password" value={apiKey} onChange={e => setAPIKey(e.target.value)} placeholder="留空保留已保存密钥" autoComplete="new-password" disabled={saving} /></Field>
      <Field label="出站代理（可选）"><input value={proxy} onChange={e => setProxy(e.target.value)} placeholder="http://127.0.0.1:3128" disabled={saving} /></Field>
    </div></Section><ErrorMessage>{error}</ErrorMessage>
  </Editor>;
}

export function EditModelDialog({ model, onClose, onSave }) {
  const [context, setContext] = useState("");
  const [thinking, setThinking] = useState("");
  const [effort, setEffort] = useState("");
  const [rps, setRps] = useState("");
  const [rpm, setRpm] = useState("");
  const [maxTokens, setMaxTokens] = useState("");
  const [maxTokensField, setMaxTokensField] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [filling, setFilling] = useState(false);
  const lock = useRef(false);
  useEffect(() => { if (!model) return;
    setContext(model.context_window_k ? String(model.context_window_k) : "");
    setThinking(model.thinking_type || ""); setEffort(model.reasoning_effort || "");
    setRps(model.rate_per_second ? String(model.rate_per_second) : ""); setRpm(model.rate_per_minute ? String(model.rate_per_minute) : "");
    setMaxTokens(model.max_tokens ? String(model.max_tokens) : ""); setMaxTokensField(model.max_tokens_field || "");
    setNotice(""); setError("");
  }, [model]);
  async function fill() {
    setFilling(true); setError("");
    try {
      const result = await requestJSON(`/api/llm/model-catalog?q=${encodeURIComponent(model?.model || "")}`);
      const name = (model?.model || "").toLowerCase();
      const hit = (result?.entries || []).find(entry => name === entry.match || name.startsWith(entry.match));
      if (!hit) { setNotice("目录未收录此模型，请手动填写参数。"); return; }
      if (hit.context_window_k) setContext(String(hit.context_window_k));
      if (hit.thinking_type) setThinking(hit.thinking_type);
      if (hit.default_effort) setEffort(hit.default_effort);
      setNotice(`已按公开目录 ${hit.match} 填充，请核对后保存。`);
    } catch (e) { setError(`目录填充失败：${e.message}`); }
    finally { setFilling(false); }
  }
  async function save() {
    if (lock.current || filling) return;
    lock.current = true; setSaving(true); setError("");
    // 0 = 不发送上限，由供应商默认值决定；负数/非数字归零，与后端校验一致。
    const cap = normalizeMaxTokens(maxTokens);
    try { await onSave({ ...model, context_window_k: Number(context) || 0, thinking_type: thinking, reasoning_effort: effort, rate_per_second: Number(rps) || 0, rate_per_minute: Number(rpm) || 0, max_tokens: cap, max_tokens_field: model?.format === "openai" ? maxTokensField : "" }); }
    catch (e) { setError(e.message); }
    finally { lock.current = false; setSaving(false); }
  }
  return <Editor open={!!model} onClose={onClose} compact busy={saving || filling} icon={Cpu} title="编辑模型参数" description={model?.model || "模型配置"} onSubmit={save}
    footer={<><p className="provider-footer-summary">仅修改此模型的运行参数</p><div className="provider-footer-actions"><Button variant="ghost" disabled={saving || filling} onClick={onClose}>取消</Button><Button type="submit" disabled={saving || filling}>{saving ? "正在保存…" : "保存模型参数"}</Button></div></>}>
    <div className="provider-catalog-bar"><span>从公开目录补充常用参数</span><Button variant="soft" size="1" disabled={saving || filling} onClick={fill}><Wand2 size={14} />{filling ? "正在填充…" : "按目录填充"}</Button></div>
    {notice ? <p className="provider-form-notice" role="status">{notice}</p> : null}
    <Section title="容量与速率" description="留空表示沿用默认值或不限制请求速率。"><div className="provider-fields-grid provider-fields-grid--three">
      <Field label="上下文窗口（K）"><input type="number" min="0" step="1" value={context} onChange={e => setContext(e.target.value)} placeholder="默认" disabled={saving || filling} /></Field>
      <Field label="每秒请求数"><input type="number" min="0" step="any" value={rps} onChange={e => setRps(e.target.value)} placeholder="不限" disabled={saving || filling} /></Field>
      <Field label="每分钟请求数"><input type="number" min="0" step="1" value={rpm} onChange={e => setRpm(e.target.value)} placeholder="不限" disabled={saving || filling} /></Field>
    </div></Section>
    <Section title="输出上限" description="控制单次回复的最大输出 token；推理模型的思考 token 也计入。">
      <div className="provider-fields-grid">
        <Field label="最大输出 Token 数" hint={model?.format === "anthropic"
          ? "留空 = 使用平台默认 8192：Anthropic 的 max_tokens 是必填字段，无法省略。"
          : "留空 = 不强制限制：请求不携带上限参数，由供应商默认值决定；填写后随每次请求发出。"}>
          <input type="number" min="0" step="1" value={maxTokens} onChange={e => setMaxTokens(e.target.value)} placeholder="不限制（服务端默认）" disabled={saving || filling} />
        </Field>
        {model?.format === "openai" ? <Field label="请求字段名" hint="推理模型（o 系列 / GPT-5）只认 max_completion_tokens，收到 max_tokens 会直接报错。">
          <ThemeSelect value={maxTokensField || "max_tokens"} onValueChange={v => setMaxTokensField(v === "max_tokens" ? "" : v)} disabled={saving || filling}
            options={[{ value: "max_tokens", label: "max_tokens（默认）" }, { value: "max_completion_tokens", label: "max_completion_tokens（推理模型）" }]} />
        </Field> : null}
      </div>
      {model?.format !== "openai" ? <p className="provider-field__hint">该协议使用固定字段名（Anthropic：max_tokens；Responses：max_output_tokens），只需填写数值。</p> : null}
    </Section>
    <Section title="思考配置" description="仅在模型和协议支持时发送这些参数。"><div className="provider-fields-grid">
      <Field label="思考开关"><ThemeSelect value={thinking || "none"} onValueChange={value => setThinking(value === "none" ? "" : value)} disabled={saving || filling} options={[{ value: "none", label: "不发送" }, { value: "enabled", label: "开启" }, { value: "disabled", label: "关闭" }]} /></Field>
      <Field label="思考强度"><ThemeSelect value={effort || "none"} onValueChange={value => setEffort(value === "none" ? "" : value)} disabled={saving || filling} options={[{ value: "none", label: "不发送" }, ...[["minimal", "极低"], ["low", "低"], ["medium", "中"], ["high", "高"], ["xhigh", "极高"], ["max", "最高"]].map(([value, label]) => ({ value, label }))]} /></Field>
    </div></Section><ErrorMessage>{error}</ErrorMessage>
  </Editor>;
}
