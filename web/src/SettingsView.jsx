import { authedFetch, errorText } from "./lib/auth.js";
import { requestJSON } from "./lib/request.js";
import { defaultProfileId, firstNewDefaultId, profileList } from "./lib/models.js";
import { ConnectionNotice } from "./WorkspaceFeedback.jsx";
import { ProviderDialog, EditProviderDialog, EditModelDialog } from "./ModelProviderPanels.jsx";
import { formatLabel as fmtLabel, providerDisplayName, providerList } from "./lib/providers.js";
import { useEffect, useRef, useState } from "react";import { Badge, Box, Button, Card, Checkbox, Code, Flex, Heading, IconButton, ScrollArea, Separator, Dialog, Select, Switch, Table, Text, TextArea, TextField, Tooltip } from "./ui.jsx";
import { ArrowLeft, ArrowUpCircle, Check, ChevronRight, Cpu, FileText, FolderOpen, HardDrive, KeyRound, Palette, Pencil, Plug, Plus, RefreshCw, Shield, SlidersHorizontal, Sparkles, Terminal, Trash2, Undo2 } from "lucide-react";
import StorageManager from "./StorageManager.jsx";

/* 设置：与 DSH 相同的形态——打开后【左侧栏变成设置导航】，主区显示该分区的表单。
 * 不是弹窗、不是上下堆叠卡片、不是弹窗内的 tab。
 *   左侧 = 分区枚举（供应商 / 插件·MCP / 技能 / 权限 / 会话日志 / 运行环境 /
 *   运行开关 / 更新 / 账户安全 / 外观）
 *   右侧 = 选中分区的表单
 *
 * ── 设置页的统一标准（3.27；Julie 指出此前各分区是随意拼上去的）──
 * 每个分区都按同一骨架排布，禁止各写各的：
 *   ① SectionIntro：一句灰色小字，说明这个分区管什么；
 *   ② 列表：Card 分组（models 的供应商卡片是样板）或 ghost Table，
 *      行内操作统一用 IconButton size="1" variant="ghost"
 *     （编辑 Pencil / 删除 Trash2 红色 / 刷新 RefreshCw / 设为默认 Check），
 *      启用态统一用 Switch；
 *   ③ 底部主操作：Button size="2" variant="soft" + Plus；
 *   ④ 空列表统一用 EmptyState。
 * 对话框统一：Title size 4 + Description + Field 行 + 底部右对齐 [取消][保存]。
 * 只读展示（env/logs）只有 ①，没有 ③④。
 * Select 的触发面必须传 children 显示当前值（只给 placeholder 时它永远写着
 * “选择”，看着像没选——见 Composer 同款修复）。
 */

// 统一走 lib/auth.js：token 键与请求重试都由那一处决定（此前这里只读单个键，
// 与 api 层的键不一致时设置页的请求会全部 401）。
const jfetch = requestJSON;

const SECTIONS = [
  { id: "models", label: "供应商与模型", icon: Cpu },
  { id: "mcp", label: "插件 · MCP", icon: Plug },
  { id: "skills", label: "技能", icon: Sparkles },
  { id: "perm", label: "权限与审批", icon: Shield },
  { id: "logs", label: "会话日志", icon: FileText },
  { id: "env", label: "运行环境", icon: Terminal },
  { id: "run", label: "运行开关", icon: SlidersHorizontal },
  { id: "storage", label: "存储管理", icon: Trash2 },
  { id: "update", label: "更新", icon: ArrowUpCircle },
  { id: "account", label: "账户安全", icon: KeyRound },
  { id: "look", label: "外观", icon: Palette },
];

export default function SettingsView({ open, onOpenChange, initialSection, appearance, onAppearance, thinkingOpen = false, onThinkingOpen, version, health, toast, onProfilesChange }) {
  const [section, setSection] = useState("models");
  // 每次打开都定位到调用方指定的分区（默认 models；输入框的权限芯片会指定 perm）。
  // 只在 open 翻转时重置，打开后用户自己切分区不受影响。
  useEffect(() => { if (open) setSection(initialSection || "models"); }, [open]); // eslint-disable-line react-hooks/exhaustive-deps
  const [providers, setProviders] = useState([]);
  const [mcps, setMcps] = useState([]);
  const [skills, setSkills] = useState([]);
  const [rules, setRules] = useState([]);
  const [logs, setLogs] = useState([]);
  const [logStatusFilter, setLogStatusFilter] = useState("all");
  const [confirmClearLogs, setConfirmClearLogs] = useState(false);
  const [clearingLogs, setClearingLogs] = useState(false);
  const filteredLogs = logs.filter((r) => logStatusFilter === "all" || (r.status || "") === logStatusFilter);
  const [err, setErr] = useState("");
  const [loadError, setLoadError] = useState("");
  const [settingsLoading, setSettingsLoading] = useState(false);
  const [loadTick, setLoadTick] = useState(0);
  // Windows tool executor: effective status, a manual path draft, probe results
  // and the restricted file browser. Detection is explicit; the GET payload
  // already reports what the executor resolved, so opening the section is free.
  const [shell, setShell] = useState(null);
  const [shellDraft, setShellDraft] = useState("");
  const [shellErr, setShellErr] = useState("");
  const [shellBusy, setShellBusy] = useState("");
  const [shellProbe, setShellProbe] = useState(null);
  const [shellBrowse, setShellBrowse] = useState(null);
  // Global egress proxy: empty = direct. Applied to target traffic, LLM and
  // search fallbacks; saving rebuilds agents but does not restart the process.
  const [globalProxy, setGlobalProxy] = useState("");
  const [proxyBusy, setProxyBusy] = useState(false);
  const [proxyErr, setProxyErr] = useState("");
  const [addProvider, setAddProvider] = useState(false);   // 新增供应商
  const [addModelFor, setAddModelFor] = useState(null);     // 给某供应商加模型
  const [editProvider, setEditProvider] = useState(null);   // 编辑供应商端点
  const [editModel, setEditModel] = useState(null);         // 编辑模型参数
  const [deleteProviderTarget, setDeleteProviderTarget] = useState(null); // 空供应商删除确认
  const [modelsBusy, setModelsBusy] = useState(false);
  const modelMutation = useRef(false);
  const profileReload = useRef(null);
  const profileGeneration = useRef(0);
  useEffect(() => () => profileReload.current?.abort(), []);

  useEffect(() => {
    const resource = {
      models: ["/api/llm/providers", "providers", setProviders],
      mcp: ["/api/mcp", "servers", setMcps],
      skills: ["/api/skills", "skills", setSkills],
      perm: ["/api/intercept/rules", "rules", setRules],
      // Always-on usage ledger; llm_records is empty unless body recording is on.
      logs: ["/api/llm/usage?limit=100", "records", setLogs],
    }[section];
    setLoadError(""); setErr("");
    if (!resource) { setSettingsLoading(false); return; }
    const ac = new AbortController();
    const [url, field, update] = resource;
    setSettingsLoading(true);
    const generation = section === "models" ? ++profileGeneration.current : 0;
    if (section === "models") { profileReload.current?.abort(); profileReload.current = ac; }
    jfetch(url, { signal: ac.signal }).then(data => {
      if (ac.signal.aborted) return;
      if (section === "models" && generation !== profileGeneration.current) return;
      const items = Array.isArray(data) ? data : data?.[field];
      if (!Array.isArray(items)) throw new Error("列表数据格式无效，请重试");
      update(items);
      if (section === "models") onProfilesChange?.(items.flatMap(p => p.models || []));
    }).catch(e => { if (!ac.signal.aborted && (section !== "models" || generation === profileGeneration.current)) setLoadError(e.message); })
      .finally(() => { if (!ac.signal.aborted) setSettingsLoading(false); });
    return () => ac.abort();
  }, [section, loadTick]);

  const reloadShell = async () => {
    const d = await jfetch("/api/settings");
    setShell(d.git_bash || null);
    setShellDraft(d.git_bash?.configured || "");
    setGlobalProxy(d.global_proxy || "");
  };

  useEffect(() => {
    if (section !== "env") return;
    setShellErr("");
    const ac = new AbortController();
    reloadShell().catch(e => { if (!ac.signal.aborted) setShellErr(e.message); });
    return () => ac.abort();
  }, [section, loadTick]); // eslint-disable-line react-hooks/exhaustive-deps

  async function detectShell(path = "") {
    if (shellBusy) return;
    setShellBusy("detect"); setShellErr(""); setShellProbe(null);
    try {
      const d = await jfetch("/api/settings/git-bash/detect", {
        method: "POST", body: JSON.stringify(path ? { path } : {}),
      });
      setShellProbe(d);
      if (d.effective) setShell(d.effective);
      if (d.ok && d.shell?.path) { setShellDraft(d.shell.path); toast.success("检测通过，保存后下一条调用即生效"); }
      else if (!d.ok) setShellErr(d.error || d.detail || "未检测到可用执行器");
    } catch (e) { setShellErr(e.message); }
    finally { setShellBusy(""); }
  }

  async function saveShell(path) {
    if (shellBusy) return;
    setShellBusy("save"); setShellErr("");
    try {
      await jfetch("/api/settings", { method: "PUT", body: JSON.stringify({ git_bash_path: path }) });
      toast.success(path ? "已保存执行器" : "已恢复自动探测");
      setShellProbe(null);
      await reloadShell();
    } catch (e) { setShellErr(e.message); }
    finally { setShellBusy(""); }
  }

  async function browseShell(dir = "") {
    if (shellBusy) return;
    setShellBusy("browse"); setShellErr("");
    try { setShellBrowse(await jfetch(`/api/settings/git-bash/browse?dir=${encodeURIComponent(dir)}`)); }
    catch (e) { setShellErr(e.message); }
    finally { setShellBusy(""); }
  }

  async function saveGlobalProxy() {
    if (proxyBusy) return;
    setProxyBusy(true); setProxyErr("");
    try {
      await jfetch("/api/settings", { method: "PUT", body: JSON.stringify({ global_proxy: globalProxy.trim() }) });
      toast.success(globalProxy.trim() ? "全局出口代理已保存，即时生效" : "已清空：直连（真实 IP 可能暴露）");
      await reloadShell();
    } catch (e) { setProxyErr(e.message); }
    finally { setProxyBusy(false); }
  }

  // Real Windows Explorer dialog (server-side). Falls back to the in-app
  // browser when the host has no desktop session.
  async function pickShell() {
    if (shellBusy) return;
    setShellBusy("pick"); setShellErr("");
    try {
      const d = await jfetch("/api/settings/git-bash/pick", { method: "POST", body: "{}" });
      if (d.path) { setShellDraft(d.path); toast.success("已选择路径，请验证后保存"); }
    } catch (e) {
      setShellErr(e.message + "；已改用站内浏览");
      try { setShellBrowse(await jfetch("/api/settings/git-bash/browse?dir=")); } catch { /* keep the message */ }
    } finally { setShellBusy(""); }
  }

  async function reloadProviders() {
    profileReload.current?.abort();
    const ac = new AbortController(); profileReload.current = ac;
    const generation = ++profileGeneration.current;
    try {
      const list = providerList(await jfetch("/api/llm/providers", { signal: ac.signal }));
      if (ac.signal.aborted || generation !== profileGeneration.current) return;
      setProviders(list);
      onProfilesChange?.(list.flatMap(p => p.models || []));
      setLoadError("");
      return list;
    } catch (e) { if (!ac.signal.aborted && generation === profileGeneration.current) setLoadError(e.message); }
  }

  async function createModels(body, seed) {
    if (modelMutation.current) throw new Error("正在保存模型，请稍候");
    modelMutation.current = true; setModelsBusy(true);
    ++profileGeneration.current; profileReload.current?.abort();
    try {
      const before = profileList(await jfetch("/api/llm/profiles"));
      // A provider is created first and persists even if a model save below fails:
      // that is the user-visible contract (deleting the last model keeps it).
      let providerID = seed?.id;
      if (!providerID) {
        const created = await jfetch("/api/llm/providers", { method: "POST", body: JSON.stringify({
          name: body.provider_name || "", format: body.format, base_url: body.base_url,
          proxy: body.proxy, api_key: body.api_key,
        }) });
        providerID = created?.id;
        if (!providerID) throw new Error("供应商创建失败，请重试");
      }
      const created = [];
      let activated = !!defaultProfileId(before);
      for (const model of body.models) {
        const saved = await jfetch("/api/llm/profiles", { method: "POST", body: JSON.stringify({
          ...model, provider_id: providerID, name: model.model,
        }) });
        created.push(saved?.id);
        const id = firstNewDefaultId(before, created);
        if (!activated && id) {
          await jfetch("/api/llm/profiles/active", { method: "POST", body: JSON.stringify({ id }) });
          activated = true;
        }
      }
    } finally {
      await reloadProviders();
      modelMutation.current = false; setModelsBusy(false);
    }
  }

  async function activate(id) {
    if (modelMutation.current) return;
    modelMutation.current = true; setModelsBusy(true);
    try {
      await jfetch("/api/llm/profiles/active", { method: "POST", body: JSON.stringify({ id: Number(id) }) });
      toast.success("已切换默认模型");
      await reloadProviders();
    } catch (e) { toast.error(e.message); }
    finally { modelMutation.current = false; setModelsBusy(false); }
  }
  async function remove(profile) {
    if (modelMutation.current) return;
    modelMutation.current = true; setModelsBusy(true);
    try {
      await jfetch(`/api/llm/profiles/${profile.id}`, { method: "DELETE" });
      toast.success("已删除模型"); await reloadProviders();
    } catch (e) { toast.error(e.message); }
    finally { modelMutation.current = false; setModelsBusy(false); }
  }
  async function removeProvider(provider) {
    if (modelMutation.current || !provider || (provider.models || []).length) return;
    modelMutation.current = true; setModelsBusy(true);
    try {
      await jfetch(`/api/llm/providers/${provider.id}`, { method: "DELETE" });
      toast.success("已删除供应商"); setDeleteProviderTarget(null); await reloadProviders();
    } catch (e) { toast.error(e.message); }
    finally { modelMutation.current = false; setModelsBusy(false); }
  }

  /* ── MCP / 拦截规则 / 技能：后端早就有完整的增删改查（见 server.go 的
   *    /api/mcp、/api/intercept/rules、/api/skills），此前设置页只接了 GET，
   *    三个分区都是只读展示——这就是“一个名字一个按钮就完事”的根源。
   *    这里把写口全部接上，与 models 分区同款：卡片/表格 + 行内操作 +
   *    底部主操作 + 对话框。 */
  const [mcpBusy, setMcpBusy] = useState({});
  const [mcpDialog, setMcpDialog] = useState(null);   // null | "new" | MCPServer
  const [mcpTick, setMcpTick] = useState(0);          // 刷新后让各卡片重读工具列表
  const [ruleDialog, setRuleDialog] = useState(null); // null | "new" | InterceptRule
  const [skillDialog, setSkillDialog] = useState(false);
  async function reloadMCP() {
    try { const d = await jfetch("/api/mcp"); setMcps(Array.isArray(d) ? d : d.servers || []); } catch (e) { setErr(e.message); }
  }
  async function reloadRules() {
    try { const d = await jfetch("/api/intercept/rules"); setRules(Array.isArray(d) ? d : d.rules || []); } catch (e) { setErr(e.message); }
  }
  async function reloadSkills() {
    try { const d = await jfetch("/api/skills"); setSkills(Array.isArray(d) ? d : d.skills || []); } catch (e) { setErr(e.message); }
  }
  async function saveMCP(body) {
    try {
      await jfetch("/api/mcp", { method: "POST", body: JSON.stringify(body) });
      toast.success(body.id ? "MCP 服务已更新" : "MCP 服务已添加");
      setMcpDialog(null); reloadMCP();
    } catch (e) { toast.error(e.message); }
  }
  async function toggleMCP(m) {
    if (mcpBusy[m.id]) return;
    setMcpBusy((b) => ({ ...b, [m.id]: true }));
    try {
      await jfetch("/api/mcp", { method: "POST", body: JSON.stringify({ ...m, enabled: !m.enabled }) });
      setMcps((ps) => ps.map((x) => (x.id === m.id ? { ...x, enabled: !m.enabled } : x)));
    } catch (e) { toast.error(e.message); }
    finally { setMcpBusy((b) => ({ ...b, [m.id]: false })); }
  }
  async function deleteMCP(m) {
    try { await jfetch(`/api/mcp/${m.id}`, { method: "DELETE" }); toast.success("已删除"); reloadMCP(); }
    catch (e) { toast.error(e.message); }
  }
  async function refreshMCP(m) {
    if (mcpBusy[m.id]) return;
    setMcpBusy((b) => ({ ...b, [m.id]: true }));
    try {
      await jfetch(`/api/mcp/${m.id}/refresh`, { method: "POST", body: JSON.stringify({}) });
      toast.success("工具列表已刷新"); setMcpTick((t) => t + 1);
    } catch (e) { toast.error(e.message); }
    finally { setMcpBusy((b) => ({ ...b, [m.id]: false })); }
  }
  async function saveRule(body) {
    try {
      if (body.id) await jfetch(`/api/intercept/rules/${body.id}`, { method: "PUT", body: JSON.stringify(body) });
      else await jfetch("/api/intercept/rules", { method: "POST", body: JSON.stringify(body) });
      toast.success(body.id ? "规则已更新" : "规则已添加");
      setRuleDialog(null); reloadRules();
    } catch (e) { toast.error(e.message); }
  }
  async function toggleRule(r) {
    try {
      await jfetch(`/api/intercept/rules/${r.id}/toggle`, { method: "POST", body: JSON.stringify({ enabled: !r.enabled }) });
      setRules((ps) => ps.map((x) => (x.id === r.id ? { ...x, enabled: !r.enabled } : x)));
    } catch (e) { toast.error(e.message); }
  }
  async function deleteRule(r) {
    try { await jfetch(`/api/intercept/rules/${r.id}`, { method: "DELETE" }); toast.success("已删除"); reloadRules(); }
    catch (e) { toast.error(e.message); }
  }
  async function saveSkill(body) {
    try {
      await jfetch("/api/skills", { method: "POST", body: JSON.stringify(body) });
      toast.success("技能已新建"); setSkillDialog(false); reloadSkills();
    } catch (e) { toast.error(e.message); }
  }
  async function deleteSkill(s) {
    try { await jfetch(`/api/skills/${encodeURIComponent(s.name)}`, { method: "DELETE" }); toast.success("已删除"); reloadSkills(); }
    catch (e) { toast.error(e.message); }
  }

  // toast 在 App 里是 {success, error, info} 对象（见 toast.jsx），不可当函数调用；
  // 老代码的 toast?.(msg, isErr) 调用形会在运行时抛错，已全改为 toast.success/error，
  // 新代码的 say() 只是同一写法的兼容壳。
  const say = (msg, isErr) => {
    if (!toast) return;
    if (isErr) { if (toast.error) toast.error(msg); else if (typeof toast === "function") toast(msg, true); }
    else { if (toast.success) toast.success(msg); else if (typeof toast === "function") toast(msg); }
  };

  /* ── 运行开关：GET/PUT /api/settings（扁平键值，见 server/server.go 的
   *    settingsPayload / putSettings；PUT 只发改动的键，后端按 *bool/*int
   *    做部分更新）。未读到之前不渲染开关，只显示加载态，不闪现错误值。 */
  const [runSettings, setRunSettings] = useState(null);
  const [runErr, setRunErr] = useState("");
  const [runBusy, setRunBusy] = useState({});
  const [subagentMaxDraft, setSubagentMaxDraft] = useState("0");
  const [toolMaxDraft, setToolMaxDraft] = useState("0");
  async function clearLogs() {
    if (clearingLogs) return;
    setClearingLogs(true);
    try {
      const d = await jfetch("/api/llm/usage", { method: "DELETE" });
      setLogs([]);
      setConfirmClearLogs(false);
      say(`已清空 ${d?.deleted ?? 0} 条用量记录`);
    } catch (e) { say(`清空失败：${e.message}`, true); }
    finally { setClearingLogs(false); }
  }

  const loadRunSettings = async () => {
    setRunErr("");
    try {
      const d = await jfetch("/api/settings");
      setRunSettings(d || {});
      setSubagentMaxDraft(String(d?.subagent_max_parallel ?? 0));
      setToolMaxDraft(String(d?.tool_max_concurrency ?? 0));
    } catch (e) { setRunErr(e.message); }
  };
  useEffect(() => {
    if ((section === "run" || section === "logs") && runSettings === null && !runErr) loadRunSettings();
  }, [section]); // eslint-disable-line react-hooks/exhaustive-deps
  async function toggleRun(key, label) {
    if (!runSettings || runBusy[key]) return;
    const next = !runSettings[key];
    const prev = runSettings;
    setRunBusy((b) => ({ ...b, [key]: true }));
    setRunSettings((s) => ({ ...s, [key]: next }));
    try {
      await jfetch("/api/settings", { method: "PUT", body: JSON.stringify({ [key]: next }) });
      say(`${label}已${next ? "开启" : "关闭"}`);
    } catch (e) {
      setRunSettings(prev);
      say(`${label}切换失败：${e.message}`, true);
    } finally {
      setRunBusy((b) => ({ ...b, [key]: false }));
    }
  }
  async function saveOpeningMode(mode) {
    if (runBusy.subagent_opening_mode) return;
    setRunBusy((b) => ({ ...b, subagent_opening_mode: true }));
    try {
      await jfetch("/api/settings", { method: "PUT", body: JSON.stringify({ subagent_opening_mode: mode }) });
      setRunSettings((s) => ({ ...s, subagent_opening_mode: mode }));
      say(mode === "off" ? "已关闭主动派发（新对话无子代理工具）" : mode === "confirm" ? "已开局确认模式" : "已恢复自主派发");
    } catch (e) { say(`保存失败：${e.message}`, true); }
    finally { setRunBusy((b) => ({ ...b, subagent_opening_mode: false })); }
  }
  async function saveToolMax() {
    const n = Number(toolMaxDraft);
    if (!Number.isInteger(n) || n < 0 || n > 256) { say("工具并发上限需为 0–256 的整数（0 = 默认 25）", true); return; }
    setRunBusy((b) => ({ ...b, tool_max_concurrency: true }));
    try {
      await jfetch("/api/settings", { method: "PUT", body: JSON.stringify({ tool_max_concurrency: n }) });
      setRunSettings((s) => ({ ...s, tool_max_concurrency: n }));
      say(n > 0 ? `工具并发上限已设为 ${n}` : "工具并发已恢复默认（25）");
    } catch (e) { say(`保存失败：${e.message}`, true); }
    finally { setRunBusy((b) => ({ ...b, tool_max_concurrency: false })); }
  }

  async function saveSubagentMax() {
    const n = Number(subagentMaxDraft);
    if (!Number.isInteger(n) || n < 0) { say("子代理并发上限需为 ≥ 0 的整数（0 = 不限）", true); return; }
    setRunBusy((b) => ({ ...b, subagent_max_parallel: true }));
    try {
      await jfetch("/api/settings", { method: "PUT", body: JSON.stringify({ subagent_max_parallel: n }) });
      setRunSettings((s) => ({ ...s, subagent_max_parallel: n }));
      say(n > 0 ? `子代理并发上限已设为 ${n}` : "子代理并发已设为不限");
    } catch (e) { say(`保存失败：${e.message}`, true); }
    finally { setRunBusy((b) => ({ ...b, subagent_max_parallel: false })); }
  }

  /* ── 自更新：GET /api/update/check（?force=1 强制回源）、
   *    POST /api/update/apply（202 后台下载）、POST /api/update/rollback、
   *    GET /api/update/stream（SSE 推送 {phase, percent, message, version, error}）。
   *    应用/回滚成功后服务端退出、由守护脚本拉起（退出码 75），UI 只提示重启。 */
  const [upd, setUpd] = useState(null);
  const [updErr, setUpdErr] = useState("");
  const [updBusy, setUpdBusy] = useState(false);
  const [updProg, setUpdProg] = useState(null);
  const [updLines, setUpdLines] = useState([]);
  async function checkUpdate(force) {
    setUpdBusy(true); setUpdErr("");
    try {
      const d = await jfetch(`/api/update/check${force ? "?force=1" : ""}`);
      setUpd(d);
    } catch (e) { setUpdErr(e.message); }
    finally { setUpdBusy(false); }
  }
  useEffect(() => {
    if (section !== "update") return;
    checkUpdate(false);
    // 流用 cookie 鉴权（EventSource 不能设请求头，见 LoginGate）。浏览器会自动
    // 重连，但 cookie 缺失/过期时必须让操作者看到原因，而不是静默失败。
    let streamErrorShown = false;
    const es = new EventSource("/api/update/stream");
    es.onopen = () => { streamErrorShown = false; };
    es.onmessage = (e) => {
      try {
        const p = JSON.parse(e.data);
        setUpdProg(p);
        if (p.message) setUpdLines((ls) => [...ls.slice(-49), `${UPD_PHASE[p.phase] || p.phase || ""} ${p.message}${p.percent >= 0 ? `（${p.percent}%）` : ""}`.trim()]);
      } catch { /* 忽略非 JSON 帧 */ }
    };
    es.onerror = () => {
      if (streamErrorShown) return;
      streamErrorShown = true;
      setUpdLines((ls) => [...ls.slice(-49), "更新事件流中断：请确认已登录且 cookie 可用，浏览器会自动重试"]);
    };
    return () => es.close();
  }, [section]); // eslint-disable-line react-hooks/exhaustive-deps
  async function applyUpdate() {
    if (!upd?.has_update) return;
    setUpdBusy(true);
    try {
      const d = await jfetch("/api/update/apply", { method: "POST", body: JSON.stringify({}) });
      setUpdLines((ls) => [...ls, `已提交更新到 ${d?.target || upd.latest}，开始下载…`]);
      say(`已开始更新到 ${d?.target || upd.latest}，服务即将重启，请稍后刷新`);
    } catch (e) { say(`应用更新失败：${e.message}`, true); }
    finally { setUpdBusy(false); }
  }
  async function rollbackUpdate() {
    setUpdBusy(true);
    try {
      await jfetch("/api/update/rollback", { method: "POST", body: JSON.stringify({}) });
      say("已回滚到上一版本，服务即将重启，请稍后刷新");
    } catch (e) { say(`回滚失败：${e.message}`, true); }
    finally { setUpdBusy(false); }
  }

  /* ── 改密码：POST /api/auth/change-password
   *    {old_password, new_password}（见 d46c53b 的 server/auth.go；
   *    后端要求新密码至少 8 位、不超过 72 字节）。 */
  const [oldPw, setOldPw] = useState("");
  const [newPw, setNewPw] = useState("");
  const [newPw2, setNewPw2] = useState("");
  const [pwBusy, setPwBusy] = useState(false);
  async function changePassword() {
    if (newPw.length < 8) { say("新密码至少 8 位", true); return; }
    if (newPw !== newPw2) { say("两次输入的新密码不一致", true); return; }
    setPwBusy(true);
    try {
      await jfetch("/api/auth/change-password", { method: "POST", body: JSON.stringify({ old_password: oldPw, new_password: newPw }) });
      say("密码已修改，下次登录请用新密码");
      setOldPw(""); setNewPw(""); setNewPw2("");
    } catch (e) { say(`修改密码失败：${e.message}`, true); }
    finally { setPwBusy(false); }
  }

  const modelCount = providers.reduce((n, pv) => n + (pv.models?.length || 0), 0);

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Content className={`settings-dialog${section === "models" ? " settings-dialog--models" : ""}`} maxWidth="none"
                      style={section === "models" ? { padding: 0, overflow: "hidden" } : { width: "min(920px, 94vw)", height: "min(640px, 86vh)", padding: 0, overflow: "hidden" }}>
      <div className="settings-grid">
      {/* 弹窗内的左栏：设置导航 */}
      <aside className="settings-rail" aria-label="设置导航">
        <Flex align="center" gap="2" px="3" pt="3" pb="2">
          <Tooltip content="返回会话">
            <IconButton size="1" variant="ghost" color="gray" aria-label="返回会话" onClick={() => onOpenChange(false)}><ArrowLeft size={15} /></IconButton>
          </Tooltip>
          <Dialog.Title>设置</Dialog.Title>
        </Flex>
        <ScrollArea style={{ flex: 1 }}>
          <Flex direction="column" gap="1" px="2" py="2">
            {SECTIONS.map((s) => {
              const Icon = s.icon;
              const active = section === s.id;
              return (
                <button key={s.id} className={"set-nav" + (active ? " active" : "")} onClick={() => setSection(s.id)}>
                  <Icon size={14} />
                  <span>{s.label}</span>
                </button>
              );
            })}
          </Flex>
        </ScrollArea>
        <Separator size="4" />
        <Box px="3" py="2"><Text size="1" color="gray">artex-harness {version ? "v" + version : ""}</Text></Box>
      </aside>

      {/* 弹窗内的右栏：分区表单 */}
      <div className="settings-main">
        <div className="settings-section-header">
          <Text size="3" weight="medium">{SECTIONS.find((s) => s.id === section)?.label}</Text>
          {section === "models" ? <Text size="1" color="gray">{providers.length} 个供应商 · {modelCount} 个模型</Text> : null}
        </div>
        <ScrollArea style={{ flex: 1 }}>
          <Box className={section === "models" ? "model-settings-content" : undefined} px="5" py="4" style={{ maxWidth: section === "models" ? "none" : 900 }}>
            {err ? <Card size="1" mb="3"><Text size="1" color="red">{err}</Text></Card> : null}
            {settingsLoading ? <p role="status" className="empty-state__description">正在加载…</p> : null}
            {loadError ? <ConnectionNotice title="此分区暂时不可用" message={loadError} onRetry={() => setLoadTick(n => n + 1)} /> : null}
            <div hidden={settingsLoading || !!loadError}>

            {section === "models" && (
              <div className="model-settings">
                <div className="model-settings-intro">
                  <div><h2>连接你的模型服务</h2><p>在供应商下管理模型与连接配置。全局默认模型用于自由对话和未指定模型的任务。</p></div>
                  <Button variant="solid" disabled={modelsBusy} onClick={() => setAddProvider(true)}><Plus size={15} />添加供应商</Button>
                </div>
                {providers.map((pv) => (
                  <section key={pv.id} className="provider-card" aria-label={`${providerDisplayName(pv)} 供应商`}>
                    <header className="provider-card__header">
                      <span className="provider-card__icon"><Cpu size={21} /></span>
                      <div className="provider-card__heading"><h3>{providerDisplayName(pv)}</h3><span className="provider-protocol">{fmtLabel(pv.format)} · {pv.models.length} 个模型{pv.name ? "" : " · 未命名"}</span></div>
                      <Badge color={pv.api_key_hint ? "green" : "gray"}>{pv.api_key_hint ? "已配置密钥" : "未配置密钥"}</Badge>
                      <div className="provider-card__actions">
                        <Button size="1" variant={pv.name ? "ghost" : "soft"} onClick={() => setEditProvider(pv)}><Pencil size={13} />{pv.name ? "编辑供应商" : "命名供应商"}</Button>
                        <Button size="1" variant="soft" onClick={() => setAddModelFor(pv)}><Plus size={13} />添加模型</Button>
                        {!pv.models.length ? <Tooltip content="删除空供应商"><IconButton color="red" aria-label={`删除供应商：${providerDisplayName(pv)}`} disabled={modelsBusy} onClick={() => setDeleteProviderTarget(pv)}><Trash2 size={14} /></IconButton></Tooltip> : null}
                      </div>
                    </header>
                    <div className="provider-card__connection"><span>API 端点</span><code title={pv.base_url || "默认端点"}>{pv.base_url || "默认端点"}</code></div>
                    {pv.proxy ? <div className="provider-card__connection"><span>出站代理</span><code>{pv.proxy}</code></div> : null}
                    {!pv.models.length ? <p className="provider-picker-empty">暂无模型；供应商连接配置会保留，可随时继续添加模型。</p> : null}
                    {pv.models.length ? <div className="provider-model-table-wrap">
                      <table className="provider-model-table">
                        <colgroup><col className="provider-model-column" /><col /><col /><col /><col /><col className="provider-actions-column" /></colgroup>
                        <thead><tr><th scope="col">模型</th><th scope="col">上下文</th><th scope="col">输出上限</th><th scope="col">思考</th><th scope="col">速率</th><th scope="col"><span className="visually-hidden">模型操作</span></th></tr></thead>
                        <tbody>{pv.models.map(m => (
                          <tr key={m.id}>
                            <td><div className="provider-model-name"><span title={m.model}>{m.model}</span>{m.is_default ? <Badge color="green">全局默认</Badge> : null}</div></td>
                            <td>{m.context_window_k ? `${m.context_window_k}K` : "默认"}</td>
                            <td>{m.max_tokens ? `${m.max_tokens} tok` : "不限"}</td>
                            <td>{[m.thinking_type, m.reasoning_effort].filter(Boolean).join(" / ") || "默认"}</td>
                            <td>{m.rate_per_second ? `${m.rate_per_second}/s` : m.rate_per_minute ? `${m.rate_per_minute}/min` : "不限"}</td>
                            <td><div className="provider-model-actions">
                              <Tooltip content="编辑模型参数"><IconButton aria-label={`编辑模型：${m.model}`} onClick={() => setEditModel(m)}><Pencil size={14} /></IconButton></Tooltip>
                              {!m.is_default ? <Tooltip content="设为全局默认模型"><IconButton aria-label={`设为默认模型：${m.model}`} disabled={modelsBusy} onClick={() => activate(m.id)}><Check size={14} /></IconButton></Tooltip> : null}
                              <Tooltip content="删除模型"><IconButton color="red" aria-label={`删除模型：${m.model}`} disabled={modelsBusy} onClick={() => remove(m)}><Trash2 size={14} /></IconButton></Tooltip>
                            </div></td>
                          </tr>
                        ))}</tbody>
                      </table>
                    </div> : null}
                  </section>
                ))}
                {!providers.length ? <div className="provider-settings-empty"><Cpu size={28} /><h3>添加第一个供应商</h3><p>配置 API 端点与模型后，即可在会话中选择并使用。</p></div> : null}
              </div>
            )}

            {section === "mcp" && (
              <Flex direction="column" gap="3">
                <SectionIntro>MCP 服务给 agent 提供外部工具。添加后自动发现工具列表；工具需按 agent 可见性授权后才能被调用。</SectionIntro>
                {mcps.map((m) => (
                  <Card key={m.id || m.name} size="1">
                    <Flex direction="column" gap="2">
                      <Flex align="center" gap="2" wrap="wrap">
                        <Text size="2" weight="medium">{m.name}</Text>
                        <Code size="1">{m.transport || "—"}</Code>
                        {m.url ? <Code size="1">{m.url}</Code> : m.command ? <Code size="1">{m.command}</Code> : null}
                        {m.command && parseArgs(m.args).length ? <Text size="1" color="gray">{parseArgs(m.args).length} 个参数</Text> : null}
                        <Box style={{ marginLeft: "auto" }}>
                          <Flex gap="1" align="center">
                            <Switch checked={!!m.enabled} disabled={!!mcpBusy[m.id]} onCheckedChange={() => toggleMCP(m)} aria-label="启用" />
                            <IconButton size="1" variant="ghost" aria-label="重新发现工具" disabled={!!mcpBusy[m.id]} onClick={() => refreshMCP(m)}><RefreshCw size={12} /></IconButton>
                            <IconButton size="1" variant="ghost" aria-label="编辑" onClick={() => setMcpDialog(m)}><Pencil size={12} /></IconButton>
                            <IconButton size="1" variant="ghost" color="red" aria-label="删除" onClick={() => deleteMCP(m)}><Trash2 size={12} /></IconButton>
                          </Flex>
                        </Box>
                      </Flex>
                      <Separator size="4" />
                      <MCPTools serverId={m.id} tick={mcpTick} />
                    </Flex>
                  </Card>
                ))}
                {!mcps.length ? <EmptyState>还没有 MCP 服务。添加后 agent 可以调用它提供的工具。</EmptyState> : null}
                <Button size="2" variant="soft" onClick={() => setMcpDialog("new")}><Plus size={13} /> 添加 MCP 服务</Button>
              </Flex>
            )}

            {section === "skills" && (
              <Flex direction="column" gap="3">
                <SectionIntro>技能是 agent 可调用的能力包，存在服务端的 skills/ 目录；调用次数来自实际使用记录。内置黑盒技能库（侦察、各类漏洞验证、证据标准、报告写作）默认绑定对话 agent（harness/渗透测试），无需配置即可触发；单 agent 的可见技能目前经 `/api/visibility/skill/*` 接口开关，界面暂未提供入口。</SectionIntro>
                {skills.map((s) => (
                  <Card key={s.name || s} size="1">
                    <Flex direction="column" gap="2">
                      <Flex align="center" gap="2" wrap="wrap">
                        <Text size="2" weight="medium">{s.name || s}</Text>
                        {(s.mcps || []).map((n) => <Badge key={n} size="1" variant="soft">{n}</Badge>)}
                        <Box style={{ marginLeft: "auto" }}>
                          <Flex gap="1" align="center">
                            <Text size="1" color="gray">调用 {s.calls ?? 0} 次 · {s.tasks ?? 0} 个任务</Text>
                            <IconButton size="1" variant="ghost" color="red" aria-label="删除" onClick={() => deleteSkill(s)}><Trash2 size={12} /></IconButton>
                          </Flex>
                        </Box>
                      </Flex>
                      {s.description ? <Text size="1" color="gray" style={{ lineHeight: 1.6 }}>{s.description}</Text> : null}
                      <Text size="1" color="gray">
                        {(s.files || []).length} 个文件
                        {s.last_used ? ` · 最近使用 ${String(s.last_used).replace("T", " ").slice(0, 19)}` : " · 从未调用"}
                      </Text>
                    </Flex>
                  </Card>
                ))}
                {!skills.length ? <EmptyState>还没有技能。新建一个，或把技能目录放进服务端的 skills/ 文件夹。</EmptyState> : null}
                <Button size="2" variant="soft" onClick={() => setSkillDialog(true)}><Plus size={13} /> 新建技能</Button>
              </Flex>
            )}

            {section === "perm" && (
              <Flex direction="column" gap="3">
                <SectionIntro>拦截规则决定工具调用是放行、拦截还是转人工审批；内置的破坏性命令保护是平台底线。规则内容默认收成一行，点开看完整正则。</SectionIntro>
                {(() => {
                  const builtin = rules.filter((r) => String(r.name || "").startsWith("[内置]"));
                  const custom = rules.filter((r) => !String(r.name || "").startsWith("[内置]"));
                  const list = (items) => (
                    <Flex direction="column" gap="2">
                      {items.map((r) => (
                        <RuleRow key={r.id} rule={r}
                                 onToggle={() => toggleRule(r)}
                                 onEdit={() => setRuleDialog(r)}
                                 onDelete={() => deleteRule(r)} />
                      ))}
                    </Flex>
                  );
                  return (
                    <>
                      <Flex align="center" gap="2">
                        <Text size="2" weight="medium">自定义规则</Text>
                        <Badge size="1" variant="soft">{custom.length}</Badge>
                      </Flex>
                      {custom.length ? list(custom) : <EmptyState>还没有自定义拦截规则。</EmptyState>}
                      <Separator size="4" />
                      <Flex align="center" gap="2">
                        <Text size="2" weight="medium">内置保护</Text>
                        <Badge size="1" variant="soft">{builtin.length}</Badge>
                        <Text size="1" color="gray">可停用，删除后不会自动重建</Text>
                      </Flex>
                      {list(builtin)}
                    </>
                  );
                })()}
                <Button size="2" variant="soft" onClick={() => setRuleDialog("new")}><Plus size={13} /> 添加规则</Button>
              </Flex>
            )}

            {section === "logs" && (
              <Flex direction="column" gap="3">
                <SectionIntro>最近 60 次 LLM 调用的实测用量：模型、输入/输出 token、耗时与状态。暂停记录后新调用不再写入账本（历史记录保留）。</SectionIntro>
                <Flex align="center" gap="2" wrap="wrap">
                  <Text size="1" weight="medium">记录用量</Text>
                  <Switch checked={runSettings?.llm_usage_enabled ?? true} disabled={!runSettings || !!runBusy.llm_usage_enabled}
                          onCheckedChange={() => toggleRun("llm_usage_enabled", "用量记录")} aria-label="记录 LLM 用量" />
                  {runSettings?.llm_usage_enabled === false ? <Badge size="1" variant="soft" color="amber">已暂停记录</Badge> : null}
                  <Box style={{ marginLeft: "auto" }} />
                  <Select.Root value={logStatusFilter} onValueChange={setLogStatusFilter} aria-label="状态过滤">
                    <Select.Trigger placeholder="状态" style={{ width: 130, flex: "none" }}><Text size="1">{logStatusFilter === "all" ? "全部状态" : logStatusFilter === "ok" ? "成功" : "失败"}</Text></Select.Trigger>
                    <Select.Content>
                      <Select.Item value="all">全部状态</Select.Item>
                      <Select.Item value="ok">成功</Select.Item>
                      <Select.Item value="error">失败</Select.Item>
                    </Select.Content>
                  </Select.Root>
                  <Tooltip content="刷新">
                    <IconButton size="1" variant="ghost" aria-label="刷新会话日志" onClick={() => setLoadTick((n) => n + 1)}><RefreshCw size={12} /></IconButton>
                  </Tooltip>
                  <Button size="1" variant="soft" color="red" disabled={!logs.length || clearingLogs} onClick={() => setConfirmClearLogs(true)}>
                    <Trash2 size={12} /> 清空记录
                  </Button>
                </Flex>
                <Table.Root size="1" variant="surface">
                <Table.Header><Table.Row>
                  <Table.ColumnHeaderCell>时间</Table.ColumnHeaderCell>
                  <Table.ColumnHeaderCell>模型</Table.ColumnHeaderCell>
                  <Table.ColumnHeaderCell>输入</Table.ColumnHeaderCell>
                  <Table.ColumnHeaderCell>输出</Table.ColumnHeaderCell>
                  <Table.ColumnHeaderCell>耗时</Table.ColumnHeaderCell>
                  <Table.ColumnHeaderCell>状态</Table.ColumnHeaderCell>
                </Table.Row></Table.Header>
                <Table.Body>
                  {filteredLogs.slice(0, 60).map((r, i) => (
                    <Table.Row key={r.id || i} align="center">
                      <Table.Cell><Text size="1" color="gray">{String(r.ts || "").replace("T", " ").slice(0, 19)}</Text></Table.Cell>
                      <Table.Cell><Code size="1">{r.model || "—"}</Code></Table.Cell>
                      <Table.Cell><Text size="1">{r.input_tokens ?? "—"}</Text></Table.Cell>
                      <Table.Cell><Text size="1">{r.output_tokens ?? "—"}</Text></Table.Cell>
                      <Table.Cell><Text size="1" color="gray">{r.latency_ms ? `${(r.latency_ms / 1000).toFixed(1)}s` : "—"}</Text></Table.Cell>
                      <Table.Cell><Badge size="1" variant="soft" color={r.status === "ok" ? "green" : "red"}>{r.status || "—"}</Badge></Table.Cell>
                    </Table.Row>
                  ))}
                  {!filteredLogs.length ? <Table.Row><Table.Cell colSpan={6}><Text size="1" color="gray">{logs.length ? "当前筛选下暂无记录" : "暂无记录"}</Text></Table.Cell></Table.Row> : null}
                </Table.Body>
              </Table.Root>
              <Dialog.Root open={confirmClearLogs} onOpenChange={(o) => !o && setConfirmClearLogs(false)}>
                <Dialog.Content maxWidth={420}>
                  <Dialog.Title>清空会话日志？</Dialog.Title>
                  <Dialog.Description>将删除全部用量记录（含历史汇总数据源），不可恢复；正在进行的调用不受影响，之后的新调用会从空账本重新记起。</Dialog.Description>
                  <Flex gap="2" justify="end">
                    <Button size="1" variant="ghost" disabled={clearingLogs} onClick={() => setConfirmClearLogs(false)}>取消</Button>
                    <Button size="1" color="red" disabled={clearingLogs} onClick={clearLogs}>{clearingLogs ? "清空中…" : "确认清空"}</Button>
                  </Flex>
                </Dialog.Content>
              </Dialog.Root>
              </Flex>
            )}

            {section === "env" && (
              <Flex direction="column" gap="3">
                <SectionIntro>服务和运行参数是只读事实。Windows 上工具调用默认优先 Git Bash；可自动检测，也可手动选择本机已有的执行器。</SectionIntro>
                <Row k="服务" v={health?.service || "artex-harness"} />
                <Row k="版本" v={health?.version || version || "—"} />
                <Row k="监听" v={window.location.host} />
                <Row k="消息同步" v="轮询（since 游标，运行中 400ms / 空闲 1.2s）" />
                <Row k="运行时长" v="不设预算：主对话与子代理都运行到完成；仅显式停止或服务关闭会取消" />
                <Row k="最大轮次" v="按 agent 配置（agents.max_turns，0 = 不限）" />

                <Separator size="4" />
                <Flex align="center" gap="2">
                  <Terminal size={14} />
                  <Text size="2" weight="medium">工具执行器</Text>
                  {shell?.applicable ? null : <Badge size="1" variant="soft">仅 Windows 生效</Badge>}
                </Flex>
                {shellErr ? <Text size="1" color="red" role="alert">{shellErr}</Text> : null}
                {!shell?.applicable ? (
                  <Text size="1" color="gray">当前平台 {shell?.platform || "—"} 直接使用系统 bash，本设置仅作记录。</Text>
                ) : (
                  <>
                    <Card size="1">
                      <Flex direction="column" gap="2">
                        <Flex align="center" gap="2">
                          <Text size="1" color="gray">当前</Text>
                          <Badge size="1" variant="soft"
                                 color={shell?.family === "bash" || shell?.family === "busybox" ? "green" : shell?.family === "powershell" ? "amber" : "red"}>
                            {shell?.family === "bash" ? "Git Bash" : shell?.family === "busybox" ? "BusyBox" : shell?.family === "powershell" ? "PowerShell（降级）" : (shell?.family || "未解析")}
                          </Badge>
                          <Text size="1" color="gray">
                            {shell?.source === "explicit" ? "手动指定" : shell?.source?.startsWith("detect") ? "自动探测（Git Bash 优先）" : shell?.source === "fallback" ? "兜底" : "—"}
                          </Text>
                        </Flex>
                        <Code size="1" style={{ overflowWrap: "anywhere" }}>{shell?.path || "—"}</Code>
                        {shell?.reason ? <Text size="1" color="gray">{shell.reason}</Text> : null}
                        <Flex gap="2" wrap="wrap">
                          <Button size="1" variant="soft" disabled={!!shellBusy} onClick={() => detectShell()}>
                            {shellBusy === "detect" ? "检测中…" : "自动检测 Git Bash"}
                          </Button>
                          <Button size="1" variant="ghost" disabled={!!shellBusy} onClick={pickShell}>{shellBusy === "pick" ? "等待选择…" : "浏览本机…"}</Button>
                          <Button size="1" variant="ghost" disabled={!!shellBusy} onClick={() => browseShell()}>站内浏览</Button>
                          {shell?.configured ? <Button size="1" variant="ghost" disabled={!!shellBusy} onClick={() => saveShell("")}>恢复自动探测</Button> : null}
                        </Flex>
                      </Flex>
                    </Card>
                    <Flex gap="2" align="center" wrap="wrap">
                      <TextField.Root style={{ flex: "1 1 320px", minWidth: 0 }} placeholder="C:\Program Files\Git\bin\bash.exe"
                                      value={shellDraft} onChange={(e) => setShellDraft(e.target.value)} />
                      <Button size="1" variant="soft" disabled={!!shellBusy || !shellDraft.trim()}
                              onClick={() => detectShell(shellDraft.trim())}>验证</Button>
                      <Button size="1" variant="solid" disabled={!!shellBusy}
                              onClick={() => saveShell(shellDraft.trim())}>保存</Button>
                    </Flex>
                    {shellProbe?.candidates?.filter((c) => c.ok).length ? (
                      <Card size="1">
                        <Text size="1" color="gray" as="div" mb="1">检测到的 POSIX 执行器（按优先顺序，点击保存）：</Text>
                        {shellProbe.candidates.filter((c) => c.ok).map((s) => (
                          <Flex key={s.path} align="center" gap="2" py="1">
                            <Text size="1" className="mono" truncate style={{ flex: 1 }}>{s.path}</Text>
                            <Button size="1" variant="ghost" disabled={!!shellBusy} onClick={() => saveShell(s.path)}>使用</Button>
                          </Flex>
                        ))}
                      </Card>
                    ) : null}
                    {shellProbe?.detail ? <Text size="1" color="gray">{shellProbe.detail}</Text> : null}
                  </>
                )}

                <Separator size="4" />
                <Flex align="center" gap="2">
                  <Shield size={14} />
                  <Text size="2" weight="medium">全局出口代理</Text>
                  {globalProxy ? <Badge size="1" variant="soft" color="green">已启用</Badge> : <Badge size="1" variant="soft" color="amber">直连</Badge>}
                </Flex>
                <Text size="1" color="gray">
                  目标流量、Bash/WebFetch（未开流量捕获时）、LLM 与搜索（未单独配置代理时）统一走这里，避免暴露本机真实 IP。
                  支持 http / https / socks5，可带 user:pass。保存即生效，无需重启进程；清空 = 直连。
                </Text>
                {proxyErr ? <Text size="1" color="red" role="alert">{proxyErr}</Text> : null}
                <Flex gap="2" align="center" wrap="wrap">
                  <TextField.Root style={{ flex: "1 1 320px", minWidth: 0 }}
                                  placeholder="socks5://127.0.0.1:7897 或 http://user:pass@host:port"
                                  value={globalProxy} onChange={(e) => setGlobalProxy(e.target.value)} />
                  <Button size="1" variant="solid" disabled={proxyBusy} onClick={saveGlobalProxy}>{proxyBusy ? "保存中…" : "保存"}</Button>
                </Flex>
              </Flex>
            )}

            {section === "run" && (
              <Flex direction="column" gap="3">
                <SectionIntro>开关即时保存；流量捕获切换后，后台会重建 agent 以使新状态生效。</SectionIntro>
                {runErr ? (
                  <Card size="1"><Text size="1" color="red">{runErr} <Button size="1" variant="soft" onClick={loadRunSettings}>重试</Button></Text></Card>
                ) : !runSettings ? (
                  <Text size="1" color="gray">读取中…</Text>
                ) : (
                  <>
                    {RUN_TOGGLES.map((t) => (
                      <Flex key={t.key} align="center" gap="3" style={{ maxWidth: 640 }}>
                        <Box style={{ flex: 1, minWidth: 0 }}>
                          <Text size="2">{t.label}</Text>
                          <Text size="1" color="gray" style={{ display: "block", lineHeight: 1.6 }}>{t.hint}</Text>
                        </Box>
                        <Switch checked={!!runSettings[t.key]} disabled={!!runBusy[t.key]}
                                onCheckedChange={() => toggleRun(t.key, t.label)} />
                      </Flex>
                    ))}
                    <Separator size="4" />
                    <Flex align="center" gap="3" style={{ maxWidth: 640 }}>
                      <Box style={{ flex: 1, minWidth: 0 }}>
                        <Text size="2">子代理最大并发数量</Text>
                        <Text size="1" color="gray" style={{ display: "block", lineHeight: 1.6 }}>
                          每个对话/任务同时运行的后台子代理上限；达到上限时模型会被告知等待已有子代理完成。0 = 不限。
                        </Text>
                      </Box>
                      <TextField.Root size="2" style={{ width: 72 }} value={subagentMaxDraft}
                        onChange={(e) => setSubagentMaxDraft(e.target.value)} />
                      <Button size="1" variant="soft"
                        disabled={!!runBusy.subagent_max_parallel}
                        onClick={saveSubagentMax}>保存</Button>
                    </Flex>
                    <Flex align="center" gap="3" style={{ maxWidth: 640 }}>
                      <Box style={{ flex: 1, minWidth: 0 }}>
                        <Text size="2">工具最大并发数量</Text>
                        <Text size="1" color="gray" style={{ display: "block", lineHeight: 1.6 }}>
                          同一对话轮次内同时执行的工具调用上限；只控制并行度，不改变每个工具自身的审计钩子与人工授权检查。0 = 默认 25，下一轮生效。
                        </Text>
                      </Box>
                      <TextField.Root size="2" style={{ width: 72 }} value={toolMaxDraft}
                        onChange={(e) => setToolMaxDraft(e.target.value)} />
                      <Button size="1" variant="soft"
                        disabled={!!runBusy.tool_max_concurrency}
                        onClick={saveToolMax}>保存</Button>
                    </Flex>
                    <Flex align="center" gap="3" style={{ maxWidth: 640 }}>
                      <Box style={{ flex: 1, minWidth: 0 }}>
                        <Text size="2">开局子代理策略</Text>
                        <Text size="1" color="gray" style={{ display: "block", lineHeight: 1.6 }}>
                          自主派发：模型按判据自行决定（默认）；开局确认：新对话首条任务型消息先弹窗询问是否允许开局并行派发；不主动派发：对话不提供子代理工具，AI 全程独做。
                        </Text>
                      </Box>
                      <Select.Root value={runSettings.subagent_opening_mode || "auto"} onValueChange={(v) => saveOpeningMode(v)} aria-label="开局子代理策略">
                        <Select.Trigger placeholder="策略" style={{ width: 180, flex: "none" }}>
                          <Text size="1">{{ auto: "自主派发", confirm: "开局确认", off: "不主动派发" }[runSettings.subagent_opening_mode || "auto"]}</Text>
                        </Select.Trigger>
                        <Select.Content>
                          <Select.Item value="auto">自主派发</Select.Item>
                          <Select.Item value="confirm">开局确认</Select.Item>
                          <Select.Item value="off">不主动派发</Select.Item>
                        </Select.Content>
                      </Select.Root>
                    </Flex>
                  </>
                )}
              </Flex>
            )}

            {section === "update" && (
              <Flex direction="column" gap="3">
                <SectionIntro>检查并应用服务端更新；应用或回滚后服务将重启，请稍后刷新页面。</SectionIntro>
                {updErr ? (
                  <Card size="1"><Text size="1" color="red">{updErr} <Button size="1" variant="soft" onClick={() => checkUpdate(true)}>重试</Button></Text></Card>
                ) : null}
                {!upd && !updErr ? <Text size="1" color="gray">读取中…</Text> : null}
                {upd ? (
                  <>
                    <Flex direction="column" gap="2">
                      <Row k="当前版本" v={upd.current || "—"} />
                      <Row k="最新版本" v={upd.latest || "未查到"} />
                      <Row k="运行方式" v={upd.mode || "—"} />
                      <Row k="平台" v={[upd.os, upd.arch].filter(Boolean).join(" / ") || "—"} />
                      {upd.has_backup ? <Row k="备份" v="有上一版本备份，可回滚" /> : null}
                      {upd.published_at ? <Row k="发布时间" v={String(upd.published_at).replace("T", " ").slice(0, 19)} /> : null}
                    </Flex>
                    {upd.error ? <Text size="1" color="red">检查失败：{upd.error}</Text> : null}
                    {upd.boot_notice ? <Text size="1" color="amber" style={{ lineHeight: 1.6 }}>{upd.boot_notice}</Text> : null}
                    {upd.rolled_back ? <Text size="1" color="amber">上次启动检测到回滚。</Text> : null}
                    {upd.comparable === false && upd.reason ? <Text size="1" color="gray" style={{ lineHeight: 1.6 }}>{upd.reason}</Text> : null}
                    {upd.has_update ? (
                      <Flex align="center" gap="2">
                        <Badge size="1" variant="soft" color="green">有新版本 {upd.latest}</Badge>
                        {upd.asset_available === false ? <Text size="1" color="amber">当前平台暂无对应安装包</Text> : null}
                      </Flex>
                    ) : upd.latest ? (
                      <Badge size="1" variant="soft" color="gray">已是最新版本</Badge>
                    ) : null}
                    {upd.notes ? (
                      <Text size="1" color="gray" style={{ lineHeight: 1.6, whiteSpace: "pre-wrap" }}>
                        {String(upd.notes).slice(0, 500)}
                      </Text>
                    ) : null}
                  </>
                ) : null}
                <Flex gap="2" wrap="wrap">
                  <Button size="2" variant="soft" onClick={() => checkUpdate(true)} disabled={updBusy}>
                    <RefreshCw size={13} className={updBusy ? "spin" : ""} /> 检查更新
                  </Button>
                  <Button size="2" disabled={!upd?.has_update || updBusy || updProg?.phase === "downloading"}
                          onClick={applyUpdate}>应用更新</Button>
                  <Button size="2" variant="soft" color="gray" disabled={!upd?.has_backup || updBusy}
                          onClick={rollbackUpdate}>回滚到上一版本</Button>
                </Flex>
                {updProg && updProg.phase !== "idle" ? (
                  <Flex align="center" gap="2">
                    <Text size="2" weight="medium">{UPD_PHASE[updProg.phase] || updProg.phase}</Text>
                    {updProg.percent >= 0 ? <Text size="1" color="gray">{updProg.percent}%</Text> : null}
                    {updProg.version ? <Code size="1">{updProg.version}</Code> : null}
                    {updProg.error ? <Text size="1" color="red">{updProg.error}</Text> : null}
                  </Flex>
                ) : (
                  <Text size="1" color="gray">当前无进行中的更新。</Text>
                )}
                {updLines.length ? <pre className="replay-md">{updLines.join("\n")}</pre> : null}
              </Flex>
            )}

            {section === "account" && (
              <Flex direction="column" gap="3" style={{ maxWidth: 420 }}>
                <SectionIntro>修改管理员密码；新密码至少 8 位、不超过 72 字节，修改成功后当前会话不受影响，下次登录请用新密码。</SectionIntro>
                <Field label="当前密码">
                  <TextField.Root type="password" value={oldPw} onChange={(e) => setOldPw(e.target.value)} autoComplete="current-password" />
                </Field>
                <Field label="新密码">
                  <TextField.Root type="password" value={newPw} onChange={(e) => setNewPw(e.target.value)} autoComplete="new-password" placeholder="至少 8 位" />
                </Field>
                <Field label="确认新密码">
                  <TextField.Root type="password" value={newPw2} onChange={(e) => setNewPw2(e.target.value)} autoComplete="new-password" />
                </Field>
                <Flex gap="2">
                  <Button size="2" disabled={pwBusy || !oldPw || !newPw} onClick={changePassword}>
                    {pwBusy ? "修改中…" : "修改密码"}
                  </Button>
                </Flex>
              </Flex>
            )}

            {section === "storage" && (
              <StorageManager toast={toast} />
            )}

            {section === "look" && (
              <Flex direction="column" gap="3">
                <SectionIntro>外观跟随系统，或固定浅色 / 深色。</SectionIntro>
                <Flex align="center" gap="3">
                  <Text size="2">主题</Text>
                  {["inherit", "light", "dark"].map((v) => (
                    <Button key={v} size="1" variant={appearance === v ? "solid" : "soft"} onClick={() => onAppearance(v)}>
                      {v === "inherit" ? "跟随系统" : v === "light" ? "浅色" : "深色"}
                    </Button>
                  ))}
                </Flex>
                <Flex align="center" gap="3">
                  <Box style={{ flex: 1 }}>
                    <Text size="2">思考详情默认展开</Text>
                    <Text size="1" color="gray" as="div">关闭时思考只显示单行概要（生成中显示最新一行）；开启后历史思考默认展开完整正文。</Text>
                  </Box>
                  <Switch checked={!!thinkingOpen} onCheckedChange={onThinkingOpen} aria-label="思考详情默认展开" />
                </Flex>
              </Flex>
            )}
            </div>
          </Box>
        </ScrollArea>
      </div>
      </div>

      <Dialog.Root open={!!deleteProviderTarget} onOpenChange={(o) => !o && setDeleteProviderTarget(null)}>
        <Dialog.Content maxWidth={420}>
          <Dialog.Title>删除供应商？</Dialog.Title>
          <Dialog.Description>「{providerDisplayName(deleteProviderTarget)}」下已没有模型；删除后其端点与密钥配置将一并移除，不可恢复。</Dialog.Description>
          <Flex gap="2" justify="end">
            <Button size="1" variant="ghost" disabled={modelsBusy} onClick={() => setDeleteProviderTarget(null)}>取消</Button>
            <Button size="1" color="red" disabled={modelsBusy} onClick={() => removeProvider(deleteProviderTarget)}>{modelsBusy ? "删除中…" : "确认删除"}</Button>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>
      <ProviderDialog open={addProvider} onClose={() => setAddProvider(false)}
        onSave={async (body) => { try {
          await createModels(body);
          toast.success(body.models.length > 1 ? `已添加供应商与 ${body.models.length} 个模型` : "已添加供应商");
          setAddProvider(false);
        } catch (e) { toast.error(e.message); throw e; } }} />
      <ProviderDialog open={!!addModelFor} seed={addModelFor} onClose={() => setAddModelFor(null)}
        onSave={async (body) => { try {
          await createModels(body, addModelFor);
          toast.success(`已添加 ${body.models.length} 个模型`); setAddModelFor(null);
        } catch (e) { toast.error(e.message); throw e; } }} />
      <EditProviderDialog pv={editProvider} onClose={() => setEditProvider(null)}
        onSave={async (patch) => { try {
          await jfetch("/api/llm/providers", { method: "POST", body: JSON.stringify({ ...patch, id: Number(editProvider.id) }) });
          toast.success("供应商已更新"); setEditProvider(null); reloadProviders();
        } catch (e) { toast.error(e.message); throw e; } }} />
      <EditModelDialog model={editModel} onClose={() => setEditModel(null)}
        onSave={async (b) => { try { await jfetch("/api/llm/profiles", { method: "POST", body: JSON.stringify({ ...b, id: Number(b.id) }) }); toast.success("模型已更新"); setEditModel(null); reloadProviders(); } catch (e) { toast.error(e.message); throw e; } }} />
      <MCPDialog server={mcpDialog} onClose={() => setMcpDialog(null)} onSave={saveMCP} />
      <RuleDialog rule={ruleDialog} onClose={() => setRuleDialog(null)} onSave={saveRule} />
      <SkillDialog open={skillDialog} onClose={() => setSkillDialog(false)} onSave={saveSkill} />

      {/* Executor browser: directories + the handful of known shell executables. */}
      <Dialog.Root open={!!shellBrowse} onOpenChange={(o) => !o && setShellBrowse(null)}>
        <Dialog.Content maxWidth="560px">
          <Dialog.Title size="4">选择本机执行器</Dialog.Title>
          <Dialog.Description size="1" color="gray">只列出目录与已知的 shell 可执行文件；选中后回到表单验证并保存。</Dialog.Description>
          {shellBrowse ? (
            <Flex direction="column" gap="2" mt="2">
              <Flex gap="2" align="center">
                <Button size="1" variant="ghost" disabled={!shellBrowse.parent || !!shellBusy}
                        onClick={() => browseShell(shellBrowse.parent)}>上级</Button>
                <Code size="1" truncate style={{ flex: 1 }}>{shellBrowse.dir || "选择一个盘符"}</Code>
                <Button size="1" variant="ghost" disabled={!!shellBusy} onClick={() => browseShell("")}>盘符</Button>
              </Flex>
              {shellBrowse.resolved ? <Text size="1" color="gray">实际位置：{shellBrowse.resolved}</Text> : null}
              <ScrollArea style={{ maxHeight: 300 }}>
                {(shellBrowse.roots || []).map((r) => (
                  <Button key={r} size="1" variant="ghost" onClick={() => browseShell(r)}>{r}</Button>
                ))}
                {(shellBrowse.dirs || []).map((d) => (
                  <Flex key={d} align="center" gap="2" py="1">
                    <Text size="1" truncate style={{ flex: 1 }}>{d}</Text>
                    <Button size="1" variant="ghost" onClick={() => browseShell(shellBrowse.dir ? shellBrowse.dir + "\\" + d : d)}>进入</Button>
                  </Flex>
                ))}
                {(shellBrowse.shells || []).map((s) => (
                  <Flex key={s.path} align="center" gap="2" py="1">
                    <Terminal size={12} />
                    <Text size="1" className="mono" truncate style={{ flex: 1 }}>{s.name}</Text>
                    <Button size="1" variant="soft" onClick={() => { setShellDraft(s.path); setShellBrowse(null); }}>选择</Button>
                  </Flex>
                ))}
              </ScrollArea>
            </Flex>
          ) : <Text size="1" color="gray">读取中…</Text>}
          <Flex gap="3" mt="4" justify="end">
            <Dialog.Close><Button variant="soft" color="gray">关闭</Button></Dialog.Close>
          </Flex>
        </Dialog.Content>
      </Dialog.Root>
      </Dialog.Content>
    </Dialog.Root>
  );
}

const Row = ({ k, v }) => (
  <Flex justify="between" gap="3" style={{ maxWidth: 520 }}>
    <Text size="1" color="gray">{k}</Text>
    <Text size="1">{v}</Text>
  </Flex>
);

/* 运行开关的键名与 settingsPayload / putSettings 一致（bool，除并发上限为 int）。
 * 顺序即界面顺序：前 5 个是任务要求的必接开关，后两个同属同一扁平设置，顺手接上。 */
const RUN_TOGGLES = [
  { key: "traffic_capture", label: "流量捕获", hint: "开启后 agent 流量经录制代理，可绑定到发现做证据；关闭后 agent 不再挂代理、不再有流量工具。" },
  { key: "agent_traffic_binding", label: "Agent 自动绑定流量", hint: "登记漏洞时自动把录到的流量绑定到该发现（手动绑定始终可用）。" },
  { key: "llm_record", label: "LLM 调用正文录制", hint: "额外保存完整的请求/响应正文用于排查；会话日志的 token 用量无需开启此项。" },
  { key: "conversation_ai_title", label: "AI 自动命名标题", hint: "新会话首条消息后由模型生成简短标题并替换到侧栏与页签；关闭时沿用截取首行 40 字的标题。" },
];

/* 自更新 SSE 的 phase 取值（见 selfupdate/stage.go）。 */
const UPD_PHASE = { idle: "空闲", downloading: "下载中", verifying: "校验中", extracting: "解压中", staged: "已暂存", failed: "失败" };




const Field = ({ label, children }) => (
  <Box style={{ flex: 1, minWidth: 120 }}>
    <Text size="1" color="gray" as="div" mb="1">{label}</Text>
    {children}
  </Box>
);

/* ── 统一标准共用件（3.27）── */
const SectionIntro = ({ children }) => (
  <Text size="1" color="gray" style={{ lineHeight: 1.6 }}>{children}</Text>
);
const EmptyState = ({ children }) => (
  <Text size="1" color="gray" style={{ lineHeight: 1.6 }}>{children}</Text>
);

const ACTION_LABEL = { allow: "放行", ask: "转人工审批", deny: "拦截" };
const TARGET_LABEL = { tool_name: "工具名", tool_input: "工具参数" };
const TYPE_LABEL = { string: "精确匹配", regex: "正则匹配" };

/* MCP 的 args 是 JSON 数组、env 是 JSON 对象；对话框里按“每行一个”编辑。 */
const parseArgs = (raw) => {
  if (!raw) return [];
  if (Array.isArray(raw)) return raw.filter((x) => typeof x === "string");
  if (typeof raw === "string") { try { const v = JSON.parse(raw); return Array.isArray(v) ? v : []; } catch { return []; } }
  return [];
};
const envToLines = (raw) => {
  if (!raw) return "";
  let obj = raw;
  if (typeof raw === "string") { try { obj = JSON.parse(raw); } catch { return ""; } }
  if (!obj || typeof obj !== "object" || Array.isArray(obj)) return "";
  return Object.entries(obj).map(([k, v]) => `${k}=${v}`).join("\n");
};
const linesToEnv = (text) => {
  const env = {};
  for (const line of text.split("\n")) {
    const s = line.trim();
    if (!s) continue;
    const i = s.indexOf("=");
    if (i <= 0) throw new Error(`环境变量格式不对：${s}（应为 KEY=VALUE）`);
    env[s.slice(0, i).trim()] = s.slice(i + 1).trim();
  }
  return env;
};

/* MCP 卡片里的工具列表：GET /api/mcp/{id}/tools（缓存的发现结果）。
 * 顶层组件，用 authedFetch 直接读（jfetch 只活在 SettingsView 作用域内）。 */
function MCPTools({ serverId, tick }) {
  const [tools, setTools] = useState(null); // null = 读取中
  const [err, setErr] = useState("");
  useEffect(() => {
    let dead = false;
    setTools(null); setErr("");
    authedFetch(`/api/mcp/${serverId}/tools`, { credentials: "include" })
      .then(async (r) => { if (!r.ok) throw new Error(await errorText(r)); return r.json(); })
      .then((d) => { if (!dead) setTools(d.tools || []); })
      .catch((e) => { if (!dead) setErr(e.message); });
    return () => { dead = true; };
  }, [serverId, tick]);
  if (err) return <Text size="1" color="red">工具列表读取失败：{err}</Text>;
  if (tools === null) return <Text size="1" color="gray">正在读取工具…</Text>;
  if (!tools.length) return <Text size="1" color="gray">暂无工具：可能尚未发现成功，点右上角刷新重新发现。</Text>;
  return (
    <Flex wrap="wrap" gap="2">
      {tools.map((t) => (
        <Tooltip key={t.name} content={t.description || t.name}>
          <Badge size="1" variant="soft">{t.name}</Badge>
        </Tooltip>
      ))}
    </Flex>
  );
}

/* MCP 服务表单：新增 / 编辑。transport 决定必填项（stdio 要命令，http/sse 要 URL）。 */
function MCPDialog({ server, onClose, onSave }) {
  const isNew = server === "new";
  const [name, setName] = useState("");
  const [transport, setTransport] = useState("stdio");
  const [command, setCommand] = useState("");
  const [argsText, setArgsText] = useState("");
  const [url, setUrl] = useState("");
  const [envText, setEnvText] = useState("");
  const [enabled, setEnabled] = useState(true);
  const [insecure, setInsecure] = useState(false);
  const [err, setErr] = useState("");
  useEffect(() => {
    if (!server) return;
    if (server === "new") {
      setName(""); setTransport("stdio"); setCommand(""); setArgsText("");
      setUrl(""); setEnvText(""); setEnabled(true); setInsecure(false);
    } else {
      setName(server.name || ""); setTransport(server.transport || "stdio");
      setCommand(server.command || ""); setArgsText(parseArgs(server.args).join("\n"));
      setUrl(server.url || ""); setEnvText(envToLines(server.env));
      setEnabled(!!server.enabled); setInsecure(!!server.insecure);
    }
    setErr("");
  }, [server]);
  const submit = () => {
    if (!name.trim()) { setErr("名称不能为空"); return; }
    if (transport === "stdio" && !command.trim()) { setErr("stdio 需要启动命令"); return; }
    if ((transport === "http" || transport === "sse") && !url.trim()) { setErr("http / sse 需要 URL"); return; }
    let env = {};
    try { env = linesToEnv(envText); } catch (e) { setErr(e.message); return; }
    onSave({
      id: isNew ? 0 : server.id,
      name: name.trim(), transport,
      command: transport === "stdio" ? command.trim() : "",
      args: argsText.split("\n").map((s) => s.trim()).filter(Boolean),
      env,
      url: transport === "stdio" ? "" : url.trim(),
      enabled, insecure: transport === "stdio" ? false : insecure,
    });
  };
  return (
    <Dialog.Root open={!!server} onOpenChange={(o) => !o && onClose()}>
      <Dialog.Content maxWidth="520px">
        <Dialog.Title size="4">{isNew ? "添加 MCP 服务" : `编辑 MCP 服务 ${server?.name || ""}`}</Dialog.Title>
        <Dialog.Description size="1" color="gray">MCP 服务给 agent 提供外部工具；保存后自动发现工具列表。</Dialog.Description>
        <Flex direction="column" gap="3" mt="3">
          <Field label="名称"><TextField.Root value={name} onChange={(e) => setName(e.target.value)} placeholder="例如 github-mcp" /></Field>
          <Field label="传输方式">
            <Select.Root value={transport} onValueChange={setTransport}>
              <Select.Trigger style={{ width: "100%" }}>{transport === "stdio" ? "stdio（本地命令）" : transport === "http" ? "http（远程 URL）" : "sse（远程 URL）"}</Select.Trigger>
              <Select.Content>
                <Select.Item value="stdio">stdio（本地命令）</Select.Item>
                <Select.Item value="http">http（远程 URL）</Select.Item>
                <Select.Item value="sse">sse（远程 URL）</Select.Item>
              </Select.Content>
            </Select.Root>
          </Field>
          {transport === "stdio" ? (<>
            <Field label="启动命令"><TextField.Root value={command} onChange={(e) => setCommand(e.target.value)} placeholder="npx" /></Field>
            <Field label="参数（每行一个）"><TextArea value={argsText} onChange={(e) => setArgsText(e.target.value)} placeholder={"-y\n@mcp/server-github"} rows={3} /></Field>
          </>) : (
            <Field label="URL"><TextField.Root value={url} onChange={(e) => setUrl(e.target.value)} placeholder="https://…/mcp" /></Field>
          )}
          <Field label="环境变量（每行 KEY=VALUE，可选）"><TextArea value={envText} onChange={(e) => setEnvText(e.target.value)} placeholder="GITHUB_TOKEN=…" rows={2} /></Field>
          <Flex gap="3">
            <Field label="启用"><Switch checked={enabled} onCheckedChange={setEnabled} aria-label="启用" /></Field>
            {transport !== "stdio" ? (
              <Field label="跳过 TLS 校验（自签证书）"><Switch checked={insecure} onCheckedChange={setInsecure} aria-label="跳过 TLS 校验" /></Field>
            ) : null}
          </Flex>
          {err ? <Text size="1" color="red">{err}</Text> : null}
        </Flex>
        <Flex gap="3" mt="4" justify="end">
          <Dialog.Close><Button variant="soft" color="gray">取消</Button></Dialog.Close>
          <Button onClick={submit}>保存</Button>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  );
}

/* 拦截规则表单：新增 / 编辑。枚举与后端 validateInterceptRuleReq 一致
 *（match_target: tool_name | tool_input；match_type: string | regex；
 * action: allow | deny | ask）。超时字段界面不暴露，编辑时原样保留。 */
/* One rule as a compact row: the regex stays on a single ellipsized line and
 * expands on click, so long expressions no longer break the table layout. */
function RuleRow({ rule, onToggle, onEdit, onDelete }) {
  const [open, setOpen] = useState(false);
  const builtin = String(rule.name || "").startsWith("[内置]");
  const name = String(rule.name || "").replace(/^\[内置\]\s*/, "");
  return (
    <div className={"rule-row" + (rule.enabled ? "" : " rule-row--off")}>
      <div className="rule-row__head">
        {builtin ? <Badge size="1" variant="soft">内置</Badge> : null}
        <Badge size="1" variant="soft" color={rule.action === "deny" ? "red" : rule.action === "ask" ? "amber" : "green"}>
          {ACTION_LABEL[rule.action] || rule.action || "—"}
        </Badge>
        <span className="rule-row__name" title={rule.name}>{name}</span>
        <Switch checked={!!rule.enabled} onCheckedChange={onToggle} aria-label="启用" />
        <IconButton size="1" variant="ghost" aria-label="编辑" onClick={onEdit}><Pencil size={12} /></IconButton>
        <IconButton size="1" variant="ghost" color="red" aria-label="删除" onClick={onDelete}><Trash2 size={12} /></IconButton>
      </div>
      <button type="button" className="rule-row__pattern" title={rule.pattern} aria-expanded={open} onClick={() => setOpen((v) => !v)}>
        <ChevronRight size={11} className="tool-call__chev" style={{ transform: open ? "rotate(90deg)" : "none" }} />
        <Code size="1" truncate>{rule.pattern}</Code>
      </button>
      {open ? <Code size="1" variant="ghost" className="mono rule-row__full">{rule.pattern}</Code> : null}
      <Text size="1" color="gray" as="div" className="rule-row__meta">
        {TARGET_LABEL[rule.match_target] || rule.match_target} · {TYPE_LABEL[rule.match_type] || rule.match_type}
      </Text>
    </div>
  );
}

function RuleDialog({ rule, onClose, onSave }) {
  const isNew = rule === "new";
  const [name, setName] = useState("");
  const [action, setAction] = useState("ask");
  const [matchTarget, setMatchTarget] = useState("tool_name");
  const [matchType, setMatchType] = useState("string");
  const [pattern, setPattern] = useState("");
  const [message, setMessage] = useState("");
  const [priority, setPriority] = useState("100");
  const [enabled, setEnabled] = useState(true);
  const [err, setErr] = useState("");
  useEffect(() => {
    if (!rule) return;
    if (rule === "new") {
      setName(""); setAction("ask"); setMatchTarget("tool_name"); setMatchType("string");
      setPattern(""); setMessage(""); setPriority("100"); setEnabled(true);
    } else {
      setName(rule.name || ""); setAction(rule.action || "ask");
      setMatchTarget(rule.match_target || "tool_name"); setMatchType(rule.match_type || "string");
      setPattern(rule.pattern || ""); setMessage(rule.message || "");
      setPriority(String(rule.priority ?? 100)); setEnabled(!!rule.enabled);
    }
    setErr("");
  }, [rule]);
  const submit = () => {
    if (!name.trim()) { setErr("规则名不能为空"); return; }
    if (!pattern.trim()) { setErr("匹配内容不能为空"); return; }
    const p = Number(priority);
    if (!Number.isInteger(p)) { setErr("优先级需为整数"); return; }
    const base = isNew ? { timeout_enabled: false, timeout_seconds: 0, timeout_action: "" } : rule;
    onSave({
      ...base, id: isNew ? 0 : rule.id,
      name: name.trim(), action, match_target: matchTarget, match_type: matchType,
      pattern: pattern.trim(), message: message.trim(), priority: p, enabled,
    });
  };
  return (
    <Dialog.Root open={!!rule} onOpenChange={(o) => !o && onClose()}>
      <Dialog.Content maxWidth="520px">
        <Dialog.Title size="4">{isNew ? "添加规则" : `编辑规则 ${rule?.name || ""}`}</Dialog.Title>
        <Dialog.Description size="1" color="gray">拦截规则决定工具调用是放行、拦截还是转人工审批。</Dialog.Description>
        <Flex direction="column" gap="3" mt="3">
          <Field label="规则名"><TextField.Root value={name} onChange={(e) => setName(e.target.value)} placeholder="例如 禁止删除系统文件" /></Field>
          <Flex gap="3">
            <Field label="动作">
              <Select.Root value={action} onValueChange={setAction}>
                <Select.Trigger style={{ width: "100%" }}>{ACTION_LABEL[action] || action}</Select.Trigger>
                <Select.Content>
                  <Select.Item value="allow">放行</Select.Item>
                  <Select.Item value="ask">转人工审批</Select.Item>
                  <Select.Item value="deny">拦截</Select.Item>
                </Select.Content>
              </Select.Root>
            </Field>
            <Field label="优先级">
              <TextField.Root value={priority} onChange={(e) => setPriority(e.target.value)} placeholder="100" />
            </Field>
          </Flex>
          <Flex gap="3">
            <Field label="匹配对象">
              <Select.Root value={matchTarget} onValueChange={setMatchTarget}>
                <Select.Trigger style={{ width: "100%" }}>{TARGET_LABEL[matchTarget] || matchTarget}</Select.Trigger>
                <Select.Content>
                  <Select.Item value="tool_name">工具名</Select.Item>
                  <Select.Item value="tool_input">工具参数</Select.Item>
                </Select.Content>
              </Select.Root>
            </Field>
            <Field label="匹配方式">
              <Select.Root value={matchType} onValueChange={setMatchType}>
                <Select.Trigger style={{ width: "100%" }}>{TYPE_LABEL[matchType] || matchType}</Select.Trigger>
                <Select.Content>
                  <Select.Item value="string">精确匹配</Select.Item>
                  <Select.Item value="regex">正则匹配</Select.Item>
                </Select.Content>
              </Select.Root>
            </Field>
          </Flex>
          <Field label="匹配内容"><TextField.Root value={pattern} onChange={(e) => setPattern(e.target.value)} placeholder={matchType === "regex" ? "例如 ^rm\\s+-rf\\s+/" : "例如 Bash"} /></Field>
          <Field label="提示消息（命中时展示，可选）"><TextField.Root value={message} onChange={(e) => setMessage(e.target.value)} placeholder="例如 该操作已被规则拦截" /></Field>
          <Field label="启用"><Switch checked={enabled} onCheckedChange={setEnabled} aria-label="启用" /></Field>
          {err ? <Text size="1" color="red">{err}</Text> : null}
        </Flex>
        <Flex gap="3" mt="4" justify="end">
          <Dialog.Close><Button variant="soft" color="gray">取消</Button></Dialog.Close>
          <Button onClick={submit}>保存</Button>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  );
}

/* 技能表单：新建。名称须符合后端 validSkillName（小写字母/数字/连字符，
 * 首尾与连续连字符除外）；描述必填。上传既有技能走服务端 skills/ 目录。 */
function SkillDialog({ open, onClose, onSave }) {
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [license, setLicense] = useState("");
  const [compatibility, setCompatibility] = useState("");
  const [err, setErr] = useState("");
  useEffect(() => {
    if (!open) return;
    setName(""); setDescription(""); setLicense(""); setCompatibility(""); setErr("");
  }, [open]);
  const submit = () => {
    const n = name.trim();
    if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(n) || n.length > 64) { setErr("名称只允许小写字母、数字与连字符，首尾不能是连字符，最长 64 字符"); return; }
    if (!description.trim()) { setErr("描述不能为空"); return; }
    onSave({ name: n, description: description.trim(), license: license.trim(), compatibility: compatibility.trim() });
  };
  return (
    <Dialog.Root open={open} onOpenChange={(o) => !o && onClose()}>
      <Dialog.Content maxWidth="520px">
        <Dialog.Title size="4">新建技能</Dialog.Title>
        <Dialog.Description size="1" color="gray">技能是 agent 可调用的能力包；保存后在服务端的 skills/ 目录生成骨架。</Dialog.Description>
        <Flex direction="column" gap="3" mt="3">
          <Field label="名称"><TextField.Root value={name} onChange={(e) => setName(e.target.value)} placeholder="例如 web-recon" /></Field>
          <Field label="描述"><TextArea value={description} onChange={(e) => setDescription(e.target.value)} placeholder="一句话说明这个技能是干什么的" rows={3} /></Field>
          <Flex gap="3">
            <Field label="许可（可选）"><TextField.Root value={license} onChange={(e) => setLicense(e.target.value)} placeholder="例如 MIT" /></Field>
            <Field label="兼容性（可选）"><TextField.Root value={compatibility} onChange={(e) => setCompatibility(e.target.value)} placeholder="例如 artex-harness" /></Field>
          </Flex>
          {err ? <Text size="1" color="red">{err}</Text> : null}
        </Flex>
        <Flex gap="3" mt="4" justify="end">
          <Dialog.Close><Button variant="soft" color="gray">取消</Button></Dialog.Close>
          <Button onClick={submit}>保存</Button>
        </Flex>
      </Dialog.Content>
    </Dialog.Root>
  );
}
