package server

// Delegation listing for the console's subagent panel (conversation-scoped
// since ADR-0007 removed the task runtime): rows come from the shared
// delegation registry keyed by conversation. Plus safeJoin, used by the
// conversation workspace file endpoints.

import (
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Autumn-27/artex/harness/delegation"
)

// harnessWorkers lists a conversation's delegations and their outcome from
// the registry (the authoritative list under delegations/conv-<id>/).
func (s *Server) harnessWorkers(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "conversation not found")
		return
	}
	if c, _ := s.m.pg.GetConversation(id); c == nil {
		writeErr(w, http.StatusNotFound, "conversation not found")
		return
	}
	reg := s.conversationDelegationRegistry(id)
	recs := reg.List()
	idx := s.subagentIndexSession(s.convBusyKey(id))
	rows := make([]delegationRow, 0, len(recs))
	for _, rec := range recs {
		state := string(rec.Status)
		if state == string(delegation.StatusFailed) || state == string(delegation.StatusKilled) {
			state = "error"
		}
		agentID := rec.AgentID
		if agentID == "" {
			agentID = matchSubagent(idx, rec.Prompt, rec.StartedAt)
		}
		rows = append(rows, delegationRow{
			AgentType: rec.AgentType, Prompt: rec.Prompt, State: state,
			Result: rec.Result, StartedAt: rec.StartedAt, DurationMS: rec.DurationMS,
			AgentID: agentID, DelegationID: rec.ID, Background: rec.Background,
			Live: rec.Live, LiveTool: rec.LiveTool, LiveKind: rec.LiveKind,
			PendingNotes: reg.PendingNoteCount(rec.ID),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"delegations": rows})
}

func delegationState(s delegation.Status) string {
	switch s {
	case delegation.StatusDone:
		return "done"
	case delegation.StatusRunning:
		return "running"
	case delegation.StatusInterrupted:
		return "interrupted"
	default:
		return "error"
	}
}

// parseAgentSummary extracts (agent_type, prompt) from either summary shape:
//
//	"派发子代理 recon：<prompt>"                      (the readable wrapper emit)
//	`Agent {"agent_type":"recon","prompt":"<prompt>"}` (the raw tool_use row)
//
// Both exist for one call — the harness stream records the tool call, and the
// wrapper adds a readable line — so the panel must understand both.

func safeJoin(root, rel string) (string, bool) {
	root = filepath.Clean(root)
	if filepath.IsAbs(rel) {
		return "", false
	}
	abs := filepath.Clean(filepath.Join(root, rel))
	if abs != root && !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return "", false
	}
	return abs, true
}

// delegationRow is one Agent (subagent) dispatch, as surfaced to the console.
type delegationRow struct {
	ActivityID int64  `json:"activity_id"`
	AgentType  string `json:"agent_type"`
	Prompt     string `json:"prompt"`
	State      string `json:"state"` // running | done | error | interrupted
	Result     string `json:"result,omitempty"`
	// StartedAt / DurationMS let the sidebar show how long a delegation has been
	// running without the client having to reconstruct timestamps from the stream.
	StartedAt  time.Time `json:"started_at"`
	DurationMS int64     `json:"duration_ms"`
	// AgentID 是磁盘 sidechain 文件里的子代理 id；点开一次委派看它的明细要靠它。
	AgentID string `json:"agent_id,omitempty"`
	// DelegationID/Background come from the delegation registry: the
	// authoritative in-process state.
	DelegationID string `json:"delegation_id,omitempty"`
	Background   bool   `json:"background,omitempty"`
	// Live preview of a running child (registry-sourced), so the panel updates
	// without a page refresh: current text/thinking and the tool in flight.
	Live     string `json:"live,omitempty"`
	LiveTool string `json:"live_tool,omitempty"`
	LiveKind string `json:"live_kind,omitempty"`
	// PendingNotes counts user inserts queued for this child and not yet
	// delivered at a tool boundary (0 when nothing is waiting).
	PendingNotes int `json:"pending_notes,omitempty"`
}

// maxDiffFileBytes caps a single file read on the conversation workspace
// endpoints (shared with conversation_workspace.go).
const maxDiffFileBytes = 1 << 20 // 1 MiB per file
