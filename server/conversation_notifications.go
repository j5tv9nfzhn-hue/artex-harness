package server

// Background-subagent completion delivery for conversations.
//
// A child runs detached from the parent turn. If the parent is idle it starts a
// new turn immediately; if a turn is running the block is queued and delivered
// once that turn rests. This is the "subagent running must not block the main
// agent" contract: dispatch returns at once, the parent keeps working, and the
// result arrives as the next user message rather than a blocking poll.

import (
	"context"
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// listConversationFindings backs the chat agent's list_findings tool.
func (s *Server) listConversationFindings(_ context.Context, convID int64) ([]*db.DBFinding, error) {
	return s.m.pg.ListConversationFindings(convID)
}

// recordConversationFinding stores a standalone finding (no task/exploration).
func (s *Server) recordConversationFinding(ctx context.Context, in db.RecordFindingInput) (int64, error) {
	return s.m.pg.RecordStandaloneFinding(ctx, in)
}

// notifyConversationDelegation is the ChatAgent callback. true means the block
// was accepted (queued or started); the registry may then drain it.
func (s *Server) notifyConversationDelegation(key, text string) bool {
	if s.m == nil || s.m.pg == nil || !strings.HasPrefix(key, "conv-") {
		return false
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(key, "conv-"), 10, 64)
	if err != nil || id <= 0 {
		return false
	}
	c, err := s.m.pg.GetConversation(id)
	if err != nil || c == nil || c.Archived {
		return false
	}
	s.convNoteMu.Lock()
	if s.convNotes == nil {
		s.convNotes = map[int64][]string{}
	}
	s.convNotes[id] = append(s.convNotes[id], text)
	s.convNoteMu.Unlock()
	s.drainConvNotifications(id)
	return true
}

// convWakePreamble 与任务侧 harnessWakePreamble 同义：通知到达即意味着
// 「回执已落地、继续干活」，而不是「汇报完毕可以收尾」。
const convWakePreamble = "后台子代理已完成。先读下面的通知（需要全文就读 output-file），把结果用到当前任务上；如果用户交办的事还没做完，立刻继续推进（自己做或再派子代理），不要只汇报这条通知就停下。\n\n"

// drainConvNotifications starts one turn containing every queued completion, or
// leaves them queued when the conversation is already busy. runConversationTurn
// calls it again after clearing chatBusy.
func (s *Server) drainConvNotifications(id int64) {
	if s.ctx != nil && s.ctx.Err() != nil {
		return
	}
	if !s.reserveConversation(id) {
		return
	}
	s.convNoteMu.Lock()
	notes := s.convNotes[id]
	delete(s.convNotes, id)
	s.convNoteMu.Unlock()
	if len(notes) == 0 {
		s.releaseConversation(id)
		return
	}
	c, err := s.m.pg.GetConversation(id)
	if err != nil || c == nil || c.Archived {
		s.releaseConversation(id)
		return
	}
	joined := strings.Join(notes, "\n")
	// 给通知加同一条「继续推进」前导（与任务侧 harnessWakePreamble 同义）：
	// 裸 XML 以用户口吻送达时模型天然只会致谢停下。气泡里存原文便于人读，
	// 模型轮次吃带前导的版本。
	msg := convWakePreamble + joined
	_, _ = s.m.pg.AppendConvActivity(c.ID, db.Activity{
		Worker: c.AgentKey, Kind: "user", Summary: firstLine(joined, 200), Detail: joined,
	})
	_ = s.m.pg.TouchConversation(c.ID)
	s.runConversation(c, msg, s.convBusyKey(c.ID), joined)
}

// clearConversationNotes drops undeliverable blocks for a deleted conversation.
func (s *Server) clearConversationNotes(id int64) {
	s.convNoteMu.Lock()
	delete(s.convNotes, id)
	s.convNoteMu.Unlock()
}
