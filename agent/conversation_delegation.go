package agent

// Conversation-side delegation: the generic ChatAgent gets the same Agent tool
// semantics as the HARNESS task runtime, but keyed by the conversation instead
// of a task. Background runs are detached from the parent turn, tracked in the
// shared delegation registry, and delivered back as a <task-notification> so the
// model can keep working on its own tasks while a subagent runs.

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/harness/delegation"
	"github.com/Autumn-27/artex/harness/refusal"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/j5tv9nfzhn-hue/norma/harness"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	acperm "github.com/j5tv9nfzhn-hue/norma/permission"
	"github.com/j5tv9nfzhn-hue/norma/subagent"
	actool "github.com/j5tv9nfzhn-hue/norma/tool"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

type conversationDelegation struct {
	key    string // "conv-<id>" — registry key and output directory name
	root   string // <data>/delegations
	prov   llm.Provider
	tx     *transcript.Store
	hooks  harness.HookRunner
	notify func(key, text string) bool
	// maxSubagents caps simultaneously running delegations (0 = unlimited).
	maxSubagents func() int
}

func (d *conversationDelegation) outputDir() string { return filepath.Join(d.root, d.key) }

// conversationIDFromSession extracts the numeric id from "conv-<id>"; 0 when
// the session is not a conversation (then findings carry no attribution).
func conversationIDFromSession(sessionID string) int64 {
	id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(sessionID), "conv-"), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func (d *conversationDelegation) tool(base []actool.CoreTool) actool.CoreTool {
	registry := actool.NewRegistry(base...)
	cfg := subagent.Config{
		Provider:    d.prov,
		ParentTools: registry,
		Transcript:  d.tx,
		CanUseTool: func(context.Context, string, json.RawMessage, acperm.Context) acperm.Decision {
			return acperm.Allowed()
		},
		// Same gate as the parent: subagents cannot bypass intercept rules.
		Hooks:  d.hooks,
		Agents: d.definitions(base),
	}
	inner := subagent.NewTool(cfg)
	schema := inner.InputSchema()
	if props, ok := schema["properties"].(map[string]any); ok {
		props["run_in_background"] = map[string]any{
			"type": "boolean", "description": agentToolBackgroundDesc,
		}
		props["description"] = map[string]any{
			"type": "string", "description": "给这次委派起 5-10 词的短名，显示在活动面板里。",
		}
	}
	return actool.Build(actool.Spec{
		Name:        inner.Name(),
		Description: agentToolDescription,
		Prompt:      inner.Prompt(),
		Schema:      schema,
		Concurrent: func(in json.RawMessage) bool {
			_, _, bg, _ := peekAgentInput(in)
			return bg
		},
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision {
			return acperm.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			agentType, prompt, background, description := peekAgentInput(in)
			if !shouldStartSubagent(ctx) {
				return actool.Errorf("Error: 本轮已取消，未启动子代理 " + agentType), nil
			}
			if _, ok := cfg.Agents[agentType]; !ok {
				return actool.Errorf("Error: unknown agent_type " + agentType), nil
			}
			reg := delegation.Global.For(d.key, d.outputDir())
			cap := 0
			if d.maxSubagents != nil {
				cap = d.maxSubagents()
			}
			id, serr := reg.TryStart(agentType, prompt, description, tc.WorkingDir, background, time.Now(), cap)
			if serr != nil {
				return actool.Errorf("Error: " + serr.Error()), nil
			}
			if background {
				d.startBackground(ctx, reg, id, cfg, agentType, prompt)
				return actool.Text(fmt.Sprintf(
					"后台子代理已启动：id=%s agent_type=%s。它在隔离上下文中独立运行；不要 sleep、不要轮询它的进度，也不要重复它正在做的那块工作——"+
						"继续做不重叠的其他工作，或简短告诉用户已派发什么然后结束本轮。完成时你会收到 <task-notification>："+
						"届时读结果、把结论落地，并继续推进原任务或派下一批（除非原任务已完成）。", id, agentType)), nil
			}
			subCtx, cancel := subagentContext(transcript.WithSessionID(ctx, d.key))
			defer cancel()
			// Attach the live tap to BOTH paths so the console sees foreground
			// children too. Copy cfg first: concurrent background dispatches must
			// not observe each other's per-run hooks.
			runCfg := cfg
			runCfg.OnEvent = liveAgentEvent(reg, id)
			runCfg.OnAgentID = func(aid string) { reg.SetAgentID(id, aid) }
			runCfg.WrapContext = subagentWrapContext
			// User inserts from the console land at the child's next tool-turn
			// boundary, exactly like the parent's own PendingNotes.
			runCfg.PendingNotes = func() []string { return reg.DrainNotes(id) }
			live := subagent.NewTool(runCfg)
			res, err := live.Call(subCtx, in, tc)
			d.finish(reg, id, res, err, false)
			return res, err
		},
	})
}

func (d *conversationDelegation) definitions(base []actool.CoreTool) map[string]subagent.Definition {
	// Layer 1: never let a subagent delegate again or drive interactive tools.
	deny := map[string]bool{
		"Agent": true, "TaskOutput": true, "TaskStop": true, "TaskList": true, "Monitor": true,
		"EnterPlanMode": true, "ExitPlanMode": true, "AskUserQuestion": true,
	}
	allow := func(names []string) []string {
		keep := map[string]bool{}
		for _, n := range names {
			if !deny[n] {
				keep[n] = true
			}
		}
		for _, t := range base {
			n := t.Name()
			if strings.HasPrefix(n, "mcp__") && !deny[n] {
				keep[n] = true
			}
		}
		out := make([]string, 0, len(keep))
		for n := range keep {
			out = append(out, n)
		}
		return out
	}
	full := []string{}
	for _, t := range base {
		n := t.Name()
		if n == "Delegate" { // not a real tool name; kept for clarity
			continue
		}
		full = append(full, n)
	}
	return map[string]subagent.Definition{
		"general": {
			Description: "通用子代理：执行一块独立、边界清晰的工作并把结论带回父对话。",
			Prompt: []string{
				"你是父对话派出的通用子代理。只完成交给你的那一块工作，不要扩散范围。",
				"如果任务给出了父会话既有侦察产物的路径（如 sessions/conv-<id>/recon/ 下的报告），先读它们，不要重复已覆盖的面；新结论写到任务指定的位置，并在回执里说明。",
				"需要写文件时写到给你的工作目录；完成后用几句话说明：做了什么、证据（命令与关键输出）、还剩什么没做。",
			},
			Tools: allow(full), MaxTurns: 0,
		},
		"explore": {
			Description: "只读侦察子代理：读文件、找入口、核对可达性，不修改任何东西。",
			Prompt: []string{
				"你是只读侦察子代理。只做信息收集：入口、接口、指纹、参数、可达性。",
				"不要写入、删除或修改目标；把证据（命令与输出摘要）带回来。",
			},
			Tools: allow([]string{"Bash", "Read", "LS", "Glob", "Grep"}), MaxTurns: 0,
		},
		"verify": {
			Description: "验证子代理：对给定结论用独立路径复现，只回答成立/不成立及证据。",
			Prompt: []string{
				"你是验证子代理。任务是一个待验证的结论；用与原始路径不同的方法独立复现。",
				"只回答：成立 / 不成立 / 无法确认，并给出命令与关键输出。",
			},
			Tools: allow([]string{"Bash", "Read", "Grep"}), MaxTurns: 0,
		},
	}
}

// backgroundContext retains attribution and approval context, not the parent's
// lifetime. On restart only durable addressing is rebuilt; lost audit history
// and explicit human review background must never be invented from a model prompt.
func (d *conversationDelegation) backgroundContext(parent context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := subagentContext(parent)
	ctx = transcript.WithSessionID(ctx, d.key)
	ctx = llmrec.WithTaskID(ctx, d.key)
	if id := conversationIDFromSession(d.key); id > 0 {
		ctx = intercept.WithConvID(ctx, id)
	}
	return ctx, cancel
}

// configureBackground is shared by initial dispatch and restart relaunch so live
// progress and boundary inserts cannot silently diverge between the two paths.
func configureBackground(cfg subagent.Config, reg *delegation.Registry, id string) subagent.Config {
	cfg.OnEvent = liveAgentEvent(reg, id)
	cfg.OnAgentID = func(aid string) { reg.SetAgentID(id, aid) }
	cfg.WrapContext = subagentWrapContext
	cfg.PendingNotes = func() []string { return reg.DrainNotes(id) }
	return cfg
}

func (d *conversationDelegation) startBackground(parent context.Context, reg *delegation.Registry, id string, cfg subagent.Config,
	agentType, prompt string) {
	bgCtx, cancel := d.backgroundContext(parent)
	reg.AttachCancel(id, cancel)
	cfg = configureBackground(cfg, reg, id)
	iso := filepath.Join(d.outputDir(), id)
	_ = os.MkdirAll(iso, 0o755)
	reg.SetWorkDir(id, iso)
	go func() {
		defer cancel()
		text, err := subagent.Run(bgCtx, cfg, agentType, prompt, iso)
		var res actool.Result
		if err != nil {
			res = actool.Errorf("Error: subagent failed: " + err.Error())
		} else {
			res = actool.Text(text)
		}
		d.finish(reg, id, res, err, true)
		if entries, rerr := os.ReadDir(iso); rerr == nil && len(entries) == 0 {
			_ = os.Remove(iso)
		}
	}()
}

func (d *conversationDelegation) finish(reg *delegation.Registry, id string, res actool.Result, err error,
	background bool) {
	body := "(无输出)"
	if len(res.Content) > 0 {
		body = res.Content[0].Text
	}
	status := delegation.StatusDone
	if res.IsError || err != nil {
		status = delegation.StatusFailed
	}
	refused := refusal.Detect(llm.Message{Role: llm.RoleAssistant,
		Content: []llm.ContentBlock{llm.TextBlock(body)}}).Refused
	if refused {
		log.Printf("[delegation] %s 子代理拒答（状态 %s 不变）", id, status)
	}
	if _, werr := reg.WriteOutput(id, body); werr != nil {
		log.Printf("[delegation] %s 写结果文件失败: %v", id, werr)
	}
	reg.FinishWithRefused(id, status, body, errText(err), refused)
	// An instruction inserted while the child ran may still be queued if the
	// child ended before its next boundary. Never drop it silently: hand it back
	// to the parent's queue with an explicit "not delivered" label.
	if left := reg.DrainNotes(id); len(left) > 0 {
		if d.notify != nil {
			agentType := ""
			if rec, ok := reg.Get(id); ok {
				agentType = rec.AgentType
			}
			var b strings.Builder
			fmt.Fprintf(&b, "【插队指令未送达】用户在子代理 %s（%s）运行期间插入了以下指令，但该子代理在送达前已结束。请判断是否仍需由你执行：\n", id, agentType)
			for _, n := range left {
				b.WriteString("\n")
				b.WriteString(n)
			}
			if !d.notify(d.key, b.String()) {
				log.Printf("[delegation] %s 有 %d 条插队指令未送达，且父对话拒绝接收", id, len(left))
			}
		} else {
			log.Printf("[delegation] %s 有 %d 条插队指令未送达（无通知通道）", id, len(left))
		}
	}
	if background {
		notes := reg.PeekNotifications()
		if len(notes) == 0 {
			return
		}
		var b strings.Builder
		for i, n := range notes {
			if i > 0 {
				b.WriteString("\n")
			}
			b.WriteString(n.String())
		}
		if d.notify == nil {
			reg.DrainNotifications()
		} else if d.notify(d.key, b.String()) {
			ids := make([]string, 0, len(notes))
			for _, n := range notes {
				ids = append(ids, n.TaskID)
			}
			reg.MarkNotified(ids...)
			reg.DrainNotifications()
		}
	}
}

// parallelToolsSpec is the code-appended batching discipline for conversations.
// It lives here (not in the editable prompt templates) so a DB prompt edit
// cannot silently remove the guidance, and it is phrased to divide work with
// the subagent spec instead of competing with it: parallel calls are for small,
// independent, immediately-needed actions; delegation is for self-contained
// work that would flood the main context.
func parallelToolsSpec(subagents bool) string {
	spec := "\n\n**并行工具调用（主对话）**：同一回复里，互不依赖、结果都不大的工具调用请一次发出多个" +
		"（Read/Glob/Grep/LS、只读 Bash 查询、查询类工具），让它们并行执行；后一步要用前一步产出的依赖链必须串行，" +
		"不要为了凑并行把有依赖的调用塞进同一批。只读 Bash 指不写文件、不改系统状态的命令（ls/cat/grep/ps/git status 等）；" +
		"重定向、后台任务、写操作与交互式命令不会并行。"
	if subagents {
		spec += "并行工具用于“顺手、轻量、马上要用”的独立动作；独立且自包含、会产出大量中间输出、" +
			"预估 5 步以上或跨目标/接口的工作，仍用 Agent 派发后台子代理——不要用一堆并行工具替代子代理，" +
			"也不要在派发后重复它正在做的那块。一个回复里可以同时包含若干并行工具调用和后台 Agent 派发；" +
			"前台 Agent 会阻塞，依赖它结果的步骤要等它返回。"
	}
	return spec
}

// todoSpec is the code-appended TodoWrite discipline for conversational
// agents (durable across DB-prompt edits, like convSubagentSpec): plan
// multi-step work as a visible list and keep its statuses honest in
// real time — the UI renders exactly this store above the composer.
func todoSpec() string {
	return "\n\n**待办列表（TodoWrite）**：多步任务（3 步以上）动手前先用 TodoWrite 列出全部步骤；" +
		"开始一步前把该项标 in_progress，做完立刻标 completed，不要攒到最后批量勾完；计划变化就同步增删改条目。" +
		"派子代理时在对应条目上体现（派发标 in_progress、回执落地后标 completed），列表要实时等于真实进度。"
}

// openingAllowSpec reinforces dispatch for the turn where the user explicitly
// allowed opening dispatch (confirm-mode popup). Appended only on allow.
func openingAllowSpec() string {
	return "\n\n**开局派发**：本轮第一时间按独立面切分派发子代理（后台运行，同一回复发出多个），同时你自己继续做未被子代理覆盖的另一面——派发是加人手，不是移交：不要派完就停下等待，也不要先独自做完整侦察再考虑派发。回执回来后汇合证据、更新待办、决定下一批。"
}

// convSubagentSpec explains the Agent capability in the conversation system
// prompt. It is appended only when the tool is actually wired.
func convSubagentSpec() string {
	return "\n\n**子代理（默认派发）**：独立、自包含、会产生大量中间输出的工作默认用 `Agent` 工具派发" +
		"（agent_type：`general` 通用执行、`explore` 只读侦察、`verify` 验证），不要在主对话里逐个慢跑——" +
		"同一回复可发出多个 Agent 调用并行派发，子代理在隔离上下文里跑、只回最终答案。" +
		"派发默认后台运行（不传 run_in_background 即后台）：立即返回委派 id 不阻塞当前轮次；仅当下一步马上依赖其结果时才传 false 前台等待。判据（粗略即可）：预估自己做需要 5 次以上工具调用、跨多个目标/接口并行、或产生大量原始输出（扫描/枚举）→派发；顺手查一个值、跑一条命令的单步→自己做。派发 prompt 必须自包含：目标、授权范围、已确认的事实、期望回执（结论+证据+未完）。" +
		"后台子代理完成时会以 <task-notification> 通知你：读通知结论、需要时打开 output-file 看全文、把结论落地后**继续推进原任务或派下一批**，不要只汇报通知就停下（目标确已达成或路线穷尽时除外）。不要用 sleep 或轮询等待子代理进度，也不要重复它正在做的那块工作。子代理不能再派子代理。对话没有探索图：不要调用 graph_overview/add_intent/record_fact/list_facts 等任务工具（未提供，调用只会失败）。"
}
