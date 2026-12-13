package server

// Conversation turns: the conversation is the task, so a chat turn gets the same
// revision + workspace-snapshot machinery HARNESS tasks use. This is the seam
// that makes 轨迹 / 回放 real for conversations; the same snapshot is the file
// half of turn rollback (ADR-0011), not an independent checkpoint view.

import (
	"context"
	"encoding/json"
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

// convTurnSource is carried from the exact input write/queue drain, never inferred
// from the latest user row (which may be a concurrent steer or child notice).
// ReviewText preserves the pre-existing approval-review context separately from
// event provenance; synthetic prompts must not acquire a human label by accident.
type convTurnSource struct {
	Origin            string
	Reason            string
	SourceActivityIDs []int64
	Steers            []convSteer
	ReviewText        string
}

func (src convTurnSource) metadata() json.RawMessage {
	origin := src.Origin
	if origin == "" {
		origin = "system"
	}
	ids := make([]int64, 0, len(src.SourceActivityIDs))
	seen := map[int64]bool{}
	for _, id := range src.SourceActivityIDs {
		if id > 0 && !seen[id] {
			ids = append(ids, id)
			seen[id] = true
		}
	}
	m := map[string]any{"origin": origin, "source_activity_ids": ids}
	if src.Reason != "" {
		m["reason"] = src.Reason
	}
	data, _ := json.Marshal(m)
	return data
}

// activeConvRevision reports only the currently running turn, not the last DB
// revision while idle. Thus an input arriving between runs stays unassigned until
// its explicitly sourced next turn opens.
func (s *Server) activeConvRevision(id int64) int64 {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	return s.chatPreviewRuns[id].Revision
}

func turnStartedActivity(src convTurnSource, msg string) db.Activity {
	return db.Activity{Worker: "system", Kind: "turn_started", Summary: firstLine(msg, 200), Metadata: src.metadata()}
}

type conversationTurnRecorder interface {
	NextConversationRevision(context.Context, int64, string, string, string) (int64, error)
	LinkConvActivitySources(int64, int64, []int64) error
	AppendConvActivityRev(int64, int64, db.Activity) (int64, error)
}

// recordConversationTurn keeps source/boundary/ack ordering together. Only a
// failed allocation prevents bookkeeping; later write failures are logged and
// must not change whether or how the agent executes the already accepted input.
func recordConversationTurn(ctx context.Context, pg conversationTurnRecorder, id int64, msg string, src convTurnSource) (int64, error) {
	rev, err := pg.NextConversationRevision(ctx, id, db.TurnHarness, "chat", firstLine(msg, 200))
	if err != nil || rev <= 0 {
		return rev, err
	}
	if err := pg.LinkConvActivitySources(id, rev, src.SourceActivityIDs); err != nil {
		log.Printf("[conv %d] rev=%d 关联输入失败: %v", id, rev, err)
	}
	started := turnStartedActivity(src, msg)
	started.Revision = rev
	if _, err := pg.AppendConvActivityRev(id, rev, started); err != nil {
		log.Printf("[conv %d] rev=%d 记录 turn_started 失败: %v", id, rev, err)
	}
	// A pre-launch ack would be stamped with the interrupted/previous revision.
	if len(src.Steers) > 0 {
		if _, err := pg.AppendConvActivityRev(id, rev, steerAckActivity(rev, src.Steers, "new-turn")); err != nil {
			log.Printf("[conv %d] rev=%d 记录插队送达失败: %v", id, rev, err)
		}
	}
	return rev, nil
}

// openConversationTurn allocates the next revision for the conversation, records
// the boundary, and captures a pre-turn workspace snapshot (best effort). It
// returns 0 on any failure — a missing revision only degrades replay fidelity and
// must never stop the chat turn.
func (s *Server) openConversationTurn(c *db.Conversation, msg string, src convTurnSource) int64 {
	if c == nil || s.m == nil || s.m.pg == nil {
		return 0
	}
	rev, err := recordConversationTurn(context.Background(), s.m.pg, c.ID, msg, src)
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
