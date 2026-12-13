package agent

// 本文件收纳从旧 planner/worker 执行核（已移除，见 ADR-0006）中抽出的共享辅助：
// 砍双轨时这些函数被 HARNESS/Chat 运行时继续使用（defaultToolsExcept、
// truncOutput、bashEnv、ensureRunDir、cmdOutDir、artifactSpec、WebSearchOpts），
// 删除旧核前必须先迁出，否则 harness.go/chat.go/runopts.go 一并断裂。

import (
	"os"
	"path/filepath"
	"strconv"

	"github.com/Autumn-27/artex/harness/sandbox"
	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

// WebSearchOpts is the web-search backend selection the server pushes into each
// agent (chat/harness). Enabled=false leaves the web_search tool off.
// Backend is "ddgs" (no key), "brave-free" (BraveKey required), "tavily"
// (TavilyKey required), or "deepseek" (DeepSeek* required, filled from the
// active LLM profile). It maps directly onto agentcore.Options.
// Proxy is a dedicated egress proxy for the search request (http/https/socks5),
// independent of the traffic-recording MITM proxy — set it when the search endpoint
// is only reachable via a VPN/SOCKS proxy. Empty = direct.
//
// 注意 deepseek 后端与其它三个的性质不同：DeepSeek 没有可直接调用的搜索接口，
// 搜索只存在于其 Anthropic 兼容 messages 接口内部(web_search_20250305 server
// tool)，因此每次搜索会消耗一次模型调用，且搜索请求由 DeepSeek 服务端发出——
// 不经过本机 Proxy，也不会进流量留痕。
type WebSearchOpts struct {
	Enabled   bool
	Backend   string
	BraveKey  string
	TavilyKey string
	Proxy     string
	// DeepSeek* 来自当前激活的 LLM 配置(仅 anthropic 格式的 DeepSeek 官方端点)，
	// 不单独配置，随 LLM 配置切换而变。
	DeepSeekBaseURL string
	DeepSeekAPIKey  string
	DeepSeekModel   string
}

// TriggerEvent describes what caused a task wake-up. Historically the planner
// consumed these (renderTriggers); ADR-0006 removed the planner, but the Task
// trigger queue (server/manager.go Notify*) is still written by orchestration
// hint/findings paths and task control, so the event type stays as the shared
// vocabulary. Kinds: "done" | "finding" | "goal" | "goal_deleted" |
// "goal_edited" | "cancelled" | "hint".
type TriggerEvent struct {
	Kind     string
	IntentID int64
	Detail   string
	Summary  string   // Kind=="cancelled" 专用：删除前捕获的意图摘要（真删除后节点已不存在，无法再查）
	Goals    []string // Kind=="goal" 专用：本次 set_goals 新增的目标文本（1 条或多条）
	OldGoal  string   // Kind=="goal_edited" 专用：修改前的目标文本
	NewGoal  string   // Kind=="goal_edited" 专用：修改后的目标文本
	Hints    []string // Kind=="hint" 专用：本次 add_hint 新增的提示文本（1 条或多条）
}

// defaultToolsExcept returns actool.DefaultTools() minus the named tools (by
// CoreTool.Name()). Used to trim SDK default tools an agent shouldn't have.
func defaultToolsExcept(exclude ...string) []actool.CoreTool {
	drop := make(map[string]bool, len(exclude))
	for _, n := range exclude {
		drop[n] = true
	}
	all := actool.DefaultTools()
	out := make([]actool.CoreTool, 0, len(all))
	for _, t := range all {
		if !drop[t.Name()] {
			out = append(out, t)
		}
	}
	return out
}

// proxyEnv builds the Bash-subprocess env that routes child-command HTTP through
// the egress proxy (the recording MITM when capture is on, or the global proxy
// directly when it is off) and, only when a MITM CA is present, makes the common
// toolchain trust it — so tools need no manual -x/--proxy/-k. Each ecosystem reads
// a different CA var (verified empirically): SSL_CERT_FILE→curl/urllib/Go/openssl,
// REQUESTS_CA_BUNDLE→python requests (it ignores SSL_CERT_FILE), CURL_CA_BUNDLE→curl,
// GIT_SSL_CAINFO→git, NODE_EXTRA_CA_CERTS→node; NODE_USE_ENV_PROXY makes Node 24+
// honor the proxy vars. ALL_PROXY is set too so a socks5 egress proxy (which curl
// only reads from ALL_PROXY, not HTTP(S)_PROXY) works in the capture-off path.
// Empty proxyAddr → nil (direct, unchanged env).
func proxyEnv(proxyAddr, caCert string) []string {
	if proxyAddr == "" {
		return nil
	}
	env := []string{
		"HTTP_PROXY=" + proxyAddr, "HTTPS_PROXY=" + proxyAddr,
		"http_proxy=" + proxyAddr, "https_proxy=" + proxyAddr,
		"ALL_PROXY=" + proxyAddr, "all_proxy=" + proxyAddr, // socks5 egress: curl reads only this
		"NODE_USE_ENV_PROXY=1", // Node 24+: honor HTTP(S)_PROXY in built-in fetch/http
	}
	if caCert != "" {
		// caCert is non-empty ONLY when the recording MITM is on
		// (Manager.ProxyCACert) — so this branch is exactly "capture on".
		env = append(env,
			"SSL_CERT_FILE="+caCert,
			"CURL_CA_BUNDLE="+caCert,
			"REQUESTS_CA_BUNDLE="+caCert,
			"GIT_SSL_CAINFO="+caCert,
			"NODE_EXTRA_CA_CERTS="+caCert,
			// Capture on: never let a stale NO_PROXY bypass the recording
			// proxy. The server process inherits no_proxy=127.0.0.1 from
			// the host, and curl/Python honor it — loopback targets then
			// dial direct and leave zero records (real-task #1). Empty
			// means "proxy everything"; appended last, it overrides the
			// inherited value (os/exec keeps the last duplicate key).
			"NO_PROXY=", "no_proxy=",
		)
	}
	return env
}

// bashEnv builds the environment for Bash subprocesses: the proxy routing
// from proxyEnv plus empty overrides for every sensitive key in the
// process environment (sandbox.EnvScrubOverrides), so child commands
// never inherit the server's LLM keys, tokens or DSNs. Applied on top
// of os.Environ() by the SDK (withEnv), so the overrides win.
func bashEnv(proxyAddr, caCert string) []string {
	return append(proxyEnv(proxyAddr, caCert), sandbox.EnvScrubOverrides()...)
}

// artifactSpec is the code-owned, non-editable tail appended to pentest
// agents' prompts — intermediate artifacts must land in the shared work
// dir, never /tmp. Guaranteed present regardless of how the DB body is edited.
func artifactSpec(dir string) string {
	return "\n\n**中间产物输出规约**：脚本、payload、抓到的响应体、临时数据等一切中间产物，**一律写到本任务工作目录 " + dir + "**（相对路径即写在这里，也可用该绝对路径）——**不要写 /tmp、不要用其它绝对路径**。"
}

// ensureRunDir builds and creates an agent's working directory under base:
// <base>/tasks/<taskID>. The "tasks/" segment groups per-task dirs
// symmetrically with the chat agent's "sessions/<sessionID>". Best-effort
// mkdir — on failure, writes fail the same way an unwritable CWD would.
func ensureRunDir(base string, taskID, intentID int64) string {
	dir := filepath.Join(base, "tasks", strconv.FormatInt(taskID, 10))
	if intentID > 0 {
		dir = filepath.Join(dir, "i"+strconv.FormatInt(intentID, 10))
	}
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

// cmdOutDir is the SDK large-tool-output spill dir under an agent's run dir.
func cmdOutDir(dir string) string { return filepath.Join(dir, "cmd-output") }

// truncOutput caps a text blob (worker output / subagent result / prompt) for
// summaries and trigger context; full text stays in the tool-call record.
func truncOutput(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + " …（已截断，全文见工具调用记录）"
}
