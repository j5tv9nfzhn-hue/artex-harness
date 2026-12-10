package server

// Conversation turns: the conversation is the task, so a chat turn gets the same
// revision + workspace-snapshot machinery HARNESS tasks use. This is the seam
// that makes 轨迹 / 回放 real for conversations; the same snapshot is the file
// half of turn rollback (ADR-0011), not an independent checkpoint view.

import (
	"context"
	"log"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/checkpoint"
)

// conversationCheckpointStore snapshots the conversation's session workspace
// (<data>/sessions/conv-<id>), the same directory the agent's tools write into.
func (s *Server) conversationCheckpointStore(convID int64) *checkpoint.Store {
	return checkpoint.New(s.conversationWorkspace(convID), "")
}

// openConversationTurn allocates the next revision for the conversation, records
// the boundary, and captures a pre-turn workspace snapshot (best effort). It
// returns 0 on any failure — a missing revision only degrades replay fidelity and
// must never stop the chat turn.
func (s *Server) openConversationTurn(c *db.Conversation, msg string) int64 {
	if c == nil || s.m == nil || s.m.pg == nil {
		return 0
	}
	summary := firstLine(msg, 200)
	rev, err := s.m.pg.NextConversationRevision(context.Background(), c.ID, db.TurnHarness, "chat", summary)
	if err != nil {
		log.Printf("[conv %d] 记录轮次失败: %v", c.ID, err)
		return 0
	}
	if rev > 0 {
		// Snapshot BEFORE the turn writes anything, so the checkpoint is a true
		// "state before this round" restore point.
		if _, err := s.conversationCheckpointStore(c.ID).Capture(rev, time.Now()); err != nil {
			log.Printf("[conv %d] rev=%d 快照失败: %v", c.ID, rev, err)
		}
	}
	return rev
}
