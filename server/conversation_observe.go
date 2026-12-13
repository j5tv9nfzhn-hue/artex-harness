package server

// Conversation observation surface: 轨迹 (trajectory). 检查点没有独立页面——
// 文件和消息的回滚合并在气泡回滚里（ADR-0011），快照仍由 openConversationTurn 拍。
//
// These reuse the exact HARNESS primitives tasks use — revisioned turns →
// replay.Run → trajectory.View — keyed by conversation. The data comes from
// conversation_activities (stamped with revision) and conversation_revisions.

import (
	"context"
	"net/http"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/replay"
	"github.com/Autumn-27/artex/harness/trajectory"
)

// conversationRun shares the complete paged loader with harness-gate.
func (s *Server) conversationRun(ctx context.Context, c *db.Conversation, from, to int64) (*replay.Run, error) {
	return replay.LoadConversation(ctx, s.m.pg, c.ID, from, to)
}

// conversationTrajectory serves GET /api/conversations/{id}/trajectory.
func (s *Server) conversationTrajectory(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	from := int64(atoiDefault(q.Get("from"), 0))
	to := int64(atoiDefault(q.Get("to"), 0))
	run, err := s.conversationRun(r.Context(), c, from, to)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	view := trajectory.Build(run)
	writeJSON(w, http.StatusOK, map[string]any{
		"view":            view,
		"system_versions": trajectory.SystemPromptVersions(run),
		"subagents":       trajectory.Subagents(run),
		"note":            "轨迹是对话各轮次活动的只读投影（与任务轨迹同源：revision 分轮）。未知 kind 一律保留。",
	})
}

// conversationReplay serves GET /api/conversations/{id}/replay?from=&to=&format=json|md.
func (s *Server) conversationReplay(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	from := int64(atoiDefault(q.Get("from"), 0))
	to := int64(atoiDefault(q.Get("to"), 0))
	run, err := s.conversationRun(r.Context(), c, from, to)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if q.Get("format") == "md" {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write([]byte(replay.RenderMarkdown(run)))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run": run, "markdown": replay.RenderMarkdown(run), "hash": run.Hash()})
}
