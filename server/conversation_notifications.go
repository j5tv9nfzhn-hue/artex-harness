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
	"encoding/json"
	"log"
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
	id, err := s.m.pg.RecordStandaloneFinding(ctx, in)
	if err != nil {
		return id, err
	}
	// 证据文本引用了本对话录制的请求时自动关联（失败只记日志，不影响上报）。
	s.autoBindFindingTraffic(ctx, in.ConversationID, id, in.Summary+"\n"+in.Evidence)
	return id, nil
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
	if s.conversationDeleting(id) {
		return false
	}
	c, err := s.m.pg.GetConversation(id)
	if err != nil || c == nil || c.Archived {
		return false
	}
	// Publish the durable user card before making the note consumable. No queue
	// lock crosses DB IO; if a boundary/teardown misses this arrival, the drain
	// below still delivers it with the exact card ID instead of guessing a row.
	activityID := s.appendDelegationNotice(c, text)
	s.convNoteMu.Lock()
	if s.convNotes == nil {
		s.convNotes = map[int64][]convNotice{}
	}
	s.convNotes[id] = append(s.convNotes[id], convNotice{Text: text, ActivityID: activityID})
	s.convNoteMu.Unlock()
	s.drainConvQueues(id)
	return true
}

// appendDelegationNotice writes the raw completion block as a user activity so
// the console can show the card immediately. Best-effort: a failed write is
// logged, and the in-turn / next-turn injection below still delivers the block
// to the model, so nothing is lost. Worker is the agent key (not "user"), the
// same lane a human bubble uses, so the transcript stays single-lane; the
// console keys the card off the `<task-notification>` prefix, not the worker.
func (s *Server) appendDelegationNotice(c *db.Conversation, text string) int64 {
	if s.m == nil || s.m.pg == nil || c == nil {
		return 0
	}
	id, err := s.m.pg.AppendConvActivityRev(c.ID, s.activeConvRevision(c.ID), db.Activity{
		Worker: c.AgentKey, Kind: "user", Summary: firstLine(text, 200), Detail: text,
		Metadata: (convTurnSource{Origin: "delegation"}).metadata(),
	})
	if err != nil {
		// A concurrent DELETE can win between the existence check and this
		// insert; the conversation is gone, so dropping the card is correct.
		if cur, checkErr := s.m.pg.GetConversation(c.ID); checkErr == nil && cur == nil {
			return 0
		}
		log.Printf("[conv %d] 记录子代理完成通知失败: %v", c.ID, err)
		return 0
	}
	// Keep the sidebar's recent-first ordering honest: a completion is activity.
	_ = s.m.pg.TouchConversation(c.ID)
	return id
}

type convNotice struct {
	Text       string
	ActivityID int64
}

func joinConvNotices(notes []convNotice) (string, []int64) {
	parts := make([]string, 0, len(notes))
	ids := make([]int64, 0, len(notes))
	for _, n := range notes {
		parts = append(parts, n.Text)
		if n.ActivityID > 0 {
			ids = append(ids, n.ActivityID)
		}
	}
	return strings.Join(parts, "\n"), ids
}

// takeConvNotes drains and returns the queued completion blocks for a
// conversation. Used by the in-turn injection (ChatAgent.pendingNotes): the SDK
// loop polls it at every tool-turn boundary, so a parent that is still working
// reacts to a finished subagent immediately instead of waiting for its own turn
// to end.
func (s *Server) takeConvNotes(id int64) []convNotice {
	s.convNoteMu.Lock()
	defer s.convNoteMu.Unlock()
	notes := s.convNotes[id]
	if len(notes) == 0 {
		return nil
	}
	delete(s.convNotes, id)
	return notes
}

// convSteer is one user instruction inserted while a turn is running.
// UserActivityID links the delivery ack back to the bubble the operator sent.
// Mode "interrupt" means the operator explicitly asked to abort the current
// generation: it must NOT be folded into the aborted turn — drainConvSteers
// starts a fresh turn with it instead.
type convSteer struct {
	Text           string
	UserActivityID int64
	Mode           string // "steer" | "interrupt"
}

// convSteerPreamble frames an inserted instruction as a NEW user requirement,
// not a completion report. Without the explicit framing the model tends to
// acknowledge the note and stop instead of folding it into the work.
const convSteerPreamble = "【用户插队指令】用户在你执行期间主动插入了下面的新要求，它的优先级高于当前计划。" +
	"先把要求纳入判断：需要时调整正在做的事与待办列表，然后继续推进；不要只回复“收到”，除非指令本身只是补充信息。\n\n"

func joinSteerTexts(steers []convSteer) string {
	parts := make([]string, 0, len(steers))
	for _, st := range steers {
		parts = append(parts, st.Text)
	}
	return strings.Join(parts, "\n\n")
}

func (s *Server) queueConvSteer(id int64, text string, activityID int64, mode string) {
	s.convNoteMu.Lock()
	if s.convSteers == nil {
		s.convSteers = map[int64][]convSteer{}
	}
	s.convSteers[id] = append(s.convSteers[id], convSteer{Text: text, UserActivityID: activityID, Mode: mode})
	s.convNoteMu.Unlock()
}

// takeConvSteers drains queued inserts. onlyMode "" takes every entry (fresh
// turn / interrupt path); "steer" takes only inline-safe inserts and leaves
// interrupt entries queued for the post-abort turn.
func (s *Server) takeConvSteers(id int64, onlyMode string) []convSteer {
	s.convNoteMu.Lock()
	defer s.convNoteMu.Unlock()
	all := s.convSteers[id]
	if len(all) == 0 {
		return nil
	}
	if onlyMode == "" {
		delete(s.convSteers, id)
		return all
	}
	var taken, kept []convSteer
	for _, st := range all {
		if st.Mode == onlyMode {
			taken = append(taken, st)
		} else {
			kept = append(kept, st)
		}
	}
	if len(kept) == 0 {
		delete(s.convSteers, id)
	} else {
		s.convSteers[id] = kept
	}
	return taken
}

// ackConvSteers writes the delivery point into the transcript. This is the
// "precise transition" evidence: which turn (revision) saw the instruction and
// whether it landed at a tool boundary or needed a fresh turn. Best-effort —
// a failed write is logged, never swallowed.
func steerSource(steers []convSteer) convTurnSource {
	src := convTurnSource{Origin: "steer", Steers: steers}
	for _, st := range steers {
		src.SourceActivityIDs = append(src.SourceActivityIDs, st.UserActivityID)
	}
	return src
}

func steerAckActivity(rev int64, steers []convSteer, boundary string) db.Activity {
	src := steerSource(steers)
	// Keep the original detail contract; metadata additionally links the input
	// rows and the actual consuming revision for clients that no longer parse it.
	detail, _ := json.Marshal(map[string]any{"ids": src.SourceActivityIDs, "boundary": boundary})
	var meta map[string]any
	_ = json.Unmarshal(src.metadata(), &meta)
	meta["boundary"], meta["revision"] = boundary, rev
	metadata, _ := json.Marshal(meta)
	summary := "插队指令已送达（工具边界），本轮已纳入执行"
	if boundary == "new-turn" {
		summary = "插队指令已作为新一轮执行"
	}
	return db.Activity{Revision: rev, Worker: "system", Kind: "steer_ack", Summary: summary, Detail: string(detail), Metadata: metadata}
}

func (s *Server) ackConvSteers(id, rev int64, steers []convSteer, boundary string) {
	if s.m == nil || s.m.pg == nil || len(steers) == 0 {
		return
	}
	if err := s.m.pg.LinkConvActivitySources(id, rev, steerSource(steers).SourceActivityIDs); err != nil {
		log.Printf("[conv %d] 关联插队轮次失败: %v", id, err)
	}
	if _, err := s.m.pg.AppendConvActivityRev(id, rev, steerAckActivity(rev, steers, boundary)); err != nil {
		log.Printf("[conv %d] 记录插队送达失败: %v", id, err)
	}
}

// convPendingNotes is the ChatAgent.pendingNotes resolver: user inserts first
// (highest priority), then completion notes. Empty when the conversation id
// cannot be parsed. The SDK joins the returned blocks into one user message and
// takes another turn, recording it for resume.
func (s *Server) convPendingNotes(sessionID string) []string {
	id, err := strconv.ParseInt(strings.TrimPrefix(strings.TrimSpace(sessionID), "conv-"), 10, 64)
	if err != nil || id <= 0 {
		return nil
	}
	var blocks []string
	if steers := s.takeConvSteers(id, "steer"); len(steers) > 0 {
		blocks = append(blocks, convSteerPreamble+joinSteerTexts(steers))
		s.ackConvSteers(id, s.activeConvRevision(id), steers, "tool-boundary")
	}
	if notes := s.takeConvNotes(id); len(notes) > 0 {
		joined, ids := joinConvNotices(notes)
		blocks = append(blocks, convWakePreamble+joined)
		s.ackConvNotices(id, s.activeConvRevision(id), ids)
	}
	return blocks
}

// ackConvNotices links a durable notification card to the running turn that
// actually consumed it; no extra user bubble is inserted by this bookkeeping.
func (s *Server) ackConvNotices(id, rev int64, ids []int64) {
	if s.m == nil || s.m.pg == nil || len(ids) == 0 {
		return
	}
	if err := s.m.pg.LinkConvActivitySources(id, rev, ids); err != nil {
		log.Printf("[conv %d] 关联通知轮次失败: %v", id, err)
	}
	src := convTurnSource{Origin: "delegation", SourceActivityIDs: ids, Reason: "tool-boundary"}
	if _, err := s.m.pg.AppendConvActivityRev(id, rev, db.Activity{
		Worker: "system", Kind: "delegation_ack", Summary: "子代理通知已送达（工具边界）", Metadata: src.metadata(),
	}); err != nil {
		log.Printf("[conv %d] 记录通知送达失败: %v", id, err)
	}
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
		// A turn is running; its in-turn PendingNotes poll will pick the queue up
		// at the next tool-turn boundary (see takeConvNotes). If that turn ends
		// first, runConversationTurn calls this again after clearing chatBusy.
		return
	}
	notes := s.takeConvNotes(id)
	if len(notes) == 0 {
		s.releaseConversation(id)
		return
	}
	c, err := s.m.pg.GetConversation(id)
	if err != nil || c == nil || c.Archived {
		s.releaseConversation(id)
		return
	}
	joined, sourceIDs := joinConvNotices(notes)
	// The transcript bubble was already written when the block arrived (see
	// appendDelegationNotice); this path only starts the follow-up turn. The
	// model gets the block behind a 「继续推进」 preamble — a bare XML block
	// delivered in a user's voice makes the model thank-and-stop.
	msg := convWakePreamble + joined
	_ = s.m.pg.TouchConversation(c.ID)
	s.runConversation(c, msg, s.convBusyKey(c.ID), convTurnSource{
		Origin: "delegation", SourceActivityIDs: sourceIDs, ReviewText: joined,
	})
}

// clearConversationNotes drops undeliverable blocks for a deleted or archived
// conversation.
func (s *Server) clearConversationNotes(id int64) {
	s.convNoteMu.Lock()
	delete(s.convNotes, id)
	delete(s.convSteers, id)
	s.convNoteMu.Unlock()
}

// drainConvQueues is the post-turn drain: user inserts first (they are the
// operator's correction and deserve a fresh turn if the boundary was missed),
// then delegation completions.
func (s *Server) drainConvQueues(id int64) {
	if s.drainConvSteers(id) {
		return
	}
	s.drainConvNotifications(id)
}

// drainConvSteers starts a new turn when inserts are queued and no turn is
// running. Returns true when it consumed the queue. When a turn IS running the
// reservation fails and that turn's PendingNotes poll picks the inserts up at
// its next tool boundary instead.
func (s *Server) drainConvSteers(id int64) bool {
	if s.ctx != nil && s.ctx.Err() != nil {
		return false
	}
	if !s.reserveConversation(id) {
		return false
	}
	steers := s.takeConvSteers(id, "")
	if len(steers) == 0 {
		s.releaseConversation(id)
		return false
	}
	c, err := s.m.pg.GetConversation(id)
	if err != nil || c == nil || c.Archived {
		s.releaseConversation(id)
		log.Printf("[conv %d] 丢弃 %d 条插队指令：会话不存在或已归档", id, len(steers))
		return false
	}
	joined := joinSteerTexts(steers)
	_ = s.m.pg.TouchConversation(c.ID)
	// The human bubble was written at insert time; this turn only runs the
	// instruction. Pass the text as the draft label so the live preview matches.
	src := steerSource(steers)
	src.ReviewText = joined
	s.runConversation(c, joined, s.convBusyKey(c.ID), src)
	return true
}

// markConversationDeleting suppresses completion notifications while the
// conversation row is being removed. Cleared by the delete handler after the
// DELETE commits; a notification that already passed the check is still
// dropped by appendDelegationNotice's post-error existence check.
func (s *Server) markConversationDeleting(id int64, deleting bool) {
	s.convNoteMu.Lock()
	defer s.convNoteMu.Unlock()
	if s.convDeleting == nil {
		s.convDeleting = map[int64]bool{}
	}
	if deleting {
		s.convDeleting[id] = true
	} else {
		delete(s.convDeleting, id)
	}
}

func (s *Server) conversationDeleting(id int64) bool {
	s.convNoteMu.Lock()
	defer s.convNoteMu.Unlock()
	return s.convDeleting[id]
}
