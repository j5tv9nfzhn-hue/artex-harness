package agent

// Shared subagent plumbing used by the conversation runtime (extracted from
// the deleted task-side HarnessAgent in ADR-0007 so the conversation
// delegation path keeps its timeout/context/live-tap helpers).

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/harness/delegation"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/norma/harness"
)

const defaultSubagentTimeout = 10 * time.Minute

const subagentTimeoutEnv = "HARNESS_SUBAGENT_TIMEOUT"

// subagentTimeout resolves the optional bound for one subagent run. 0 means
// "unbounded": the child runs until it finishes or is stopped. A malformed value
// falls back to the default so a typo can never silently disable the operator's
// intended ceiling.
func subagentTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv(subagentTimeoutEnv))
	if raw == "" {
		return 0 // unbounded by default: the model self-observes
	}
	if raw == "0" || strings.EqualFold(raw, "off") || strings.EqualFold(raw, "none") {
		return 0
	}
	// Accept "90s", "10m", or a bare number of seconds.
	if d, err := time.ParseDuration(raw); err == nil && d > 0 {
		return d
	}
	if n, err := strconv.Atoi(raw); err == nil && n > 0 {
		return time.Duration(n) * time.Second
	}
	return defaultSubagentTimeout
}

// subagentContext detaches a subagent run from the parent's cancellation while
// keeping its own deadline.
//
// The failure this fixes: the parent run gets canceled when its turn budget is
// exhausted (norma aborts in-flight tools and synthesizes interrupted results), and
// because the subagent's context was derived from the parent's, the child died with
// "subagent failed: context canceled" mid-delegation — the delegation was recorded as
// an error even though the work was perfectly sound.
//
// Semantics of the returned context:
//   - parent cancellation (turn budget, pause, shutdown) does NOT propagate;
//   - it carries its own timeout, so a subagent can never run unbounded;
//   - the caller must call the returned CancelFunc (defer) to release the timer.
//
// Trade-off, stated plainly: a subagent may outlive a paused/deleted parent by up to
// its timeout. That is deliberate — a half-executed recon leaves the graph in a worse
// state than one that finishes and reports — and it is bounded, since nothing else
// keeps the goroutine alive.
func subagentContext(parent context.Context) (context.Context, context.CancelFunc) {
	base := context.WithoutCancel(parent)
	if d := subagentTimeout(); d > 0 {
		return context.WithTimeout(base, d)
	}
	// Unbounded: only an explicit cancel (operator stop / shutdown) ends it.
	return context.WithCancel(base)
}

// shouldStartSubagent reports whether a delegation may begin now. A run that is
// already canceled must not START new work (that would just burn tokens after a stop),
// but an already-started subagent is allowed to finish (see subagentContext).
func shouldStartSubagent(ctx context.Context) bool { return ctx.Err() == nil }

// subagentWrapContext labels a child's LLM calls as a separate usage lane
// (`worker="subagent"`). A subagent is an INDEPENDENT context — it does not share
// the parent window — so its token spend must not be folded into the parent
// conversation's meter; the session日志 ledger still records it, tagged apart.
func subagentWrapContext(ctx context.Context) context.Context {
	return llmrec.WithWorker(ctx, "subagent")
}

// liveAgentEvent returns the OnEvent tap that mirrors a child's stream into the
// delegation registry, so the console can poll live text/tool progress without
// waiting for the run to finish or refreshing the page.
func liveAgentEvent(reg *delegation.Registry, id string) func(harness.Event) {
	return func(ev harness.Event) {
		switch ev.Kind {
		case harness.KindText:
			reg.LiveDelta(id, "text", ev.Text)
		case harness.KindThinking:
			reg.LiveDelta(id, "thinking", ev.Text)
		case harness.KindToolUse:
			if ev.ToolUse != nil {
				// A tool call ends the current text run: keep only the live tool.
				reg.ResetLive(id)
				reg.LiveTool(id, ev.ToolUse.Name)
			}
		case harness.KindToolResult:
			reg.LiveTool(id, "")
		}
	}
}

// agentToolDescription/agentToolBackgroundDesc 是两条运行时（任务/对话）共用的
// Agent 工具对外文案：norma 的默认描述只说"可并行"，没有任何"何时必须派/同轮多发/
// 后台优先"的指令——派发意愿主要由这段文案决定（借鉴 opencode subagent 工具描述）。
const agentToolDescription = "把一个独立、自包含的子任务派给隔离上下文的子代理执行，只回最终答案。" +
	"适用：多目标/多路线并行侦察、批量核对、独立验证等互相独立的工作——同一回复可发出多个 Agent 调用并行派发；不要在主上下文里逐个执行会产生大量中间输出的枚举/扫描。子代理在全新上下文中运行，prompt 必须自包含（目标、授权范围、期望的回执格式），其回复就是你唯一能看到的产出。判据：自己做要 5+ 次工具调用、多目标并行或大量原始输出时派发；单步小事自己做。默认后台运行、不阻塞，等通知回来再汇合。"
const agentToolBackgroundDesc = "派发子代理的运行方式（默认后台运行，不传即 true）：立即返回委派 id 不阻塞当前轮次，你继续做不重叠的工作；完成时以 <task-notification> 通知你，届时读结果并继续推进原任务。" +
	"仅当下一步马上依赖其结果、必须等它回来再继续时，才传 false 前台等待并直接取回结果。"

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// peekAgentInput best-effort reads the delegation arguments for the activity
// summary. It also reports whether the model asked for a background run.
func peekAgentInput(in json.RawMessage) (agentType, prompt string, background bool, description string) {
	type agentIn struct {
		AgentType       string `json:"agent_type"`
		Prompt          string `json:"prompt"`
		RunInBackground *bool  `json:"run_in_background"`
		Description     string `json:"description"`
	}
	var v agentIn
	if err := json.Unmarshal(in, &v); err == nil {
		// 默认后台（借鉴 opencode always-background subagent）：派发不阻塞父轮次，
		// 父级可在等待期继续做不重叠的工作，完成时以通知汇合。模型只有在
		// 下一步立即依赖结果时才显式传 false 走前台等待。此前默认前台让
		// 并行派发名义上存在、实际串行阻塞——是派发意愿低的机制性原因之一。
		bg := true
		if v.RunInBackground != nil {
			bg = *v.RunInBackground
		}
		return v.AgentType, v.Prompt, bg, v.Description
	}
	return "?", "", true, ""
}

// subagentOpeningKey carries the per-turn opening-dispatch decision:
// nil (absent) = no user decision this turn (model decides by rubric);
// *true = user allowed opening dispatch (confirm-mode popup answered allow);
// *false = dispatch suppressed this turn (deny answered, or opening mode off).
type subagentOpeningKey struct{}

// WithSubagentOpening records the opening-dispatch decision on the run ctx.
func WithSubagentOpening(ctx context.Context, allow bool) context.Context {
	return context.WithValue(ctx, subagentOpeningKey{}, &allow)
}

// SubagentOpeningFrom returns the per-turn decision, or nil when absent.
func SubagentOpeningFrom(ctx context.Context) *bool {
	if ctx == nil {
		return nil
	}
	v, _ := ctx.Value(subagentOpeningKey{}).(*bool)
	return v
}
