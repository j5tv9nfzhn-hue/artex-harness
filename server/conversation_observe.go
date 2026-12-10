package server

// Conversation observation surface: 轨迹 (trajectory). 检查点没有独立页面——
// 文件和消息的回滚合并在气泡回滚里（ADR-0011），快照仍由 openConversationTurn 拍。
//
// These reuse the exact HARNESS primitives tasks use — revisioned turns →
// replay.Run → trajectory.View — keyed by conversation. The data comes from
// conversation_activities (stamped with revision) and conversation_revisions.

import (
	"net/http"
	"strconv"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/replay"
	"github.com/Autumn-27/artex/harness/trajectory"
)

// conversationRun rebuilds a replay.Run for a conversation over [from,to]
// revisions, mirroring replay.Load but reading conversation_activities.
func (s *Server) conversationRun(c *db.Conversation, from, to int64) (*replay.Run, error) {
	acts, err := s.m.pg.ConvActivityRevisions(c.ID, from, to, 5000)
	if err != nil {
		return nil, err
	}
	events := make([]replay.Event, 0, len(acts))
	for _, a := range acts {
		e := replay.Event{
			Revision: a.Revision, ActivityID: a.ID, Kind: a.Kind, Worker: a.Worker,
			Tool: a.Tool, ToolUseID: a.ToolUseID, Summary: a.Summary, Detail: a.Detail,
			IsError: a.IsError, At: a.CreatedAt,
		}
		if a.InputTokens != nil {
			e.InputTokens = *a.InputTokens
		}
		if a.OutputTokens != nil {
			e.OutputTokens = *a.OutputTokens
		}
		if a.CacheReadTokens != nil {
			e.CacheReadTokens = *a.CacheReadTokens
		}
		if a.CacheWriteTokens != nil {
			e.CacheWriteTokens = *a.CacheWriteTokens
		}
		events = append(events, e)
	}
	run := replay.Build(strconv.FormatInt(c.ID, 10), 0, events)
	run.From, run.To = from, to
	// Attach persisted turn boundaries (kind/summary) so each row group has a label.
	revs, err := s.m.pg.ListConvRevisions(c.ID, from-1, 1000)
	if err != nil {
		return nil, err
	}
	for _, rv := range revs {
		if to > 0 && rv.Revision > to {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, rv.CreatedAt)
		run.SetTurnMeta(rv.Revision, rv.TurnKind, rv.TurnRef, rv.Summary, at)
	}
	return run, nil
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
	run, err := s.conversationRun(c, from, to)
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
	run, err := s.conversationRun(c, from, to)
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
