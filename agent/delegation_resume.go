package agent

// 重启续跑（ADR-0006）：进程崩溃/被强杀时，后台子代理随进程死亡，journal 里
// 留下 running 记录。Restore 把它们标为 interrupted（不再直接判 failed），
// 启动恢复时由这里重新派发同一条记录：工作目录不变、prompt 附续跑注记，
// 完成后照常走原 finish 路径通知父会话。
//
// 边界（如实记录，不冒充无损续跑）：subagent.Run 没有 resume API，新一轮是
// 全新会话；此前进度靠三点接续——(1) 隔离工作目录里的文件原样保留；
// (2) 图谱里已写回的资产/事实（recon/verify 的 record_fact）已落 PG；
// (3) 旧 sidechain transcript 的尾部消息拼进新 prompt。前台委派不重派：
// 父轮次本身已自动续答/续跑，由父 agent 自行判断是否再派。

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/delegation"
	acperm "github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/subagent"
	actool "github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// resumedDelegationPrompt 在原 prompt 后附上重启续跑注记与旧 sidechain 尾部。
func resumedDelegationPrompt(rec delegation.Record, tx *transcript.Store) string {
	var b strings.Builder
	b.WriteString(rec.Prompt)
	b.WriteString("\n\n[系统注记：此子代理曾在运行中随服务进程重启中断，现已自动重新派发（同一条委派记录）。先检查工作目录与已有产出、图谱中已写回的内容，不要重复已完成的步骤，从中断处继续完成原任务。]")
	if tail := sidechainTail(tx, rec.AgentID); tail != "" {
		b.WriteString("\n\n[此前同一次委派的执行尾部（供接续参考）：\n")
		b.WriteString(tail)
		b.WriteString("]")
	}
	return b.String()
}

// sidechainTail reads the last few messages of a previous attempt's sidechain
// transcript. Background harness delegations predating the parent-session fix
// landed under a random parent dir, so glob for the agent file instead of
// constructing its path. Best-effort: any failure yields "".
func sidechainTail(tx *transcript.Store, agentID string) string {
	if tx == nil || agentID == "" {
		return ""
	}
	dir := filepath.Dir(tx.MainPath("probe"))
	matches, _ := filepath.Glob(filepath.Join(dir, "*", "subagents", "agent-"+agentID+".jsonl"))
	if len(matches) == 0 {
		// Conversation-side children live under the conversation session id,
		// which the glob above also covers ("conv-<id>/subagents/...").
		return ""
	}
	recs, err := tx.Load(matches[0])
	if err != nil {
		return ""
	}
	msgs, _ := transcript.Messages(recs)
	if len(msgs) == 0 {
		return ""
	}
	if len(msgs) > 6 {
		msgs = msgs[len(msgs)-6:]
	}
	var parts []string
	for _, m := range msgs {
		if text := strings.TrimSpace(m.Text()); text != "" {
			parts = append(parts, text)
		}
	}
	return truncOutput(strings.Join(parts, "\n"), 4000)
}

// ResumeInterruptedDelegations relaunches this task's background delegations
// that a process restart interrupted. tsx must be a ToolSet for the task (the
// caller builds it exactly as Run does). Returns how many were relaunched;
// foreground interrupted records are sealed failed (the parent turn resumes
// separately). Safe to call when nothing is interrupted (returns 0, but still
// restores the journal via the registry's lazy Restore).
func (h *HarnessAgent) ResumeInterruptedDelegations(taskID int64, tsx *ToolSet, emit func(db.Activity)) int {
	reg := delegation.Global.For(fmt.Sprint(taskID), h.delegationOutputDir(taskID))
	Interrupted := reg.Interrupted()
	if len(Interrupted) == 0 {
		return 0
	}
	base := h.domainTools(tsx)
	base = append(base, defaultToolsExcept("MultiEdit")...)
	registry := actool.NewRegistry(base...)
	cfg := subagent.Config{
		Provider:    normabackend.ToNormaProvider(h.prov),
		ParentTools: registry,
		Transcript:  h.tx,
		CanUseTool: func(context.Context, string, json.RawMessage, acperm.Context) acperm.Decision {
			return acperm.Allowed()
		},
		Hooks:  h.hooks,
		Agents: h.agentDefinitions(base),
	}
	parentSID := ""
	if tsx != nil && tsx.ts != nil {
		parentSID = fmt.Sprintf("exp%d-harness", tsx.ts.ID())
	}
	n := 0
	for _, rec := range Interrupted {
		if !rec.Background {
			reg.FailInterrupted(rec.ID, "进程重启：前台委派随父轮次中断；父轮次已自动继续，如需重派由父 agent 决定")
			continue
		}
		if _, ok := cfg.Agents[rec.AgentType]; !ok {
			reg.FailInterrupted(rec.ID, fmt.Sprintf("进程重启：子代理类型 %q 已不存在，无法自动恢复", rec.AgentType))
			log.Printf("[delegation-resume] task %d %s 类型 %q 已不存在，落 failed", taskID, rec.ID, rec.AgentType)
			continue
		}
		if !reg.Resume(rec.ID) {
			continue
		}
		prompt := resumedDelegationPrompt(rec, h.tx)
		h.relaunchBackgroundDelegation(reg, rec.ID, cfg, rec.AgentType, prompt, emit, taskID, parentSID)
		n++
		log.Printf("[delegation-resume] task %d 后台子代理 %s (%s) 已自动重派", taskID, rec.ID, rec.AgentType)
	}
	return n
}

// relaunchBackgroundDelegation mirrors startBackgroundDelegation but reuses the
// existing registry record and isolation directory instead of creating new ones.
func (h *HarnessAgent) relaunchBackgroundDelegation(reg *delegation.Registry, id string, cfg subagent.Config,
	agentType, prompt string, emit func(db.Activity), taskID int64, parentSessionID string) {
	baseCtx := context.Background()
	if parentSessionID != "" {
		baseCtx = transcript.WithSessionID(baseCtx, parentSessionID)
	}
	var bgCtx context.Context
	var cancel context.CancelFunc
	if d := subagentTimeout(); d > 0 {
		bgCtx, cancel = context.WithTimeout(baseCtx, d)
	} else {
		bgCtx, cancel = context.WithCancel(baseCtx)
	}
	reg.AttachCancel(id, cancel)
	cfg.OnEvent = liveAgentEvent(reg, id)
	cfg.OnAgentID = func(aid string) { reg.SetAgentID(id, aid) }
	cfg.WrapContext = subagentWrapContext
	iso := filepath.Join(h.delegationOutputDir(taskID), id)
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
		h.finishDelegation(reg, id, res, err, emit, true, taskID)
		h.cleanupDelegationDir(iso)
	}()
}

// ResumeInterruptedDelegationsForConversation relaunches this conversation's
// interrupted background delegations on the given ChatAgent (its notify hook
// delivers completion into the conversation as usual). Returns the count.
func (c *ChatAgent) ResumeInterruptedDelegationsForConversation(convID int64) int {
	if c == nil || c.delegationNotify == nil {
		return 0
	}
	key := fmt.Sprintf("conv-%d", convID)
	host := &conversationDelegation{
		key: key, root: filepath.Join(c.workDir, "delegations"),
		prov: c.prov, tx: c.tx, notify: c.delegationNotify, maxSubagents: c.maxSubagents,
	}
	if c.guard != nil {
		host.hooks = c.guard.Hooks()
	}
	reg := delegation.Global.For(key, host.outputDir())
	Interrupted := reg.Interrupted()
	if len(Interrupted) == 0 {
		return 0
	}
	base := actool.DefaultTools()
	registry := actool.NewRegistry(base...)
	cfg := subagent.Config{
		Provider:    normabackend.ToNormaProvider(host.prov),
		ParentTools: registry,
		Transcript:  host.tx,
		CanUseTool: func(context.Context, string, json.RawMessage, acperm.Context) acperm.Decision {
			return acperm.Allowed()
		},
		Hooks:  host.hooks,
		Agents: host.definitions(base),
	}
	n := 0
	for _, rec := range Interrupted {
		if !rec.Background {
			reg.FailInterrupted(rec.ID, "进程重启：前台委派随父轮次中断；父轮次已自动继续，如需重派由父 agent 决定")
			continue
		}
		if _, ok := cfg.Agents[rec.AgentType]; !ok {
			reg.FailInterrupted(rec.ID, fmt.Sprintf("进程重启：子代理类型 %q 已不存在，无法自动恢复", rec.AgentType))
			continue
		}
		if !reg.Resume(rec.ID) {
			continue
		}
		host.relaunchBackground(reg, rec.ID, cfg, rec.AgentType, resumedDelegationPrompt(rec, host.tx))
		n++
		log.Printf("[delegation-resume] %s 后台子代理 %s (%s) 已自动重派", key, rec.ID, rec.AgentType)
	}
	return n
}

// relaunchBackground mirrors conversationDelegation.startBackground for an
// existing interrupted record (same isolation dir, same finish/notify path).
func (d *conversationDelegation) relaunchBackground(reg *delegation.Registry, id string, cfg subagent.Config,
	agentType, prompt string) {
	var bgCtx context.Context
	var cancel context.CancelFunc
	if t := subagentTimeout(); t > 0 {
		bgCtx, cancel = context.WithTimeout(transcript.WithSessionID(context.Background(), d.key), t)
	} else {
		bgCtx, cancel = context.WithCancel(transcript.WithSessionID(context.Background(), d.key))
	}
	reg.AttachCancel(id, cancel)
	cfg.OnEvent = liveAgentEvent(reg, id)
	cfg.OnAgentID = func(aid string) { reg.SetAgentID(id, aid) }
	cfg.WrapContext = subagentWrapContext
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
