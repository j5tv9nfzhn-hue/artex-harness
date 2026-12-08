package server

import (
	"log"
	"strings"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/delegation"
)

// resumeTaskDelegations relaunches background subagents that were running when
// the process died (ADR-0006 restart continuation). Called from
// restoreTaskRuntimes right after the task's loop is restarted, on the same
// HarnessAgent instance agentsForTask built for the task (so its delegation
// notifier — which writes the completion into the task inbox — is the live
// wired one). No runtime available (no model yet) → skip: the journal keeps
// the records for the next startup; nothing is marked failed here.
func (s *Server) resumeTaskDelegations(t *Task) {
	if t == nil || t.Store == nil {
		return
	}
	hx, ok := s.harnessAgentFor(t)
	if !ok || hx == nil {
		return
	}
	tsx := agent.NewToolSet(t.Store, "harness")
	tsx.SetFindingRecorder(s.evidenceStore())
	tsx.SetTaskID(taskIDInt(t.ID))
	tsx.SetCoverageEnabled(true)
	if s.m != nil && s.m.assets != nil {
		tsx.SetAssetStore(s.m.assets, s.m.assets.Companies())
	}
	emit := func(a db.Activity) { s.engine.emitActivity(t, a) }
	if n := hx.ResumeInterruptedDelegations(taskIDInt(t.ID), tsx, emit); n > 0 {
		log.Printf("[delegation-resume] task %s 自动重派 %d 个中断子代理", t.ID, n)
	}
	s.reofferPendingTaskNotifications(t)
}

// reofferPendingTaskNotifications re-delivers background completions whose
// hand-off previously failed (task paused / inbox full at finish time). The
// registry keeps them pending until a successful drain; without this pass a
// stranded completion only resurfaces when ANOTHER delegation finishes.
// Startup is the safe re-offer point: the loop just restarted, admission
// decides again (paused tasks still reject — the notes stay pending then).
func (s *Server) reofferPendingTaskNotifications(t *Task) {
	reg := delegation.Global.For(t.ID, s.delegationOutputDir(taskIDInt(t.ID)))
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
	if s.engine.NotifyDelegation(t, b.String()) {
		ids := make([]string, 0, len(notes))
		for _, n := range notes {
			ids = append(ids, n.TaskID)
		}
		reg.MarkNotified(ids...)
		reg.DrainNotifications()
		log.Printf("[delegation-resume] task %s 重新投递 %d 条此前未达的完成通知", t.ID, len(notes))
	}
}
