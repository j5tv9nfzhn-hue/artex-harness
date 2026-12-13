package agent

import (
	"context"
	"os"
	"path/filepath"
	"sync"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/guard"
	"github.com/Autumn-27/artex/intercept"
	"github.com/j5tv9nfzhn-hue/norma/agentcore"
	"github.com/j5tv9nfzhn-hue/norma/harness"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/permission"
	actool "github.com/j5tv9nfzhn-hue/norma/tool"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

// ChatAgent is the generic, task-independent conversational runner behind the chat
// page. It generalizes MainAgent.Chat: any agent (built-in OR a custom one, by
// key) can be chatted with, multi-turn history resumed from the transcript. It is
// a PURE ASSISTANT — base tools are the SDK DefaultTools (Bash/Read/Write/Edit/
// LS/Glob/Grep) plus whatever skills/MCP the key is made visible; NO pentest
// graph/task context is injected (that stays exclusive to MainAgent).
type ChatAgent struct {
	prov           llm.Provider
	model          string
	workDir        string
	tx             *transcript.Store
	window         int
	proxyAddr      string
	proxyCACert    string
	webSearch      WebSearchOpts
	guard          *guard.Guard // optional; nil disables intercept hooks for chat
	nonStreamingFn func() bool  // resolver: use non-streaming (Complete) path? (nil = streaming)
	noaEnabledFn   func() bool  // resolver: use experimental noa compaction? (nil = off)
	maxTokensFn    func() int   // resolver: per-reply output cap (nil/0 = send no cap)
	maxConcFn      func() int   // resolver: parallel tool-call cap (nil/0 = built-in default)
	// delegationNotify hands a background subagent's completion block to the
	// conversation; true = accepted (queued/started) and safe to drain. nil = the
	// Agent tool is not exposed at all (tests, or a runtime without a host).
	delegationNotify func(key, text string) bool
	// findingReporter writes a standalone finding for this conversation. nil =
	// report_finding is not exposed.
	findingReporter func(context.Context, db.RecordFindingInput) (int64, error)
	// findingLister lists this conversation's standalone findings for the
	// conversation-surface list_findings tool. nil = tool not offered.
	findingLister func(context.Context, int64) ([]*db.DBFinding, error)
	// maxSubagents caps simultaneously running delegations (nil/0 = unlimited).
	maxSubagents func() int
	// skillCaps reports whether traffic capture / browser tools are available
	// this run. Read per turn only when the turn actually carries the Skill tool;
	// nil = both report unavailable (conservative:技能正文里引用工具时按缺省写).
	skillCaps func() (traffic, browser bool)
	// pendingNotes, when non-nil, is polled by the SDK loop at every tool-turn
	// boundary of this turn. It returns completion blocks that arrived since the
	// last poll (host-owned drain-once queue), so a parent that is still working
	// reacts to a finished background subagent immediately instead of only after
	// its own turn ends. Wired by the server to the conversation note queue.
	pendingNotes func(sessionID string) []string
	// runState tracks per-session live tool activity and recently touched files
	// (see runstate.go): it lets the server degrade an explicit interrupt when a
	// running tool is not cancel-safe, and lets compaction re-inject the
	// working set after a real summary (see workingset.go).
	runStateMu sync.Mutex
	runState   map[string]*convRunState
}

// SetMaxSubagents wires the per-conversation subagent concurrency cap.
func (c *ChatAgent) SetMaxSubagents(fn func() int) { c.maxSubagents = fn }

// SetSkillCaps wires the per-turn skill-routing capability facts.
func (c *ChatAgent) SetSkillCaps(fn func() (traffic, browser bool)) { c.skillCaps = fn }

// SetPendingNotes wires the in-turn notification source. The function is keyed by
// the session id (the conversation key) because one ChatAgent serves many
// conversations. nil = no in-turn injection (notifications still arrive as the
// next turn after the current one rests).
func (c *ChatAgent) SetPendingNotes(fn func(sessionID string) []string) { c.pendingNotes = fn }

// SetFindingReporter enables the conversation report_finding tool.
func (c *ChatAgent) SetFindingReporter(fn func(context.Context, db.RecordFindingInput) (int64, error)) {
	c.findingReporter = fn
}

// SetFindingLister wires the conversation-surface list_findings backing query.
func (c *ChatAgent) SetFindingLister(fn func(context.Context, int64) ([]*db.DBFinding, error)) {
	c.findingLister = fn
}

// SetDelegationNotifier enables the conversation Agent tool and wires its
// background completion hand-off. Safe to call once per cached ChatAgent.
func (c *ChatAgent) SetDelegationNotifier(fn func(key, text string) bool) {
	c.delegationNotify = fn
}

func NewChatAgent(prov llm.Provider, model, workDir string, tx *transcript.Store, window int) *ChatAgent {
	return &ChatAgent{prov: prov, model: model, workDir: workDir, tx: tx, window: window}
}

// SetNonStreaming wires a resolver deciding whether chat runs use the
// non-streaming model path (true = non-streaming). nil/unset = streaming.
func (c *ChatAgent) SetNonStreaming(fn func() bool) { c.nonStreamingFn = fn }

func (c *ChatAgent) nonStreaming() bool { return c.nonStreamingFn != nil && c.nonStreamingFn() }

// SetNoaEnabled wires a resolver deciding whether chat runs use the experimental
// noa context-compression mechanism. nil/unset = off (built-in compaction). Read
// per run so the settings toggle takes effect without rebuilding the agent.
func (c *ChatAgent) SetNoaEnabled(fn func() bool) { c.noaEnabledFn = fn }

// DefaultToolMaxConcurrency is the parallel tool-call ceiling used when the
// operator has not configured one.
const DefaultToolMaxConcurrency = 25

// SetMaxConcurrency wires the resolver for the parallel tool-call ceiling.
// nil/unset or ≤0 keeps the built-in default; the setting is read per turn so
// a UI change applies to the next turn without rebuilding the agent.
func (c *ChatAgent) SetMaxConcurrency(fn func() int) { c.maxConcFn = fn }

func (c *ChatAgent) maxConcurrency() int {
	if c.maxConcFn != nil {
		if n := c.maxConcFn(); n > 0 {
			return n
		}
	}
	return DefaultToolMaxConcurrency
}

// SetMaxTokens wires a resolver for the per-reply output cap. nil/unset or 0 =
// send no cap and let the endpoint decide. Read per run, like nonStreaming.
func (c *ChatAgent) SetMaxTokens(fn func() int) { c.maxTokensFn = fn }

func (c *ChatAgent) maxTokens() int {
	if c.maxTokensFn == nil {
		return 0
	}
	return c.maxTokensFn()
}

// SetProxy points the chat agent's WebFetch/Bash at the recording proxy plus the
// CA cert it trusts (empty addr = direct). Kept for parity with the other agents.
func (c *ChatAgent) SetProxy(addr, caCert string) { c.proxyAddr, c.proxyCACert = addr, caCert }

// SetWebSearch selects the web_search backend for the chat agent (off by default).
func (c *ChatAgent) SetWebSearch(o WebSearchOpts) { c.webSearch = o }

// SetGuard attaches a guard (with user-configured intercept rules) to this chat
// agent. Must be called before Chat; safe to call multiple times.
func (c *ChatAgent) SetGuard(g *guard.Guard) { c.guard = g }

// chatWorkDirSpec returns a working-directory notice appended to every chat
// agent's system prompt. Mirrors artifactSpec but without pentest-specific
// wording ("payload", "抓响应体") that would be odd in a general assistant.
func chatWorkDirSpec(workDir string) string {
	return "\n\n**文件输出规约**：需要写文件时，一律写到工作目录 " + workDir + "（这是默认 CWD，相对路径即落在这里，也可用该绝对路径）——不要写 /tmp 或其他绝对路径。"
}

// chatSystem renders the DB-managed prompt body for agentKey. Built-in
// pentest-capable conversation agents keep the ARTEX authorized-pentest role even
// when the DB has no row; custom agents have no per-key in-code default, so
// DefaultAssistantPrompt remains their render fallback.
func chatSystem(agentKey, dataDir, workDir string) string {
	return renderSystem(agentKey, conversationDefaultPrompt(agentKey), chatVars{DataDir: dataDir, Now: nowStr()}) + chatWorkDirSpec(workDir)
}

// conversationDefaultPrompt returns the in-code fallback when agent_prompts has no
// row for agentKey. harness is the console's default new-conversation agent and
// must not degrade to a generic assistant: falling through to DefaultAssistantPrompt
// dropped the "授权渗透测试" role and produced soft refusals on authorized work
// (2026-12-11). The DB template still takes precedence via renderSystem.
func conversationDefaultPrompt(agentKey string) string {
	switch agentKey {
	case "harness":
		return harnessDefaultTmpl
	case "pentest":
		return pentestDefaultTmpl
	default:
		return DefaultAssistantPrompt
	}
}

// chatVars carries the runtime variables a custom agent's prompt may reference.
// DataDir (server data root) + Now (server wall-clock, refreshed each turn) are the
// universal ones; any other {{.X}} fails to render and falls back to
// DefaultAssistantPrompt.
type chatVars struct{ DataDir, Now string }

// Chat runs ONE turn of a conversation with the agent identified by agentKey,
// resuming prior history keyed by sessionID. maxTurns is the optional step guard
// (0 = unlimited; agents.max_turns defaults to 0). There is deliberately NO
// wall-clock budget: a turn runs until the model finishes, the operator stops it,
// or the process shuts down — a timer must never interrupt an in-flight tool
// ("tool execution interrupted"). webSearch gates network search for THIS agent
// (the global backend/key still come from the chat agent's config, but each agent
// decides on/off). emit receives each execution step (thinking / tool_use /
// tool_result / text / result), tagged with the agent key as the worker lane.
// modelRunConfig is the runner's contribution to the shared model/runtime
// defaults. Extracted so the parity test can assert both conversational runners
// produce the SAME options for the same inputs (the drift that docs/01 §3 ②
// describes can no longer happen silently).
func (c *ChatAgent) modelRunConfig(webSearchOn bool) ModelRunConfig {
	ws := c.webSearch
	if !webSearchOn {
		ws.Enabled = false
	}
	return ModelRunConfig{
		ProxyAddr:     c.proxyAddr,
		ProxyCACert:   c.proxyCACert,
		WebSearch:     ws,
		ContextWindow: c.window,
		NonStreaming:  c.nonStreaming(),
		MaxTokens:     c.maxTokens(),
	}
}

func (c *ChatAgent) Chat(ctx context.Context, agentKey, sessionID, message string, maxTurns int, webSearch bool, emit func(db.Activity)) (string, error) {
	return c.ChatStream(ctx, agentKey, sessionID, message, maxTurns, webSearch, emit, nil)
}

// ChatStream is Chat plus an optional partial-text preview callback (see
// captureRunStream). The preview is not persisted; the transcript still records
// the finished message once.
// conversationExcludedTools are the exploration-graph (双图) tools that must
// never reach a conversational agent: conversations have no task/exploration
// graph (standalone findings and the asset store are theirs), so these reads
// can only return empty/wrong content and their writes have no graph to land
// in. Enforced at the ChatStream boundary regardless of tools-table bindings
// (a stale DB binding can otherwise inject them via AugmentTools).
var conversationExcludedTools = map[string]bool{
	"graph_overview":  true,
	"list_facts":      true,
	"node_detail":     true,
	"expand_digest":   true,
	"add_hint":        true,
	"set_goals":       true,
	"set_constraints": true,
	"record_fact":     true,
	// list_findings 的域版依赖探索存储（对话恒报错→模型反复试错）：过滤后由
	// conversationListFindingsTool 补对话面版本。add_task_scope 需要任务行。
	"list_findings":  true,
	"add_task_scope": true,
	// 自证「仅任务上下文有」：读 tasks/覆盖度，对话调用只会拿到空结果。
	"list_untested_assets": true,
}

// ConversationExcludedToolNames 返回排除名单的工具名，供 DB 侧迁移解绑
// harness/pentest 上的死绑定（配置层与运行时层同源，防止两处漂移）。
func ConversationExcludedToolNames() []string {
	out := make([]string, 0, len(conversationExcludedTools))
	for name := range conversationExcludedTools {
		out = append(out, name)
	}
	return out
}

func filterConversationTools(tools []actool.CoreTool) []actool.CoreTool {
	out := tools[:0:0]
	for _, t := range tools {
		if !conversationExcludedTools[t.Name()] {
			out = append(out, t)
		}
	}
	return out
}

func (c *ChatAgent) ChatStream(ctx context.Context, agentKey, sessionID, message string, maxTurns int, webSearch bool, emit func(db.Activity), onDelta func(kind, text string)) (string, error) {
	return c.ChatStreamPreview(ctx, agentKey, sessionID, message, maxTurns, webSearch, emit, legacyStreamPreview(onDelta))
}

// ChatStreamPreview is ChatStream with stable item identities and versioned clears.
// The legacy callback remains a wrapper for existing callers.
func (c *ChatAgent) ChatStreamPreview(ctx context.Context, agentKey, sessionID, message string, maxTurns int, webSearch bool, emit func(db.Activity), onPreview func(StreamPreview)) (string, error) {
	// S4: model/runtime defaults come from ONE place (ModelRunConfig); the
	// per-request web-search gate is expressed by the config, not by inlining the
	// whole option block here.
	runCfg := c.modelRunConfig(webSearch)

	// Per-session working directory: <workDir>/sessions/<sessionID>/
	// Isolates file writes across conversations, mirroring how workers use i<intentID>/.
	sessionWorkDir := filepath.Join(c.workDir, "sessions", sessionID)
	_ = os.MkdirAll(sessionWorkDir, 0o755)
	ctx = intercept.WithReviewWorkingDirectory(ctx, sessionWorkDir)
	// Live control state belongs to THIS run; recent files survive across turns
	// so a later compaction can still re-inject what the model was reading.
	c.beginSessionRun(sessionID)
	defer c.endSessionRun(sessionID)

	// Pure assistant: DefaultTools as the base; AugmentTools layers in the key's
	// visible skills/MCP and lets the DB tools table filter/override. DefaultTools
	// have no tools-table rows, so they always pass through.
	base := actool.DefaultTools()
	// Standalone findings: conversations have no task graph, but a confirmed
	// vulnerability still has to reach the findings panel.
	findingReport := c.findingReporter != nil
	if findingReport {
		base = append(base, conversationFindingTool(agentKey, conversationIDFromSession(sessionID), c.findingReporter))
	}
	// Conversation delegation: the same Agent tool as the HARNESS runtime, but
	// keyed by this conversation. A background child is detached from the turn,
	// so the parent can keep working; completion is queued as a notification.
	// Opening-dispatch policy (ADR-0008): an explicit per-turn deny (confirm
	// popup answered 否, or the off setting) removes the Agent tool entirely
	// for this turn — enforcement by absence, not by prompt pleading.
	opening := SubagentOpeningFrom(ctx)
	subagents := c.delegationNotify != nil && (opening == nil || *opening)
	if subagents {
		host := &conversationDelegation{
			key: filepath.Base(sessionID), root: filepath.Join(c.workDir, "delegations"),
			prov: c.prov, tx: c.tx, notify: c.delegationNotify, maxSubagents: c.maxSubagents,
		}
		if c.guard != nil {
			var hooks harness.HookRunner = c.guard.Hooks()
			host.hooks = hooks
		}
		base = append(base, host.tool(base))
	}
	ctx = WithRunInfo(ctx, RunInfo{SessionID: sessionID})
	tools, def, cleanup := AugmentTools(ctx, agentKey, base)
	defer cleanup()
	// 对话没有探索图：双图时代的探索图谱工具（graph_overview/list_facts/
	// node_detail/expand_digest 及任务专属的 hints/goals/约束/record_fact）
	// 即使被工具表绑定到该 agent 也绝不进对话工具面——它们读的是不存在的
	// 探索行，首轮就会被模型误调并把空图灌进上下文（2026-12-08 用户反馈，
	// 随旧双图一并删除）。任务侧 HarnessAgent 不受此过滤影响。
	tools = filterConversationTools(tools)
	// 对话面 list_findings 在过滤之后追加：域版（探索图、必报错）已被滤掉，
	// 这里补的是读本对话独立发现的可用版本。
	if c.findingLister != nil {
		tools = append(tools, conversationListFindingsTool(conversationIDFromSession(sessionID), c.findingLister))
	}
	toolByName := make(map[string]actool.CoreTool, len(tools))
	for _, t := range tools {
		toolByName[t.Name()] = t
	}

	sysBody := chatSystem(agentKey, c.workDir, sessionWorkDir)
	sysBody += todoSpec()
	sysBody += parallelToolsSpec(subagents)
	if subagents {
		sysBody += convSubagentSpec()
		if opening != nil && *opening {
			sysBody += openingAllowSpec()
		}
	}
	if findingReport {
		sysBody += conversationFindingGuidance
	}
	// 技能路由纪律：只在可见技能真的带出 Skill 工具时注入；能力事实每轮现读。
	if hasSkillTool(tools) {
		var rt SkillRuntime
		if c.skillCaps != nil {
			rt.Traffic, rt.Browser = c.skillCaps()
		}
		sysBody += skillRoutingSpec(rt)
	}
	system, boundary := deferredSystem(sysBody, def)
	opts := agentcore.Options{
		Provider:        c.prov,
		SystemPrompt:    system,
		DynamicBoundary: boundary,
		Tools:           tools,
		DeferredTools:   def.Deferred,
		UnlockSet:       def.Unlock,
		PermissionMode:  permission.ModeBypass,
		WorkingDir:      sessionWorkDir,
		MaxTurns:        maxTurns,
		// large tool output spills to cmd-output/ under the session dir.
		// 截断上限用 SDK 默认(tool.Capture 的 30000 字符)。
		ToolOutputDir: filepath.Join(sessionWorkDir, "cmd-output"),
		// 命中预算(步数)→ SDK 跑收尾:输出一句总结。Prompt 与收尾轮数按本 agent key 后台可编辑
		// (自定义 agent 各自一份;留空/0 用通用默认:10 轮)。
		Settlement: wrapupSettlement(agentKey, nil),
	}
	runCfg.ApplyModelDefaults(&opts)
	TuneHarnessCompaction(opts.Compaction)
	// Surface compaction as an audit row instead of silently shrinking history.
	// OnCompact fires only after the history actually changed (micro = stale
	// tool results cleared, auto = head summarized), so this is a fact, not a
	// token-drop heuristic. The server stamps it with the turn revision.
	if emit != nil && opts.Compaction != nil {
		opts.Compaction.OnCompact = func(kind string, preTokens int) {
			emit(db.Activity{Worker: agentKey, Kind: "compaction", Summary: compactionNotice(kind, preTokens)})
		}
	}
	// After a real compaction, re-surface the working set (current plan + the
	// files the model was reading/writing) instead of expecting it to be
	// re-derived from the prose summary.
	if opts.Compaction != nil {
		opts.Compaction.PostCompact = func() []llm.Message {
			return c.workingSetMessages(sessionID, sessionWorkDir)
		}
	}
	// 会话级持久 TodoStore：跨轮保留同一份计划（原来每轮新建、轮间清零，
	// 进度条无从展示）。WithTodos 只在 nil 时建新 store，故此处先行注入。
	opts.Todos = TodoStoreFor(sessionID)
	// 轮内通知注入：父轮次还在跑时，已完成的子代理结果在工具轮边界被拉进来
	// （否则只能等父轮次整体结束，白等一轮）。会话 id 即队列键。
	if c.pendingNotes != nil {
		sid := sessionID
		opts.PendingNotes = func() []string { return c.pendingNotes(sid) }
	}
	// 工具执行并发上限：前端可配（Settings → 运行开关），每轮现读；未配置时
	// 沿用 25（norma 默认 10）。真正的闸口仍是工具自身的并发安全分类
	// （写/非只读 Bash 独占）与子代理上限，而不是执行器数量。
	opts.MaxConcurrency = c.maxConcurrency()
	runCfg.WithTodos(&opts)
	if c.guard != nil {
		opts.Hooks = c.guard.Hooks()
	}
	if c.tx != nil { // persist raw human↔AI conversation; one accumulating file per thread
		opts.Transcript = c.tx
		opts.SessionID = sessionID
	}
	// 实验功能:开启后由 noa 接管上下文压缩(归档集中在 <workDir>/noa/<SessionID> 下,持久)。
	enableNoa(&opts, c.noaEnabledFn, c.workDir, "chat-"+sessionID, noaWarn("chat-"+sessionID))
	ctx = attachSideCapture(ctx, &opts)
	s := agentcore.NewSession(opts)
	defer s.Close()
	// reload prior conversation so the agent has context across turns (each Chat is
	// a fresh session). First turn: no file yet → Resume loads nothing and proceeds.
	if c.tx != nil {
		_ = s.Resume(sessionID)
	}
	// re-unlock skill-gated MCPs from prior Skill() calls in the reloaded history so
	// revealed tools stay callable across the fresh session.
	seedUnlockFromHistory(s.Messages(), def.UnlockSkill)
	text, _, err := captureRunSessionPreview(ctx, s, message, func(r db.Activity) {
		c.noteToolActivity(sessionID, r, toolByName)
		if emit != nil {
			r.Worker = agentKey
			emit(r)
		}
	}, onPreview)
	return text, err
}
