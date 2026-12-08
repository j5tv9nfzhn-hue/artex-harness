package server

// Delegation API (Sprint 3).
//
//	POST /api/harness/delegations/{id}/{did}/stop — stop a running background run
//
// (The two read endpoints, GET /api/harness/delegations/{id} and
// GET /api/harness/delegations/{id}/{did}, were deleted in S6-TRIM round 2:
// the console reads delegations from GET /api/harness/workers/{id} instead.)
//
// The authoritative source is delegation.Global (one in-process registry per
// task, shared by the runtime that spawns the run and this handler that reports
// it). activity pairing is the fallback for delegations started before this
// feature existed, so historical tasks still show their Agent tool calls.

import (
	"context"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/harness/delegation"
)

func (s *Server) delegationRegistry(taskID string) *delegation.Registry {
	id, _ := strconv.ParseInt(taskID, 10, 64)
	return delegation.Global.For(taskID, s.delegationOutputDir(id))
}

func (s *Server) delegationOutputDir(taskID int64) string {
	return filepath.Join(s.m.dir, "delegations", strconv.FormatInt(taskID, 10))
}

// conversationDelegationRegistry is the conversation-side registry: keyed by
// "conv-<id>" and stored under delegations/conv-<id>, so it can never collide
// with a task id that happens to share the number.
func (s *Server) conversationDelegationRegistry(convID int64) *delegation.Registry {
	key := s.convBusyKey(convID)
	return delegation.Global.For(key, filepath.Join(s.m.dir, "delegations", key))
}

// registryForScope resolves a conversation id to its delegation registry.
// (Task registries died with the task runtime in ADR-0007; numeric collisions
// with historical task ids can no longer leak the wrong scope.)
func (s *Server) registryForScope(idStr string) (*delegation.Registry, bool) {
	if id, err := strconv.ParseInt(idStr, 10, 64); err == nil {
		if c, _ := s.m.pg.GetConversation(id); c != nil {
			return s.conversationDelegationRegistry(id), true
		}
	}
	return nil, false
}

// settingDelegationRetentionHours is how long a finished background delegation's
// isolated scratch directory is kept. 0 disables the sweep. The result body and
// the registry record are kept regardless — only the directory goes.
const settingDelegationRetentionHours = "harness_delegation_retention_hours"

const defaultDelegationRetention = 72 * time.Hour

// delegationRetention reads the retention window. Missing/zero means "sweep
// disabled" only when the operator explicitly set 0; an absent setting uses the
// 72h default so a stock install does not accumulate directories forever.
func (s *Server) delegationRetention() time.Duration {
	if s.m == nil || s.m.pg == nil {
		return defaultDelegationRetention
	}
	raw := s.m.pg.GetInt(settingDelegationRetentionHours, int(defaultDelegationRetention/time.Hour))
	if raw <= 0 {
		return 0
	}
	return time.Duration(raw) * time.Hour
}

// startDelegationGC runs the delegation retention sweep (Sprint 3 listed
// "isolated directories have no TTL" as a known gap). Hourly is enough: the
// window is measured in days.
func (s *Server) startDelegationGC(ctx context.Context) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			win := s.delegationRetention()
			if win <= 0 {
				continue
			}
			if n := delegation.Global.SweepAll(time.Now(), win); n > 0 {
				log.Printf("[delegation] 回收 %d 个过期委派目录（保留 %s）", n, win)
			}
		}
	}
}

func (s *Server) harnessDelegationStop(w http.ResponseWriter, r *http.Request) {
	reg, ok := s.registryForScope(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "task or conversation not found")
		return
	}
	killed := reg.Kill(r.PathValue("did"))
	if !killed {
		writeErr(w, http.StatusBadRequest, "委派已结束或不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"stopped": r.PathValue("did")})
}

// activeDelegations is part of the shutdown drain condition. A subagent context
// is deliberately detached from its parent, so the parent's LLM counter alone
// cannot tell us the process is quiet.
func activeDelegations() bool { return delegation.Global.RunningCount() > 0 }

// CancelAllDelegations is called after the bounded drain window expires. It is
// the only cancel signal a detached subagent can receive from process shutdown.
func CancelAllDelegations() int { return delegation.Global.KillAll() }
