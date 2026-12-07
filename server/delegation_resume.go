package server

import (
	"log"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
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
}
