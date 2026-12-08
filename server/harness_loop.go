package server

// HARNESS shares task admission, pause/delete barriers, activity persistence and
// runtime ownership with the legacy engine. One resident loop consumes each
// task's conversation; resting conversations release their concurrency slot.

import (
	"context"
	"fmt"
	"log"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/protocol"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/norma/harness"
)

const harnessFirstInput = "开始执行这个任务。先看清已有态势，再决定第一步并动手。"

// This is an internal continuation, not a second delivery of the human message.
// HarnessAgent resumes the same persisted transcript, including partial output.
const harnessResumeInput = "继续刚才被暂停中断的执行，保留已有上下文和结果，从中断处接着完成。"

// SetHarnessResolver wires the per-task runtime. An unavailable runtime leaves
// harness tasks idle instead of falling back to planner/worker execution.
func (e *Engine) SetHarnessResolver(fn func(t *Task) (*agent.HarnessAgent, bool)) {
	e.harnessResolve = fn
}

func (e *Engine) snapshotHarness(t *Task) (*agent.HarnessAgent, bool) {
	if e.harnessResolve == nil {
		return nil, false
	}
	return e.harnessResolve(t)
}

func (e *Engine) harnessLoop(ctx context.Context, t *Task) {
	// Message acceptance holds this mutex until admission, recording and enqueue
	// finish. A newly started consumer must observe that message before deciding
	// whether the task needs its generic first input.
	t.harnessMu.Lock()
	loopState := t.lifecycleSnapshot()
	first := !isTerminalStatus(loopState.Status) && !t.HasPendingHarnessMessage()
	// Crash/restart mid-turn: FirstRunAt 已盖章说明真跑过至少一轮，合成输入应是
	// 「继续刚才中断的执行」而非「开始执行这个任务」——后者会让已部分执行的会话
	// 以为从零开始（transcript 已有半程输出与工具结果）。暂停恢复走的是同一条
	// resume 输入（循环内 pendingInput 分支），这里补上重启路径的等价语义。
	firstInput := harnessFirstInput
	if loopState.FirstRunAt > 0 {
		firstInput = harnessResumeInput
	}
	t.harnessMu.Unlock()
	var pendingInput db.HarnessMessage
	hasPending := false
	finishPending := false
	for {
		if ctx.Err() != nil || e.IsDeleting(t.ID) || t.lifecycleSnapshot().Status == "cancelled" {
			return
		}
		if e.IsPaused(t.ID) {
			if !e.waitUnpaused(ctx, t) {
				return
			}
			continue
		}

		// Keep a successful result until resume permits its lifecycle commit.
		// Acceptance and resting share harnessMu; never acquire concMu here.
		if finishPending {
			t.harnessMu.Lock()
			state := t.lifecycleSnapshot()
			if hasPending || t.HasPendingHarnessMessage() {
				finishPending = false
			} else if ctx.Err() == nil && !e.IsPaused(t.ID) && !state.Paused && !state.Queued && !e.IsDeleting(t.ID) {
				won, serr := e.m.setHarnessTaskStatus(t.ID, "done")
				if serr != nil {
					log.Printf("[harness] task %s 落完成态失败: %v", t.ID, serr)
				} else if won || isTerminalStatus(t.lifecycleSnapshot().Status) {
					finishPending = false
					if won {
						e.emitActivity(t, db.Activity{Worker: "harness", Kind: "lifecycle",
							Summary: "本轮结束，等待人工指示（发送消息即继续）"})
					}
				}
			}
			t.harnessMu.Unlock()
			if finishPending {
				if sleepCtx(ctx, 25*time.Millisecond) {
					return
				}
				continue
			}
		}
		var input db.HarnessMessage
		if hasPending {
			input, hasPending = pendingInput, false
		} else if first {
			input, first = db.HarnessMessage{ID: -1, Input: firstInput}, false
		} else {
			// Notify only releases a pause wait. An idle resume cannot manufacture
			// another model turn; only an actual inbox message does that.
			select {
			case <-ctx.Done():
				return
			case msg, ok := <-t.HarnessInbox():
				if !ok {
					return
				}
				input = msg
			}
		}

		t.harnessMu.Lock()
		lifecycle := t.lifecycleSnapshot()
		if e.IsPaused(t.ID) || lifecycle.Paused || lifecycle.Queued || isTerminalStatus(lifecycle.Status) {
			pendingInput, hasPending = input, true
			t.harnessMu.Unlock()
			if lifecycle.Status == "cancelled" {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-t.NotifyChan():
			}
			continue
		}
		if !e.beginTaskOperation(t.ID) {
			t.harnessMu.Unlock()
			return
		}
		h, ok := e.snapshotHarness(t)
		if !ok || h == nil {
			e.decInflight(t.ID)
			pendingInput, hasPending = input, true
			t.harnessMu.Unlock()
			if sleepCtx(ctx, 2*time.Second) {
				return
			}
			continue
		}

		// Only admission can revive terminal tasks. This guarded update may mark
		// an admitted first turn running, but cannot clear pause or queue gates.
		won, statusErr := e.m.setHarnessTaskStatus(t.ID, "running")
		turnCtx := e.execContextFor(ctx, t.ID)
		if statusErr != nil || !won || turnCtx.Err() != nil || e.IsDeleting(t.ID) {
			e.decInflight(t.ID)
			pendingInput, hasPending = input, true
			t.harnessMu.Unlock()
			if statusErr != nil {
				log.Printf("[harness] task %s 更新运行态失败: %v", t.ID, statusErr)
			}
			if (statusErr != nil || !won) && sleepCtx(ctx, time.Second) {
				return
			}
			continue
		}
		t.harnessMu.Unlock()
		e.OpenTurn(t, db.TurnHarness, "run", "会话执行")
		e.stampFirstRun(t)
		e.touch(t.ID)
		// A pause may land while opening the turn or stamping its first run.
		// Until Run receives the input it must remain the original message.
		if turnCtx.Err() != nil {
			e.decInflight(t.ID)
			pendingInput, hasPending = input, true
			continue
		}

		emit := func(r db.Activity) {
			if r.Worker == "" {
				r.Worker = "harness"
			}
			e.emitActivity(t, r)
		}
		runCtx := intercept.WithTaskContext(turnCtx, t.ID, "harness", emit, e.policyEmit)
		e.BeginLLMCall(t.ID)
		handedOff := false
		text, reason, err := h.Run(runCtx, agent.HarnessRunRequest{
			TaskID: taskIDInt(t.ID), Goal: t.Goal, Description: t.Description,
			Input: input.Input, Round: 1, Assets: e.m.assets, Store: t.Store, Emit: emit,
			InputHandoff: func() error {
				// Synthetic inputs do not occupy inbox capacity or durable rows.
				if input.ID >= 0 {
					if err := e.handoffHarnessMessage(turnCtx, t, input); err != nil {
						return err
					}
				}
				handedOff = true
				return nil
			},
		})
		e.EndLLMCall(t.ID)
		e.decInflight(t.ID)

		if ctx.Err() != nil || e.IsDeleting(t.ID) || t.lifecycleSnapshot().Status == "cancelled" {
			return
		}
		if !handedOff {
			pendingInput, hasPending = input, true
			if turnCtx.Err() == nil && sleepCtx(ctx, time.Second) {
				return
			}
			continue
		}
		if err == nil && reason == harness.ReasonCompleted {
			finishPending = true
		}
		if turnCtx.Err() != nil {
			// Check the execution context's cause even if Resume already removed
			// the pause flag. The interrupted turn still needs a continuation.
			if taskExecutionPaused(context.Cause(turnCtx)) &&
				(err != nil || reason == harness.ReasonAbortedStreaming || reason == harness.ReasonAbortedTools) {
				pendingInput, hasPending = db.HarnessMessage{ID: -1, Input: harnessResumeInput}, true
			}
			continue
		}
		if err != nil && (text == "" || isAbnormalReason(reason)) {
			log.Printf("[harness] task %s 本轮结束: reason=%s err=%v", t.ID, reason, err)
		}
		e.touch(t.ID)
		if isAbnormalReason(reason) {
			label := map[harness.TerminalReason]string{
				harness.ReasonTimeout: "墙钟预算用尽（已收尾）", harness.ReasonMaxTurns: "回合预算用尽（已收尾）",
			}[reason]
			if label == "" {
				label = "运行结束：" + string(reason)
			}
			e.emitActivity(t, db.Activity{Worker: "harness", Kind: "lifecycle", Summary: label})
		}

		finishPending = true
	}
}

// waitUnpaused ignores graph notifications until the pause barrier is released.
func (e *Engine) waitUnpaused(ctx context.Context, t *Task) bool {
	for e.IsPaused(t.ID) {
		select {
		case <-ctx.Done():
			return false
		case <-t.NotifyChan():
		}
	}
	return ctx.Err() == nil && !e.IsDeleting(t.ID)
}

func taskIDInt(id string) int64 {
	n, _ := strconv.ParseInt(id, 10, 64)
	return n
}

func isAbnormalReason(r harness.TerminalReason) bool {
	switch r {
	case harness.ReasonModelError, harness.ReasonAbortedStreaming, harness.ReasonAbortedTools,
		harness.ReasonPromptTooLong, harness.ReasonBlockingLimit, harness.ReasonMaxTurns,
		harness.ReasonTimeout, harness.ReasonImageError:
		return true
	}
	return false
}

const harnessWakePreamble = "后台子代理已完成。先读下面的通知（需要全文就读 output-file），把结果落地到图谱/结论里；如果原目标还没达成且还有路线可走，立刻继续推进——自己接着做，或派下一批子代理。不要以「汇报这条通知」作结，也不要就此停下；只有目标确已达成、或所有合理路线都已走完并说明原因时，才收尾。\n\n"

// NotifyDelegation returns true only after admission and enqueue succeed. A
// paused/deleted/cancelled task or full inbox leaves the registry entry pending.
func (e *Engine) NotifyDelegation(t *Task, text string) bool {
	if t == nil || e.harnessAdmission == nil {
		return false
	}
	body := strings.TrimSpace(text)
	if body == "" {
		return false
	}
	_, err := e.harnessAdmission(t, harnessWakePreamble+body, false)
	return err == nil
}

// Say uses the server's shared scheduler so settled and reloaded conversations
// acquire a slot (or join FIFO) before their message becomes visible to a loop.
func (e *Engine) Say(t *Task, message string) (int64, error) {
	if t == nil {
		return 0, fmt.Errorf("task not found")
	}
	if strings.TrimSpace(message) == "" {
		return 0, fmt.Errorf("消息不能为空")
	}
	if e.harnessAdmission == nil {
		return 0, fmt.Errorf("HARNESS 运行准入未配置")
	}
	return e.harnessAdmission(t, message, true)
}

func protocolTurn(rev int64, kind, ref, summary string) protocol.Turn {
	return protocol.Turn{Revision: rev, Kind: kind, Ref: ref, Summary: summary}
}
