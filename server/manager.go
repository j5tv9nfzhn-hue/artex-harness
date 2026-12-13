package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/agent"
	pgdb "github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/enrich"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/traffic"
	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

type Manager struct {
	dir         string
	pg          *pgdb.DB
	assets      *pgdb.AssetStore
	traffic     atomic.Pointer[traffic.Traffic] // process-wide recording proxy (may be nil)
	trafficAddr string                          // configured -proxy address; empty = capture disabled
	trafficMu   sync.Mutex                      // serializes traffic pause/resume during storage deletion
	enrich      *enrich.Engine                  // engine-side asset auto-completion (DNS/HTTP)
	interceptor *intercept.Interceptor          // user-configured tool-call interception rules
	mu          sync.RWMutex                    // guards the settings mirrors below

	trafficOn bool // 流量捕获开关（缺省开；settings.traffic_capture 可关）
	llmRecOn  bool // LLM 录制开关（默认关；settings.llm_record）
	// subagentOpeningMode 是开局子代理策略: auto | confirm | off
	// （settings.subagent_opening_mode；默认 auto = 模型按判据自主派发）。
	subagentOpeningMode string
	llmUsageOn          bool // LLM 用量账本开关（默认开；settings.llm_usage_enabled；会话日志「暂停记录」）
	// 联网搜索开关与来源（默认关；settings.web_search_*）。brave-free 需要 braveKey；tavily 需要 tavilyKey。
	// webSearchProxy 是独立出口代理(http/https/socks5)，与记录流量的 MITM 代理无关。
	webSearchOn      bool
	webSearchBackend string
	braveKey         string
	tavilyKey        string
	webSearchProxy   string
	// globalProxy is the egress proxy all target traffic routes through
	// (http/https/socks5, optional user:pass). Empty = direct. When traffic
	// capture is on it becomes the MITM's upstream; when capture is off it is
	// injected into agent bash env / WebFetch directly. See ProxyAddr.
	globalProxy string
}

// Settings keys the UI toggles at runtime.
const (
	settingTrafficCapture      = "traffic_capture"
	settingAgentTrafficBinding = "agent_traffic_binding"
	settingWebSearchOn         = "web_search_enabled"
	settingWebSearchBackend    = "web_search_backend"
	settingBraveKey            = "brave_search_api_key"
	settingTavilyKey           = "tavily_search_api_key"
	settingWebSearchProxy      = "web_search_proxy"
	// settingGlobalProxy is the global egress proxy for all target traffic
	// (http/https/socks5). Empty = direct. Distinct from web_search_proxy (which
	// only routes the search backend) and the per-profile LLM proxy.
	settingGlobalProxy     = "global_proxy"
	settingLLMRecord       = "llm_record"
	settingLLMUsageEnabled = "llm_usage_enabled"
	// settingSubagentMax is the per-conversation/task cap on simultaneously
	// running subagents (delegations). 0/unset = unlimited. Read by the Agent
	// tool at dispatch time; the model is told to wait when the cap is hit.
	settingSubagentMax = "subagent_max_parallel"
	// settingToolMaxConcurrency caps simultaneously executing tool calls in one
	// conversation turn (the harness semaphore). 0/unset = built-in default.
	// Read per turn, so a UI change applies without restarting the process.
	settingToolMaxConcurrency = "tool_max_concurrency"
	// 实验功能:noa 模型驱动上下文压缩(norma v0.4.0)。默认关闭——开启后平台接入的四类
	// agent(planner/worker/主 agent/对话)由 noa 接管上下文压缩,取代内置 compaction。
	// 每 run 读一次,切换只影响之后启动的 run。
	settingNoaCompaction = "noa_compaction"
	// defaultWebSearchBackend is used when web search is on but no backend was picked.
	defaultWebSearchBackend = "ddgs"
	// deepSeekWebSearchBackend borrows the active LLM profile instead of its own
	// key, so it only works on an anthropic-format profile pointed at DeepSeek.
	deepSeekWebSearchBackend = "deepseek"
)

// SubagentMax returns the per-conversation/task subagent concurrency cap
// (0 = unlimited).
func (m *Manager) SubagentMax() int {
	v, ok, err := m.pg.GetSetting(settingSubagentMax)
	if err != nil || !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// SetSubagentMax persists the subagent concurrency cap (0 = unlimited).
func (m *Manager) SetSubagentMax(n int) error {
	if n < 0 {
		return fmt.Errorf("subagent_max_parallel 不能为负")
	}
	return m.pg.SetSetting(settingSubagentMax, strconv.Itoa(n))
}

// maxToolConcurrencyLimit bounds the UI value; the fallback itself lives in
// agent.DefaultToolMaxConcurrency so the runtime and the error text cannot drift.
const maxToolConcurrencyLimit = 256

// ToolMaxConcurrency returns the configured parallel tool-call cap.
// 0 = unset, meaning the built-in default applies.
func (m *Manager) ToolMaxConcurrency() int {
	v, ok, err := m.pg.GetSetting(settingToolMaxConcurrency)
	if err != nil || !ok {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n < 0 || n > maxToolConcurrencyLimit {
		return 0
	}
	return n
}

// SetToolMaxConcurrency persists the parallel tool-call cap (0 = built-in default).
func (m *Manager) SetToolMaxConcurrency(n int) error {
	if n < 0 || n > maxToolConcurrencyLimit {
		return fmt.Errorf("tool_max_concurrency 需在 0 到 %d 之间（0 = 默认 %d）", maxToolConcurrencyLimit, agent.DefaultToolMaxConcurrency)
	}
	return m.pg.SetSetting(settingToolMaxConcurrency, strconv.Itoa(n))
}

// Enrich returns the asset auto-completion engine (may be nil if init failed).
func (m *Manager) Enrich() *enrich.Engine { return m.enrich }

// NewManager connects to PostgreSQL and, if proxyAddr is non-empty, starts the
// traffic-recording proxy. PostgreSQL is required (it is the single data source).
func NewManager(dir, proxyAddr string) (*Manager, error) {
	// Resolve the data dir to an ABSOLUTE path up front. Every data path derives
	// from it — notably the MITM CA cert, whose path is injected into worker shells
	// (SSL_CERT_FILE/CURL_CA_BUNDLE) and read by WebFetch. A relative path (the
	// default is "./data" under `go run`) only resolves when the current working
	// directory happens to match, so curl/WebFetch in a different CWD fail to load
	// the CA → TLS to the proxy breaks (curl 000 / EOF). Absolute makes it CWD-proof.
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	dsn, source, err := pgdb.DSN()
	if err != nil {
		return nil, err
	}
	log.Printf("[pg] 数据库配置来源: %s", source)
	// ARTEX_PG_DSN 是与上游 ARTEX 共用的全局变量名，本程序自 3.24 起不再读取
	// 它（见 config.PostgresDSN）。若它还残留在系统环境里，在这里大声说出来，
	// 否则运维会误以为 harness 仍在用它——2026-11-21 的混库正是这样悄悄发生的。
	if v := strings.TrimSpace(os.Getenv("ARTEX_PG_DSN")); v != "" {
		log.Printf("[pg] 警告：已忽略环境变量 ARTEX_PG_DSN（harness 不再读取它），当前实际使用：%s", source)
	}
	pg, err := pgdb.Open(dsn)
	if err != nil {
		return nil, err
	}
	if err := pg.RecoverFindingRetests(); err != nil {
		pg.Close()
		return nil, fmt.Errorf("recover finding retests: %w", err)
	}
	if err := pg.EnsureLLMRecordsTable(); err != nil {
		log.Printf("[llmrec] create table: %v", err)
	}
	if err := pg.EnsureLLMUsageTable(); err != nil {
		log.Printf("[llmusage] create table: %v", err)
	}
	m := &Manager{dir: dir, pg: pg, assets: pg.Assets(), interceptor: intercept.New(pg), trafficAddr: proxyAddr}
	if proxyAddr != "" {
		tr, err := traffic.Open(filepath.Join(dir, "traffic"), proxyAddr)
		if err != nil {
			log.Printf("[traffic] disabled: %v", err)
		} else {
			err = tr.RecoverHostDeleteStages(func(_ int64, taskID int64) (bool, error) {
				if taskID <= 0 {
					return false, errors.New("归档流量暂存日志缺少任务 ID")
				}
				task, taskErr := pg.GetTask(taskID)
				if taskErr != nil {
					return false, taskErr
				}
				// Archived/permanently deleted tasks are hidden from GetTask. A
				// restored task is visible and needs the staged traffic put back.
				return task == nil, nil
			})
			if err != nil {
				_ = tr.Close()
				_ = pg.Close()
				return nil, fmt.Errorf("recover traffic delete staging: %w", err)
			}
		}
		if tr != nil {
			m.traffic.Store(tr)
			go func() {
				log.Printf("[traffic] recording proxy on %s (set HTTP_PROXY=%s + trust _ca CA)", proxyAddr, tr.ProxyAddr())
				if err := tr.Start(); err != nil {
					log.Printf("[traffic] proxy stopped: %v", err)
				}
			}()
		}
	}
	// Asset auto-completion engine (§5): HTTP probes routed through the recording
	// proxy (via m.ProxyAddr, which honors the traffic-capture toggle).
	m.trafficOn = pg.GetBool(settingTrafficCapture, true)
	// LLM 录制开关（默认关）。录制器每次调用时读取此标志。
	m.llmRecOn = pg.GetBool(settingLLMRecord, false)
	m.subagentOpeningMode = "auto"
	if v, ok, _ := pg.GetSetting(settingSubagentOpeningMode); ok && v != "" {
		m.subagentOpeningMode = v
	}
	m.llmUsageOn = pg.GetBool(settingLLMUsageEnabled, true)
	// Load persisted web-search config (default: off, ddgs).
	m.webSearchOn = pg.GetBool(settingWebSearchOn, false)
	if v, ok, _ := pg.GetSetting(settingWebSearchBackend); ok && v != "" {
		m.webSearchBackend = v
	} else {
		m.webSearchBackend = defaultWebSearchBackend
	}
	if v, ok, _ := pg.GetSetting(settingBraveKey); ok {
		m.braveKey = v
	}
	if v, ok, _ := pg.GetSetting(settingTavilyKey); ok {
		m.tavilyKey = v
	}
	if v, ok, _ := pg.GetSetting(settingWebSearchProxy); ok {
		m.webSearchProxy = v
	}
	// Global egress proxy (default: direct). When capture is on, feed it to the
	// MITM as its upstream so recorded traffic exits through it; when capture is
	// off, ProxyAddr hands it to agents directly (bash env / WebFetch).
	if v, ok, _ := pg.GetSetting(settingGlobalProxy); ok {
		m.globalProxy = strings.TrimSpace(v)
	}
	if tr := m.traffic.Load(); tr != nil {
		if err := tr.SetUpstreamProxy(m.globalProxy); err != nil {
			log.Printf("[proxy] 全局代理 %q 无效，已忽略: %v", m.globalProxy, err)
		}
	}
	m.enrich = enrich.New(m.assets, m.ProxyAddr, 4)
	// Reconcile the seeded browser MCP with the persisted capture state, so a
	// restart with capture already on keeps Playwright routed through the proxy.
	m.syncBrowserMCPProxy()
	return m, nil
}

// TrafficEnabled reports whether traffic capture is on (default ON: evidence
// binding is the point of the verification gate; a fresh install that silently
// records nothing forces every finding into the text-only candidate path — ADR-0009).
// When off, no proxy/traffic tools/prompt are injected into agents.
func (m *Manager) TrafficEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.trafficOn
}

// SetTrafficEnabled persists and applies the traffic-capture toggle. Callers must
// rebuild the agents (applyLLM) afterwards so the new proxy/tools/prompt take hold.
func (m *Manager) SetTrafficEnabled(on bool) error {
	if err := m.pg.SetBool(settingTrafficCapture, on); err != nil {
		return err
	}
	m.mu.Lock()
	m.trafficOn = on
	m.mu.Unlock()
	// Inject (on) or strip (off) the recording proxy + CA on the browser MCP so
	// Playwright routes through the MITM. Must run after the flag flip above, since
	// ProxyAddr/ProxyCACert honor it. putSettings rebuilds agents next (applyLLM),
	// which re-spawns the MCP with the new args/env.
	m.syncBrowserMCPProxy()
	return nil
}

// LLMRecordEnabled reports whether LLM request/response recording is on
// (默认关；settings.llm_record). The recorder consults this per call, so the
// toggle takes effect immediately without rebuilding agents.
func (m *Manager) LLMRecordEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.llmRecOn
}

const settingSubagentOpeningMode = "subagent_opening_mode"

// SubagentOpeningMode returns the opening-dispatch policy: "auto" (default,
// model decides by rubric), "confirm" (first-turn popup), or "off" (no
// proactive dispatch — the Agent tool is withheld).
func (m *Manager) SubagentOpeningMode() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	switch m.subagentOpeningMode {
	case "confirm", "off":
		return m.subagentOpeningMode
	}
	return "auto"
}

// SetSubagentOpeningMode persists the opening-dispatch policy.
func (m *Manager) SetSubagentOpeningMode(mode string) error {
	switch mode {
	case "auto", "confirm", "off":
	default:
		return fmt.Errorf("subagent_opening_mode 只能是 auto、confirm 或 off")
	}
	if err := m.pg.SetSetting(settingSubagentOpeningMode, mode); err != nil {
		return err
	}
	m.mu.Lock()
	m.subagentOpeningMode = mode
	m.mu.Unlock()
	return nil
}

// LLMUsageEnabled reports whether the lightweight usage ledger is recording
// (default on; settings.llm_usage_enabled). The recorder consults this per
// call, so pausing takes effect immediately without rebuilding agents.
func (m *Manager) LLMUsageEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.llmUsageOn
}

// SetLLMUsageEnabled persists and applies the usage-ledger toggle.
func (m *Manager) SetLLMUsageEnabled(on bool) error {
	if err := m.pg.SetBool(settingLLMUsageEnabled, on); err != nil {
		return err
	}
	m.mu.Lock()
	m.llmUsageOn = on
	m.mu.Unlock()
	return nil
}

// SetLLMRecordEnabled persists and applies the LLM-record toggle. Effective at
// once — no applyLLM needed, since the recorder reads the flag on every call.
func (m *Manager) SetLLMRecordEnabled(on bool) error {
	if err := m.pg.SetBool(settingLLMRecord, on); err != nil {
		return err
	}
	m.mu.Lock()
	m.llmRecOn = on
	m.mu.Unlock()
	return nil
}

// NoaCompactionEnabled reports whether the experimental noa context-compression
// mechanism is on (默认关；settings.noa_compaction). Read per agent run via the
// injected resolver, so a toggle takes effect on the next run without rebuild.
func (m *Manager) NoaCompactionEnabled() bool {
	return m.pg.GetBool(settingNoaCompaction, false)
}

// SetNoaCompaction persists the noa toggle. Effective on the next agent run —
// the resolver reads it per run, so no rebuild is needed.
func (m *Manager) SetNoaCompaction(on bool) error {
	return m.pg.SetBool(settingNoaCompaction, on)
}

// WebSearch returns the current web-search config: whether it is enabled, the
// backend ("ddgs" | "brave-free" | "tavily"), the Brave API key, the Tavily API
// key (each empty unless set), and the dedicated egress proxy (empty = direct).
func (m *Manager) WebSearch() (on bool, backend, braveKey, tavilyKey, proxy string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	backend = m.webSearchBackend
	if backend == "" {
		backend = defaultWebSearchBackend
	}
	return m.webSearchOn, backend, m.braveKey, m.tavilyKey, m.webSearchProxy
}

// WebSearchOpts returns the config as the agent-package struct the server pushes
// into each agent. Disabled when off, or when a keyed backend is selected without
// its key (so a half-configured backend never silently drops the tool at session build).
func (m *Manager) WebSearchOpts() agent.WebSearchOpts {
	on, backend, braveKey, tavilyKey, proxy := m.WebSearch()
	if on && backend == "brave-free" && strings.TrimSpace(braveKey) == "" {
		on = false
	}
	if on && backend == "tavily" && strings.TrimSpace(tavilyKey) == "" {
		on = false
	}
	if strings.TrimSpace(proxy) == "" {
		// Same egress fallback as LLM calls: a search without its own proxy must
		// not expose the host's real IP when a global proxy is configured.
		proxy = m.GlobalProxy()
	}
	o := agent.WebSearchOpts{Enabled: on, Backend: backend, BraveKey: braveKey, TavilyKey: tavilyKey, Proxy: proxy}
	if backend == deepSeekWebSearchBackend {
		o.DeepSeekBaseURL, o.DeepSeekAPIKey, o.DeepSeekModel = m.deepSeekSearchCreds()
	}
	return o
}

// deepSeekSearchCreds resolves the credentials the "deepseek" search backend
// borrows from the active LLM profile (it has no key of its own). Whether that
// profile can actually drive server-side search — DeepSeek exposes it only on
// the Anthropic-format endpoint — is deliberately NOT validated here: the UI
// states the requirement and the user decides. A profile that can't serve it
// simply fails at search time (or at the settings page's 测试 button), which is
// the same feedback every other backend gives for a bad key.
func (m *Manager) deepSeekSearchCreds() (baseURL, apiKey, model string) {
	p, err := m.pg.ActiveProfile()
	if err != nil || p == nil {
		return "", "", ""
	}
	return p.BaseURL, p.APIKey, p.Model
}

// SetWebSearch persists and applies the web-search settings. braveKey, tavilyKey, and
// proxy are each left untouched when nil (so toggling the switch doesn't wipe a saved
// key/proxy; pass a pointer to "" to clear). Callers must rebuild agents (applyLLM)
// afterwards so the settings take effect.
func (m *Manager) SetWebSearch(on bool, backend string, braveKey, tavilyKey, proxy *string) error {
	backend = strings.TrimSpace(backend)
	if backend == "" {
		backend = defaultWebSearchBackend
	}
	if err := m.pg.SetBool(settingWebSearchOn, on); err != nil {
		return err
	}
	if err := m.pg.SetSetting(settingWebSearchBackend, backend); err != nil {
		return err
	}
	m.mu.Lock()
	m.webSearchOn = on
	m.webSearchBackend = backend
	m.mu.Unlock()
	if braveKey != nil {
		if err := m.pg.SetSetting(settingBraveKey, *braveKey); err != nil {
			return err
		}
		m.mu.Lock()
		m.braveKey = *braveKey
		m.mu.Unlock()
	}
	if tavilyKey != nil {
		if err := m.pg.SetSetting(settingTavilyKey, *tavilyKey); err != nil {
			return err
		}
		m.mu.Lock()
		m.tavilyKey = *tavilyKey
		m.mu.Unlock()
	}
	if proxy != nil {
		p := strings.TrimSpace(*proxy)
		if err := m.pg.SetSetting(settingWebSearchProxy, p); err != nil {
			return err
		}
		m.mu.Lock()
		m.webSearchProxy = p
		m.mu.Unlock()
	}
	return nil
}

// browserMCPName is the seeded Playwright MCP whose proxy args + CA env are kept
// in sync with the traffic-capture toggle.
const browserMCPName = "browser"

// syncBrowserMCPProxy reconciles the seeded browser MCP's proxy args + CA env with
// the current traffic-capture state: capture on → route Playwright through the
// recording proxy (--proxy-server) and trust its MITM CA (NODE_EXTRA_CA_CERTS);
// capture off → strip both. Idempotent, and a no-op if the user deleted/renamed the
// MCP. Must be called WITHOUT m.mu held (ProxyAddr/ProxyCACert take the lock).
func (m *Manager) syncBrowserMCPProxy() {
	servers, err := m.pg.ListMCP()
	if err != nil {
		log.Printf("[mcp] browser 代理同步: 读取 MCP 列表失败: %v", err)
		return
	}
	var srv *pgdb.MCPServer
	for _, s := range servers {
		if s.Name == browserMCPName {
			srv = s
			break
		}
	}
	if srv == nil {
		return // user removed/renamed it — leave it alone
	}

	proxy := m.ProxyAddr()  // "" when capture off
	cert := m.ProxyCACert() // "" when capture off

	args := stripProxyArgs(decodeStrSlice(srv.Args))
	env := decodeStrMap(srv.Env)
	delete(env, "NODE_EXTRA_CA_CERTS")
	if proxy != "" {
		args = append(args, "--proxy-server", proxy)
		if cert != "" {
			env["NODE_EXTRA_CA_CERTS"] = cert
		}
	}
	srv.Args = encodeJSON(args)
	srv.Env = encodeJSON(env)
	if _, err := m.pg.SaveMCP(srv); err != nil {
		log.Printf("[mcp] browser 代理同步失败: %v", err)
		return
	}
	if proxy != "" {
		log.Printf("[mcp] browser MCP 已挂捕获代理 %s (CA %s)", proxy, cert)
	} else {
		log.Printf("[mcp] browser MCP 已移除捕获代理配置")
	}
}

// stripProxyArgs removes any --proxy-server/--proxy-bypass flags (both "--flag val"
// and "--flag=val" forms) so they can be re-added cleanly from current state,
// without mutating the input slice.
func stripProxyArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--proxy-server" || a == "--proxy-bypass" {
			i++ // skip the following value too
			continue
		}
		if strings.HasPrefix(a, "--proxy-server=") || strings.HasPrefix(a, "--proxy-bypass=") {
			continue
		}
		out = append(out, a)
	}
	return out
}

func decodeStrSlice(raw json.RawMessage) []string {
	var out []string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func decodeStrMap(raw json.RawMessage) map[string]string {
	out := map[string]string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	return out
}

func encodeJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	return b
}

// HostTools are runtime host-provided tools added to EVERY agent's base list (via
// ToolAugment); the tools table then filters them per-agent binding. Currently the
// traffic tools, gated by the global capture switch: empty when capture is off, so
// no agent gets traffic_search/traffic_get regardless of binding.
func (m *Manager) HostTools() []actool.CoreTool {
	tr := m.traffic.Load()
	if tr == nil || !m.TrafficEnabled() {
		return nil
	}
	return tr.Tools()
}

func (m *Manager) Assets() *pgdb.AssetStore  { return m.assets }
func (m *Manager) PG() *pgdb.DB              { return m.pg }
func (m *Manager) Traffic() *traffic.Traffic { return m.traffic.Load() }

// ProxyAddr returns the egress proxy address agents route target traffic through:
//   - capture ON  → the recording MITM proxy (which itself exits via the global
//     proxy when one is set); agents also get its CA (see ProxyCACert).
//   - capture OFF → the global egress proxy directly (empty CA — real target
//     certs), or "" when no global proxy is set (direct, no recording).
//
// So the global proxy takes effect in both modes: at the MITM's upstream when
// capturing, in the agent's own bash env / WebFetch when not.
func (m *Manager) ProxyAddr() string {
	if tr := m.traffic.Load(); tr != nil && m.TrafficEnabled() {
		return tr.ProxyAddr()
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.globalProxy
}

// ProxyCACert returns the CA cert path agents must trust to verify HTTPS through
// the egress proxy. Non-empty ONLY when traffic capture is on (the MITM re-signs
// certs): the global proxy used directly (capture off) is a plain forwarder that
// preserves real target certs, so no custom CA is needed there. Its emptiness is
// also the worker's "recording off" signal (see workerSystem).
func (m *Manager) ProxyCACert() string {
	tr := m.traffic.Load()
	if tr == nil || !m.TrafficEnabled() {
		return ""
	}
	return tr.CACertPath()
}

// GlobalProxy returns the configured global egress proxy URL (empty = direct).
func (m *Manager) GlobalProxy() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.globalProxy
}

// SetGlobalProxy validates, persists and applies the global egress proxy
// (http/https/socks5, optional user:pass; empty = direct). It updates the MITM's
// upstream immediately; callers must rebuild agents (applyLLM) afterwards so the
// capture-off path (bash env / WebFetch) picks up the change too.
func (m *Manager) SetGlobalProxy(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw != "" {
		if _, err := traffic.ValidateProxyURL(raw); err != nil {
			return err
		}
	}
	if err := m.pg.SetSetting(settingGlobalProxy, raw); err != nil {
		return err
	}
	m.mu.Lock()
	m.globalProxy = raw
	m.mu.Unlock()
	if tr := m.traffic.Load(); tr != nil {
		if err := tr.SetUpstreamProxy(raw); err != nil {
			return err
		}
	}
	// Keep the browser MCP's egress in sync with the new global proxy too.
	m.syncBrowserMCPProxy()
	return nil
}

func (m *Manager) Close() error {
	if tr := m.traffic.Swap(nil); tr != nil {
		_ = tr.Close()
	}
	return m.pg.Close()
}

// PauseTraffic stops the embedded recording proxy and closes its SQLite index so
// a filesystem operation under <data>/traffic can release the Windows handles.
// The returned resume func recreates and restarts the recorder; callers must
// invoke it after the operation. No-op when capture is disabled. A failure to
// pause or resume is returned/logged rather than silently leaving capture off.
func (m *Manager) PauseTraffic() (func() error, error) {
	m.trafficMu.Lock()
	defer m.trafficMu.Unlock()
	if m.trafficAddr == "" {
		return func() error { return nil }, nil
	}
	tr := m.traffic.Swap(nil)
	if tr == nil {
		return func() error { return nil }, nil
	}
	if err := tr.Close(); err != nil {
		// Keep capture alive if the pause itself failed.
		if rerr := m.startTrafficLocked(); rerr != nil {
			log.Printf("[traffic] 暂停失败后无法恢复录制: %v", rerr)
		}
		return nil, err
	}
	log.Printf("[traffic] 录制已暂停（存储删除）")
	return func() error {
		m.trafficMu.Lock()
		defer m.trafficMu.Unlock()
		if err := m.startTrafficLocked(); err != nil {
			log.Printf("[traffic] 录制恢复失败: %v", err)
			return err
		}
		log.Printf("[traffic] 录制已恢复")
		return nil
	}, nil
}

// startTrafficLocked recreates the recorder on the configured address. Caller
// holds trafficMu. It reuses the persisted global egress proxy.
func (m *Manager) startTrafficLocked() error {
	if m.traffic.Load() != nil {
		return nil // already running (double resume)
	}
	tr, err := traffic.Open(filepath.Join(m.dir, "traffic"), m.trafficAddr)
	if err != nil {
		return err
	}
	if err := tr.SetUpstreamProxy(m.GlobalProxy()); err != nil {
		_ = tr.Close()
		return err
	}
	m.traffic.Store(tr)
	go func() {
		log.Printf("[traffic] recording proxy on %s (set HTTP_PROXY=%s + trust _ca CA)", m.trafficAddr, tr.ProxyAddr())
		if err := tr.Start(); err != nil {
			log.Printf("[traffic] proxy stopped: %v", err)
		}
	}()
	return nil
}

// isTerminalStatus reports whether a task status is terminal (done/failed/timeout).
// Package-local shim over db.IsTerminal so all server files share one definition.
func isTerminalStatus(status string) bool { return pgdb.IsTerminal(status) }

// unixOrZero returns t's unix seconds, or 0 when the time is nil.
func unixOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.Unix()
}

func unixNanoOrZero(t *time.Time) int64 {
	if t == nil {
		return 0
	}
	return t.UnixNano()
}

// DeleteCompanyWithAssets deletes a company (and optionally its assets).
// There are no live task handles to mirror onto anymore (ADR-0007); the DB
// delete is the whole operation.
func (m *Manager) DeleteCompanyWithAssets(id int64, deleteAssets bool) (int64, error) {
	return m.pg.Companies().DeleteCompanyWithAssets(id, deleteAssets)
}
