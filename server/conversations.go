package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/Autumn-27/artex/sidequestion"
)

const (
	maxConversationRequestBytes  = 64 << 10
	maxConversationAgentKeyRunes = 120
	maxConversationTitleRunes    = 200
)

func decodeConversationRequest(w http.ResponseWriter, r *http.Request, value any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxConversationRequestBytes)
	if err := decode(r, value); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求正文过大")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return false
	}
	return true
}

// ---------- conversations (chat page) ----------
//
// A conversation is a ChatGPT-style thread bound to an agent key, independent of
// the pentest task graph. Turns run on ChatAgent; steps persist to
// conversation_activities and the browser POLLS ?since=cursor for live updates
// (no per-conversation SSE broadcaster needed).

type conversationListItem struct {
	*db.Conversation
	Running bool `json:"running"`
}

func (s *Server) pgListConversations(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	cs, err := pg.ListConversations()
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	items := make([]conversationListItem, 0, len(cs))
	s.chatMu.Lock()
	for _, c := range cs {
		items = append(items, conversationListItem{Conversation: c, Running: s.chatBusy[s.convBusyKey(c.ID)]})
	}
	s.chatMu.Unlock()
	writeJSON(w, 200, map[string]any{"conversations": items})
}

func (s *Server) pgCreateConversation(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var req struct {
		AgentKey     string `json:"agent_key"`
		Title        string `json:"title"`
		LLMProfileID *int64 `json:"llm_profile_id"`
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	req.AgentKey = strings.TrimSpace(req.AgentKey)
	if req.AgentKey == "" {
		writeErr(w, 400, "agent_key 不能为空")
		return
	}
	if utf8.RuneCountInString(req.AgentKey) > maxConversationAgentKeyRunes {
		writeErr(w, 400, fmt.Sprintf("agent_key 最多 %d 个字符", maxConversationAgentKeyRunes))
		return
	}
	a, err := pg.GetAgentByKey(req.AgentKey)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if a == nil {
		writeErr(w, 404, "agent 不存在")
		return
	}
	if req.LLMProfileID != nil {
		if _, ok := s.loadProfileConfig(*req.LLMProfileID); !ok {
			writeErr(w, 400, "指定的 LLM 配置不存在或未设置 API Key")
			return
		}
	}
	title := strings.TrimSpace(req.Title)
	if title == "" {
		title = "新对话"
	}
	if utf8.RuneCountInString(title) > maxConversationTitleRunes {
		writeErr(w, 400, fmt.Sprintf("标题最多 %d 个字符", maxConversationTitleRunes))
		return
	}
	c, err := pg.CreateConversation(req.AgentKey, title, req.LLMProfileID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, c)
}

func (s *Server) pgUpdateConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		LLMProfileID *int64 `json:"llm_profile_id"` // null clears the override
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	if req.LLMProfileID != nil {
		if _, ok := s.loadProfileConfig(*req.LLMProfileID); !ok {
			writeErr(w, 400, "指定的 LLM 配置不存在或未设置 API Key")
			return
		}
	}
	if err := pg.UpdateConversationProfile(c.ID, req.LLMProfileID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	// 换模型时清掉其不支持的残留思考档位（否则 tunedProvider 会把上个模型的
	// 档位发给新端点）。目录未知或档位在列则保留。
	if req.LLMProfileID != nil && c.ReasoningEffort != "" {
		if p, perr := pg.ProfileByID(*req.LLMProfileID); perr == nil && p != nil {
			if entry, _, known := lookupModelCatalog(p.Model); known && len(entry.ReasoningEfforts) > 0 {
				supported := false
				for _, o := range entry.ReasoningEfforts {
					if o == c.ReasoningEffort {
						supported = true
						break
					}
				}
				if !supported {
					empty := ""
					_, _ = pg.UpdateConversation(c.ID, db.ConversationPatch{ReasoningEffort: &empty})
				}
			}
		}
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// convByID resolves the {id} path value to a conversation (404 if absent).
func (s *Server) convByID(w http.ResponseWriter, r *http.Request) (*db.DB, *db.Conversation, bool) {
	pg := s.pg(w)
	if pg == nil {
		return nil, nil, false
	}
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, 400, "bad conversation id")
		return nil, nil, false
	}
	c, err := pg.GetConversation(id)
	if err != nil {
		writeErr(w, 500, err.Error())
		return nil, nil, false
	}
	if c == nil {
		writeErr(w, 404, "conversation not found")
		return nil, nil, false
	}
	return pg, c, true
}

// validReasoningEffort accepts an empty value (follow the profile) plus the
// effort strings the provider adapters understand. Rejecting junk here keeps a
// bad PATCH from surfacing as a provider 400 on the next turn.
func validReasoningEffort(v string) bool {
	switch v {
	case "", "minimal", "low", "medium", "high", "xhigh", "max":
		return true
	default:
		return false
	}
}

func (s *Server) pgRenameConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Title           *string `json:"title"`
		Pinned          *bool   `json:"pinned"`
		Archived        *bool   `json:"archived"`
		ThinkingType    *string `json:"thinking_type"`
		ReasoningEffort *string `json:"reasoning_effort"`
	}
	if !decodeConversationRequest(w, r, &req) {
		return
	}
	if req.Title == nil && req.Pinned == nil && req.Archived == nil &&
		req.ThinkingType == nil && req.ReasoningEffort == nil {
		writeErr(w, 400, "至少需要提供 title、pinned、archived、thinking_type 或 reasoning_effort")
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" {
			writeErr(w, 400, "标题不能为空")
			return
		}
		if utf8.RuneCountInString(title) > maxConversationTitleRunes {
			writeErr(w, 400, fmt.Sprintf("标题最多 %d 个字符", maxConversationTitleRunes))
			return
		}
		req.Title = &title
	}
	if req.ThinkingType != nil {
		thinking := strings.TrimSpace(*req.ThinkingType)
		req.ThinkingType = &thinking
	}
	if req.ReasoningEffort != nil {
		effort := strings.TrimSpace(*req.ReasoningEffort)
		if !validReasoningEffort(effort) {
			writeErr(w, 400, "reasoning_effort 只能是空串、minimal、low、medium、high、xhigh 或 max")
			return
		}
		req.ReasoningEffort = &effort
		// 档位必须为当前生效模型所支持（目录确知时校验；未知模型不拦，仅枚举校验）。
		if effort != "" {
			if eff := s.effectiveProfileForAgent(c.AgentKey, c.LLMProfileID); eff != nil {
				if p, perr := pg.ProfileByID(*eff); perr == nil && p != nil {
					if entry, _, known := lookupModelCatalog(p.Model); known && len(entry.ReasoningEfforts) > 0 {
						supported := false
						for _, o := range entry.ReasoningEfforts {
							if o == effort {
								supported = true
								break
							}
						}
						if !supported {
							writeErr(w, 400, fmt.Sprintf("模型 %s 不支持思考等级 %q（可选：%s，或留空跟随模型）", p.Model, effort, strings.Join(entry.ReasoningEfforts, "/")))
							return
						}
					}
				}
			}
		}
	}
	if req.Archived != nil {
		if !s.reserveConversation(c.ID) {
			writeErr(w, 409, "该会话正在运行或处理其他操作，请先停止并等待完成后再归档")
			return
		}
		defer s.releaseConversation(c.ID)
		// 归档会让对话从活动列表里消失，后台子代理同样变成无人可见、无人可停
		// 的孤儿；取消归档时不动它们。
		if *req.Archived && !c.Archived {
			s.cancelConversationDelegations(c.ID)
			// Queued inserts and completion notes are undeliverable while archived;
			// the visible user bubble / notice card is already in the transcript.
			s.clearConversationNotes(c.ID)
		}
	}
	updated, err := pg.UpdateConversation(c.ID, db.ConversationPatch{
		Title: req.Title, Pinned: req.Pinned, Archived: req.Archived,
		ThinkingType: req.ThinkingType, ReasoningEffort: req.ReasoningEffort,
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if updated == nil {
		writeErr(w, 404, "conversation not found")
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) pgDeleteConversation(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	// Suppress completion cards before cancelling/killing anything: the row is
	// about to disappear and a notification insert would race the DELETE.
	s.markConversationDeleting(c.ID, true)
	defer s.markConversationDeleting(c.ID, false)
	s.cancelConversation(c.ID)
	// Detached children must not outlive their conversation: once the row is
	// gone no harness endpoint can list or stop them any more.
	s.cancelConversationDelegations(c.ID)
	s.clearConversationNotes(c.ID)
	s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == c.ID })
	if err := pg.DeleteConversation(c.ID); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": c.ID})
}

const maxConversationDeleteBatch = 100

type conversationDeleteItem struct {
	ID    int64  `json:"id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

func (s *Server) cancelConversation(id int64) {
	busyKey := s.convBusyKey(id)
	s.chatMu.Lock()
	cancel := s.chatCancel[busyKey]
	s.chatMu.Unlock()
	if cancel != nil {
		cancel(agent.AbortChatStoppedByUser)
	}
}

// pgDeleteConversationsBatch deletes up to 100 selected conversations in one
// database statement. Missing ids are reported per item so a stale list does not
// hide what was actually removed.
func (s *Server) pgDeleteConversationsBatch(w http.ResponseWriter, r *http.Request) {
	pg := s.pg(w)
	if pg == nil {
		return
	}
	var request struct {
		IDs []int64 `json:"ids"`
	}
	if !decodeConversationRequest(w, r, &request) {
		return
	}
	ids := make([]int64, 0, len(request.IDs))
	seen := make(map[int64]struct{}, len(request.IDs))
	for _, id := range request.IDs {
		if id <= 0 {
			writeErr(w, http.StatusBadRequest, "对话 id 无效")
			return
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 || len(ids) > maxConversationDeleteBatch {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("ids 数量必须为 1-%d", maxConversationDeleteBatch))
		return
	}
	for _, id := range ids {
		s.markConversationDeleting(id, true)
	}
	defer func() {
		for _, id := range ids {
			s.markConversationDeleting(id, false)
		}
	}()
	for _, id := range ids {
		s.cancelConversation(id)
		s.cancelConversationDelegations(id)
		s.clearConversationNotes(id)
		s.cancelSideWhere(func(p sidequestion.Parent) bool { return p.ConversationID == id })
	}
	deleted, err := pg.DeleteConversations(ids)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	deletedSet := make(map[int64]struct{}, len(deleted))
	for _, id := range deleted {
		deletedSet[id] = struct{}{}
	}
	items := make([]conversationDeleteItem, 0, len(ids))
	for _, id := range ids {
		_, ok := deletedSet[id]
		item := conversationDeleteItem{ID: id, OK: ok}
		if !ok {
			item.Error = "conversation not found"
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (s *Server) convBusyKey(id int64) string { return "conv-" + strconv.FormatInt(id, 10) }

// pgConversationMessages returns steps after ?since=cursor plus whether a turn is
// still running (so the client knows to keep polling). Same item shape as the task
// activity stream, so the frontend transcript renderer is reused verbatim.
func (s *Server) pgConversationMessages(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	limit := atoiDefault(q.Get("limit"), 200)
	// Incremental tail: ?since=N returns steps after id N (ASC) — used by the live
	// poll and the post-send fetch. A generous cap so a burst is never dropped.
	if sv := q.Get("since"); sv != "" {
		since, _ := strconv.ParseInt(sv, 10, 64)
		var cursor int64
		items, running, draft, err := s.readConvMessageSnapshot(c.ID, func() ([]db.Activity, error) {
			rows, next, err := pg.ConvActivityList(c.ID, since, max(limit, 1000))
			cursor = next
			return rows, err
		})
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		fillConvDetails(pg, c.ID, items)
		writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor, "running": running, "hasMore": false, "draft": draft})
		return
	}

	// History page (reverse pagination): no ?since → the latest page; ?before=N →
	// the page of older steps ending before id N. hasMore lets the client stop
	// loading earlier history once the top of the thread is reached.
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	var hasMore bool
	items, running, draft, err := s.readConvMessageSnapshot(c.ID, func() ([]db.Activity, error) {
		rows, more, err := pg.ConvActivityPage(c.ID, before, limit)
		hasMore = more
		return rows, err
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	fillConvDetails(pg, c.ID, items)
	cursor := before
	if n := len(items); n > 0 {
		cursor = items[n-1].ID
	}
	writeJSON(w, 200, map[string]any{"items": activityDTOs(items), "cursor": cursor, "running": running, "hasMore": hasMore, "draft": draft})
}

type conversationDetailReader interface {
	ConvActivityDetail(convID, id int64) (string, error)
}

// fillConvDetails 给列表行补上正文。
//
// 列表查询只返回 Summary，而 Summary 是 firstLine(s, 400/200)——只有第一行且被截断。
// 聊天界面若只拿 Summary，每条回复都像是说了半句话；Detail 才是完整文本。
// 单个会话一页最多 200 条，正文体量可接受；真超大时仍可用 /messages/{seq} 单独取。
func fillConvDetails(pg conversationDetailReader, convID int64, items []db.Activity) {
	for i := range items {
		switch items[i].Kind {
		case "user", "text", "thinking", "result", "tool_use", "tool_result", "intercept_request", "permission_decision":
			if strings.TrimSpace(items[i].Detail) != "" {
				continue
			}
			if d, err := pg.ConvActivityDetail(convID, items[i].ID); err == nil && strings.TrimSpace(d) != "" {
				items[i].Detail = d
			}
		}
	}
}

// pgConversationMsgDetail lazily returns one step's full detail blob.
func (s *Server) pgConversationMsgDetail(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	seq, ok := pathInt(r, "seq")
	if !ok {
		writeErr(w, 400, "bad seq")
		return
	}
	detail, err := pg.ConvActivityDetail(c.ID, seq)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	writeJSON(w, 200, map[string]any{"detail": detail})
}

// pgStopConversation aborts the in-flight run for one conversation (manual stop —
// the run/stop button in the chat UI). It cancels only THIS session's agent run;
// the P3 trigger queue is untouched, so the agent's next queued fire still starts.
func (s *Server) pgStopConversation(w http.ResponseWriter, r *http.Request) {
	_, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	cancel := s.chatCancel[busyKey]
	s.chatMu.Unlock()
	if cancel == nil {
		writeJSON(w, 200, map[string]any{"status": "idle"}) // nothing running
		return
	}
	cancel(agent.AbortChatStoppedByUser)
	writeJSON(w, 200, map[string]any{"status": "stopping"})
}

// pgSendConversationMessage persists the human turn, then runs the agent in the
// background (steps stream to conversation_activities, polled by the client). One
// in-flight turn per conversation.
func (s *Server) pgSendConversationMessage(w http.ResponseWriter, r *http.Request) {
	pg, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Message     string           `json:"message"`
		Attachments []chatAttachment `json:"attachments,omitempty"` // 方式1 上传的文件(路径相对会话工作目录)
		// SubagentOpening is the confirm-mode popup answer for this send
		// (nil = no decision this turn). Consumed once by the turn.
		SubagentOpening *bool `json:"subagent_opening,omitempty"`
		// Insert marks a mid-turn insertion: "steer" delivers at the next
		// tool-turn boundary inside the running turn; "interrupt" additionally
		// aborts the current generation and runs the instruction as a fresh
		// turn. Empty = ordinary send (rejected with 409 while a turn runs).
		Insert string `json:"insert,omitempty"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" && len(req.Attachments) == 0 {
		writeErr(w, 400, "消息不能为空")
		return
	}
	agentMessage, ok := s.prepareChatMentionMessage(w, msg)
	if !ok {
		return
	}
	// Mid-turn insertion: accepted while a turn is running instead of 409. The
	// bubble is persisted now; delivery happens at the SDK boundary (steer) or
	// after aborting the current generation (interrupt). When no turn is running
	// the same path simply starts one, so a race at turn end loses nothing.
	if mode := strings.TrimSpace(req.Insert); mode != "" {
		if mode != "steer" && mode != "interrupt" {
			writeErr(w, http.StatusBadRequest, "insert 只能是 steer 或 interrupt")
			return
		}
		fresh, err := pg.GetConversation(c.ID)
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		if fresh == nil {
			writeErr(w, 404, "conversation not found")
			return
		}
		if fresh.Archived {
			writeErr(w, http.StatusConflict, "该会话已归档，请先恢复后再发送消息")
			return
		}
		if s.resolveChatAgent(fresh) == nil {
			writeErr(w, 503, s.chatUnavailableReason())
			return
		}
		s.insertConversationMessage(w, pg, fresh, msg, agentMessage, req.Attachments, mode)
		return
	}
	busyKey := s.convBusyKey(c.ID)
	if !s.reserveConversation(c.ID) {
		writeErr(w, 409, "该会话正在处理上一条消息或其他操作，请稍候")
		return
	}
	handedOff := false
	defer func() {
		if !handedOff {
			s.releaseConversation(c.ID)
		}
	}()
	// The operation reservation is taken under chatMu, just like archive/fork.
	// Re-read AFTER reserving: the earlier lookup may predate an archive commit.
	fresh, err := pg.GetConversation(c.ID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if fresh == nil {
		writeErr(w, 404, "conversation not found")
		return
	}
	c = fresh
	if c.Archived {
		writeErr(w, 409, "该会话已归档，请先恢复后再发送消息")
		return
	}
	if s.resolveChatAgent(c) == nil {
		writeErr(w, 503, s.chatUnavailableReason())
		return
	}

	// persist + float the human turn; auto-title the thread from the first message.
	// Worker is the agent key (not "user") so the transcript stays a single lane
	// (no worker chips) — the kind='user' already right-aligns it as a human bubble.
	// With attachments, Detail carries {text, attachments} JSON so the transcript
	// renders attachment cards; without, Detail is the full text (Summary is truncated,
	// so the transcript lazy-loads Detail to show the message untruncated).
	ua := userActivityWithAttachments(c.AgentKey, msg, req.Attachments)
	ua.Summary = firstLine(msg, 200)
	if ua.Detail == "" {
		ua.Detail = msg
	}
	ua.Metadata = (convTurnSource{Origin: "human"}).metadata()
	userActivityID, err := pg.AppendConvActivity(c.ID, ua)
	if err != nil {
		log.Printf("[conv %d] append user msg failed: %v", c.ID, err)
	}
	if c.Title == "" || c.Title == "新对话" {
		title := firstLine(msg, 40)
		if title == "" {
			title = "附件消息"
		}
		_ = pg.RenameConversation(c.ID, title)
		// 占位标题立刻可见（侧栏/页签不等 AI）；AI 标题异步生成后仅在标题
		// 仍为占位时替换，不覆盖期间的手动改名。开关见设置→运行开关。
		go s.ensureConversationTitle(context.WithoutCancel(r.Context()), c, msg, title)
	}
	_ = pg.TouchConversation(c.ID)
	if req.SubagentOpening != nil {
		s.openingMu.Lock()
		if s.openingFlags == nil {
			s.openingFlags = map[int64]bool{}
		}
		s.openingFlags[c.ID] = *req.SubagentOpening
		s.openingMu.Unlock()
	}

	// Append the uploaded files' ABSOLUTE paths so the ChatAgent opens them with its
	// Read/Bash tools. baseDir = the agent's per-session CWD (<workDir>/sessions/
	// conv-<id>/), matching chatUpload's landing dir and agent/chat.go's sessionWorkDir
	// — busyKey == convBusyKey(c.ID) == "conv-<id>" == that session id.
	baseDir := filepath.Join(s.m.dir, "sessions", busyKey)
	s.runConversation(c, composeAgentMessage(agentMessage, req.Attachments, baseDir), busyKey, convTurnSource{
		Origin: "human", SourceActivityIDs: []int64{userActivityID}, ReviewText: msg,
	})
	handedOff = true
	writeJSON(w, 202, map[string]any{"status": "accepted"})
}

// insertConversationMessage persists a mid-turn human bubble and queues the
// instruction. "steer" is delivered at the next tool boundary inside the
// running turn (zero interruption); "interrupt" aborts the current generation
// and runs the instruction as a fresh turn. If no turn is running the queued
// instruction starts one immediately, so an insert racing the end of a turn is
// never dropped.
func (s *Server) insertConversationMessage(w http.ResponseWriter, pg *db.DB, c *db.Conversation, original, agentMsg string, atts []chatAttachment, mode string) {
	busyKey := s.convBusyKey(c.ID)
	requested := mode
	var cancel context.CancelCauseFunc
	var unsafeTools []string

	// Decide the EFFECTIVE mode before persisting/queueing: a downgraded interrupt
	// is a steer and must enter the steer queue (takeConvSteers(id,"steer")), not
	// the interrupt lane. The operator's explicit interrupt may not kill a
	// side-effecting tool silently — same rule as Claude Code's interruptBehavior.
	if mode == "interrupt" {
		s.chatMu.Lock()
		cancel = s.chatCancel[busyKey]
		ca := s.chatRunning[busyKey]
		s.chatMu.Unlock()
		if cancel != nil {
			safe := false
			if ca != nil {
				safe, unsafeTools = ca.InterruptSafe(busyKey)
			} else {
				unsafeTools = []string{"当前工具"}
			}
			if !safe {
				log.Printf("[conv %d] 打断降级为插队：正在执行不可取消的工具 %v", c.ID, unsafeTools)
				mode = "steer"
			}
		}
	}

	ua := userActivityWithInsert(c.AgentKey, original, atts, mode)
	ua.Summary = firstLine(original, 200)
	ua.Metadata = (convTurnSource{Origin: "steer"}).metadata()
	activityID, err := pg.AppendConvActivityRev(c.ID, s.activeConvRevision(c.ID), ua)
	if err != nil {
		log.Printf("[conv %d] 记录插队消息失败: %v", c.ID, err)
		writeErr(w, 500, "记录插队消息失败："+err.Error())
		return
	}
	baseDir := filepath.Join(s.m.dir, "sessions", busyKey)
	note := composeAgentMessage(agentMsg, atts, baseDir)
	s.queueConvSteer(c.ID, note, activityID, mode)
	_ = pg.TouchConversation(c.ID)

	if mode == "interrupt" {
		if cancel != nil {
			// Every running tool is cancel-safe: discard the current generation.
			cancel(agent.AbortChatStoppedByUser)
		}
	} else if requested == "interrupt" {
		// Only reached when a running turn was downgraded.
		s.noteInterruptDowngrade(c.ID, activityID, unsafeTools)
	}
	// Idle (or a turn that ends between the check and here): run it now. While a
	// turn is running the reservation fails and that turn's boundary poll — or
	// its teardown drain — picks the instruction up.
	s.drainConvSteers(c.ID)

	resp := map[string]any{"status": "accepted", "mode": mode}
	if requested != mode {
		resp["requested_mode"] = requested
		resp["downgraded"] = true
		resp["running_tools"] = unsafeTools
		resp["reason"] = "正在执行不可安全取消的工具（" + strings.Join(unsafeTools, "、") + "）；已改为插队，将在其结束后送达"
	}
	writeJSON(w, http.StatusAccepted, resp)
}

// noteInterruptDowngrade records that an explicit interrupt was turned into a
// boundary steer because a non-cancel-safe tool was running. Visible in the
// transcript so the operator knows why the generation did not stop.
func (s *Server) noteInterruptDowngrade(convID, activityID int64, tools []string) {
	if s.m == nil || s.m.pg == nil {
		return
	}
	rev := s.activeConvRevision(convID)
	if _, err := s.m.pg.AppendConvActivityRev(convID, rev, db.Activity{
		Worker:   "system",
		Kind:     "steer_ack",
		Summary:  "立即打断已降级为插队：正在执行不可安全取消的工具（" + strings.Join(tools, ", ") + "），将在其结束后送达",
		Metadata: (convTurnSource{Origin: "steer", SourceActivityIDs: []int64{activityID}, Reason: "interrupt_downgraded"}).metadata(),
	}); err != nil {
		log.Printf("[conv %d] 记录打断降级失败: %v", convID, err)
	}
}

// runConversation runs ONE agent turn on a conversation in a background goroutine
// (each conversation is independent → parallel). Steps stream to
// conversation_activities. Shared by the chat HTTP handler and the P3 scheduler.
// busyKey clears when the run ends (best-effort in-flight marker).
func (s *Server) runConversation(c *db.Conversation, msg, busyKey string, src convTurnSource) {
	ctx, cancel := s.conversationRunContext(c.ID, busyKey)
	// Keep approval-review inputs unchanged; event origin is not evidence that a
	// synthetic prompt was a human request or that any approval was granted.
	if src.ReviewText != "" {
		ctx = intercept.WithReviewContext(ctx, "", intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: src.ReviewText})
	}
	go s.runConversationTurn(ctx, cancel, c, msg, busyKey, src)
}

// runConversationSync runs ONE agent turn on a conversation and BLOCKS until the
// run ends (clearing busyKey). runConversation wraps it in a goroutine for the
// fire-and-forget chat path; the P3 trigger queue calls it directly so it can wait
// for completion before starting the next queued fire for the same agent.
func (s *Server) runConversationSync(c *db.Conversation, msg, busyKey string, src convTurnSource) {
	ctx, cancel := s.conversationRunContext(c.ID, busyKey)
	s.runConversationTurn(ctx, cancel, c, msg, busyKey, src)
}

// resumeInterruptedConversations re-drives conversation turns that were in
// flight when the process died (hard kill / crash / drain timeout). Detection
// is durable: latest user activity with no result step after it (see
// db.UnansweredConversations). Two cases:
//   - turn never started (no agent steps): the transcript lacks the user
//     message, so re-send the ORIGINAL text from the activity detail;
//   - turn crashed mid-flight: the transcript already has the user message and
//     completed steps, so send a continuation instruction (re-sending the
//     original would duplicate it in the transcript).
//
// A visible system step explains the extra turn. Finding-retest conversations
// are excluded: they have their own sealed recovery (RecoverFindingRetests).
// Conversations without a resolvable agent right now are skipped (logged) —
// once a model is configured the next manual message resumes the transcript
// anyway, so nothing is silently lost, just not auto-driven.
func (s *Server) resumeInterruptedConversations() {
	if s.m == nil || s.m.pg == nil {
		return
	}
	turns, err := s.m.pg.UnansweredConversations()
	if err != nil {
		log.Printf("[conv-resume] 扫描未答对话失败: %v", err)
		return
	}
	for _, t := range turns {
		c, err := s.m.pg.GetConversation(t.ConversationID)
		if err != nil || c == nil {
			if err != nil {
				log.Printf("[conv-resume] conv %d 读取失败: %v", t.ConversationID, err)
			}
			continue
		}
		if c.Archived || c.AgentKey == db.FindingRetestAgentKey {
			continue
		}
		if s.resolveChatAgent(c) == nil {
			log.Printf("[conv-resume] conv %d 无可用模型，跳过自动续答（手动发消息仍会从 transcript 续上）", c.ID)
			continue
		}
		if !s.reserveConversation(c.ID) {
			continue // 启动期不应 busy；保守跳过避免与并发操作打架
		}
		msg := "继续刚才因服务重启中断的回答。保留已有上下文和已完成的工作，从中断处接着完成；不要重复已经做过的步骤。"
		if !t.HasSteps {
			detail, derr := s.m.pg.ConvActivityDetail(c.ID, t.UserActivityID)
			if derr == nil {
				if text := chatUserTextFromDetail(detail); text != "" {
					// A subagent completion card is also kind='user' (see
					// appendDelegationNotice). If the process died after the card was
					// written but before the follow-up turn produced a result, re-sending
					// the raw block would drop the 「继续推进」 framing and read as a human
					// turn. Re-add it so the resumed model still treats it as work.
					if strings.HasPrefix(strings.TrimSpace(text), "<task-notification>") {
						text = convWakePreamble + text
					}
					msg = text
				}
			}
		}
		src := convTurnSource{Origin: "system", Reason: "resume", SourceActivityIDs: []int64{t.UserActivityID}}
		if _, err := s.m.pg.AppendConvActivity(c.ID, db.Activity{
			Worker: "system", Kind: "text",
			Summary:  "（服务重启：上一轮在完成前中断，已自动继续）",
			Metadata: src.metadata(),
		}); err != nil {
			log.Printf("[conv-resume] conv %d 写续答说明失败: %v", c.ID, err)
		}
		log.Printf("[conv-resume] conv %d 自动继续未答轮次（steps=%v）", c.ID, t.HasSteps)
		s.runConversation(c, msg, s.convBusyKey(c.ID), src)
	}
}

// resumeInterruptedConversationDelegations relaunches background subagents of
// conversations that were running when the process died. The delegation
// journals live under <data>/delegations/conv-<id>/; scan those keys (the
// registry itself is lazy per key). Conversations without a resolvable agent
// are skipped — their records stay interrupted for the next startup.
func (s *Server) resumeInterruptedConversationDelegations() {
	if s.m == nil || s.m.pg == nil {
		return
	}
	entries, err := os.ReadDir(filepath.Join(s.m.dir, "delegations"))
	if err != nil {
		return // 没跑过任何委派：目录尚不存在是正常状态
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !strings.HasPrefix(name, "conv-") {
			continue
		}
		id, perr := strconv.ParseInt(strings.TrimPrefix(name, "conv-"), 10, 64)
		if perr != nil || id <= 0 {
			continue
		}
		c, err := s.m.pg.GetConversation(id)
		if err != nil || c == nil || c.Archived || c.AgentKey == db.FindingRetestAgentKey {
			continue
		}
		ca := s.resolveChatAgent(c)
		if ca == nil {
			continue
		}
		if n := ca.ResumeInterruptedDelegationsForConversation(id); n > 0 {
			log.Printf("[delegation-resume] conv %d 自动重派 %d 个中断子代理", id, n)
		}
		// 此前送达失败/重启丢失的完成通知（内存队列重启即失，注册表 pending
		// 还在）：重新经通知入口投递，成功才 drain（与任务侧同一语义）。
		reg := s.conversationDelegationRegistry(id)
		if notes := reg.PeekNotifications(); len(notes) > 0 {
			var b strings.Builder
			for i, n := range notes {
				if i > 0 {
					b.WriteString("\n")
				}
				b.WriteString(n.String())
			}
			if s.notifyConversationDelegation(name, b.String()) {
				ids := make([]string, 0, len(notes))
				for _, n := range notes {
					ids = append(ids, n.TaskID)
				}
				reg.MarkNotified(ids...)
				reg.DrainNotifications()
				log.Printf("[delegation-resume] conv %d 重新投递 %d 条此前未达的完成通知", id, len(notes))
			}
		}
	}
}

// chatUserTextFromDetail extracts the plain human text from a user activity's
// detail blob (either raw text, or the {text, attachments} JSON form).
func chatUserTextFromDetail(detail string) string {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return ""
	}
	if strings.HasPrefix(detail, "{") {
		var blob struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal([]byte(detail), &blob); err == nil && strings.TrimSpace(blob.Text) != "" {
			return blob.Text
		}
		return ""
	}
	return detail
}

// Register cancellation before returning 202, so an immediate stop/delete cannot
// miss a background goroutine which has not started yet.
func (s *Server) conversationRunContext(id int64, busyKey string) (context.Context, context.CancelCauseFunc) {
	// Per-run cancellable context so a manual stop (pgStopConversation) can abort
	// just this session. Registered under chatMu so the stop handler can find it.
	ctx, cancel := context.WithCancelCause(intercept.WithConvID(s.ctx, id))
	s.chatMu.Lock()
	s.chatCancel[busyKey] = cancel
	s.chatMu.Unlock()
	return ctx, cancel
}

func (s *Server) runConversationTurn(ctx context.Context, cancel context.CancelCauseFunc, c *db.Conversation, msg, busyKey string, src convTurnSource) {
	defer func() {
		cancel(agent.AbortChatTurnFinished)
		s.chatMu.Lock()
		delete(s.chatBusy, busyKey)
		delete(s.chatCancel, busyKey)
		delete(s.chatRunning, busyKey)
		delete(s.chatDraft, c.ID)
		delete(s.chatPreviewRuns, c.ID)
		s.chatMu.Unlock()
		// Deliver queued user inserts first, then background-subagent
		// completions that arrived mid-turn.
		s.drainConvQueues(c.ID)
	}()
	// Opening-dispatch policy (ADR-0008): consume the one-shot confirm answer
	// from the send request; the off setting suppresses delegation entirely.
	// ChatStream enforces by withholding the Agent tool when deny/off.
	{
		s.openingMu.Lock()
		flag, hasFlag := s.openingFlags[c.ID]
		if hasFlag {
			delete(s.openingFlags, c.ID)
		}
		s.openingMu.Unlock()
		switch {
		case s.m != nil && s.m.SubagentOpeningMode() == "off":
			ctx = agent.WithSubagentOpening(ctx, false)
		case hasFlag:
			ctx = agent.WithSubagentOpening(ctx, flag)
		case s.m != nil && s.m.SubagentOpeningMode() == "auto":
			// 首轮自动强化：对话的第一条用户消息即按开局派发处理（spec 注入，
			// 工具面不变，模型仍按判据决定是否真派）。判定成本：数一次 user 行。
			if n, err := s.m.pg.ConvUserActivityCount(c.ID); err == nil && n <= 1 {
				ctx = agent.WithSubagentOpening(ctx, true)
			}
		}
	}
	// Only the first turn executes a historical retest. Follow-up conversation
	// turns may explain the sealed result; the result tool refuses to overwrite it.
	finishStatus, finishReason := "failed", "复测未能启动"
	if c.AgentKey == db.FindingRetestAgentKey {
		// Read without the run cancellation so an immediate stop still seals pending.
		r, err := s.m.pg.FindingRetestForConversation(context.Background(), c.ID)
		if err != nil {
			// The sealing defer below needs r.ID, which we do not have here. Seal by
			// conversation instead, otherwise the row stays 'pending' forever.
			log.Printf("[conv %d] load retest: %v", c.ID, err)
			if err := s.m.pg.FailPendingRetestForConversation(c.ID, "复测状态读取失败，请重新发起"); err != nil {
				log.Printf("[conv %d] seal retest: %v", c.ID, err)
			}
			return
		}
		if r != nil && r.Status == "pending" {
			defer func() {
				if ctx.Err() != nil {
					finishStatus, finishReason = "stopped", "复测已停止或服务已关闭"
				}
				s.finishRetest(r.ID, finishStatus, finishReason)
			}()
			if ctx.Err() != nil {
				return
			}
			started, err := s.m.pg.StartFindingRetest(ctx, r.ID)
			if err != nil {
				finishReason = err.Error()
				return
			}
			if !started {
				return
			}
		}
	}
	if ctx.Err() != nil {
		return
	}
	// precedence: the conversation agent's own binding → this conversation's pin → global.
	// The conversation's own depth override is applied on top of that resolution.
	ca := s.chatAgentForConversation(c)
	if ca == nil {
		finishReason = s.chatUnavailableReason()
		return
	}
	// Publish the exact runner serving this turn so an interrupt can inspect its
	// live tool set (the per-depth tuned instance is not the shared one).
	s.chatMu.Lock()
	if s.chatRunning == nil {
		s.chatRunning = map[string]interruptInspector{}
	}
	s.chatRunning[busyKey] = ca
	s.chatMu.Unlock()
	// Attribute every LLM call in this turn (subagents inherit the context) to
	// this conversation in the always-on llm_usage ledger. Without it task_id is
	// empty and per-conversation cost/latency is unrecoverable.
	ctx = llmrec.WithTaskID(ctx, busyKey)
	pg := s.m.pg
	maxTurns := s.agentMaxTurns(c.AgentKey)
	// No wall-clock budget: the turn ends when the model finishes, the operator
	// stops it, or the process shuts down. (ADR-0013 的插队依赖这个前提——不因
	// 定时器在工具执行中砍断，否则会合成 "tool execution interrupted"。)
	webSearch := false
	if a, err := pg.GetAgentByKey(c.AgentKey); err == nil && a != nil {
		webSearch = a.WebSearch
	}
	sessionID := s.convBusyKey(c.ID) // "conv-<id>" transcript session
	// Open a revisioned turn (same primitive HARNESS tasks use), snapshot the
	// session workspace for checkpoints, and stamp every activity of this turn
	// with its revision. This is what makes trajectory/replay/checkpoints work for
	// conversations — "the conversation is the task".
	turnRev := s.openConversationTurn(c, msg, src)
	runID := s.beginConvPreview(c.ID, turnRev)
	emit := func(rec db.Activity) {
		if len(rec.Metadata) == 0 {
			rec.Metadata = src.metadata()
		} else {
			var meta map[string]any
			if json.Unmarshal(rec.Metadata, &meta) == nil && meta != nil {
				meta["origin"] = src.Origin
				rec.Metadata, _ = json.Marshal(meta)
			}
		}
		if _, err := pg.AppendConvActivityRev(c.ID, turnRev, rec); err != nil {
			log.Printf("[conv %d] append activity failed: %v", c.ID, err)
		}
	}
	// On a manual stop ctx is cancelled; Chat already emits a clean "已手动停止"
	// step, so skip the raw-error entry — only surface genuine failures.
	onPreview := func(p agent.StreamPreview) { s.setConvDraft(c.ID, runID, p) }
	if _, err := ca.ChatStreamPreview(ctx, c.AgentKey, sessionID, msg, maxTurns, webSearch, emit, onPreview); err != nil {
		finishReason = err.Error()
		if ctx.Err() == nil {
			emit(db.Activity{Worker: c.AgentKey, Kind: "text", IsError: true,
				Summary: "（出错：" + err.Error() + "）", Detail: err.Error(),
				Metadata: json.RawMessage(`{"status":"failed","reason":"stream_error"}`)})
		}
	} else {
		finishStatus, finishReason = "completed", ""
	}
	_ = pg.TouchConversation(c.ID)
}

// triggerBehavior is an agent's cached P3 trigger post-processing策略 (see the
// agents table trigger_* columns). Read once per fire in StartTriggeredRun so the
// pump never touches the DB while holding queueMu.
type triggerBehavior struct {
	runMode     string // serial | parallel
	mergeMode   string // by_task | all | none (serial 用;parallel 忽略,每条各自一个会话)
	maxParallel int    // parallel 用的每 agent 并发上限;<=0=不限
}

// readTriggerBehavior loads an agent's策略, falling back to safe defaults
// (serial / all / 5) on any error or unknown enum value.
func (s *Server) readTriggerBehavior(agentKey string) triggerBehavior {
	b := triggerBehavior{runMode: "serial", mergeMode: "all", maxParallel: 5}
	if s.m.pg == nil {
		return b
	}
	a, err := s.m.pg.GetAgentByKey(agentKey)
	if err != nil || a == nil {
		return b
	}
	if a.TriggerRunMode == "parallel" {
		b.runMode = "parallel"
	}
	switch a.TriggerMergeMode {
	case "by_task", "all", "none":
		b.mergeMode = a.TriggerMergeMode
	}
	b.maxParallel = a.TriggerMaxParallel
	return b
}

// StartTriggeredRun enqueues a P3 trigger fire for agentKey and pumps the queue. The
// agent's策略 decides concurrency + merge: serial → run one at a time (optionally
// merging by task / all / none); parallel → run each fire in its own concurrent
// conversation up to trigger_max_parallel. Distinct agents always run concurrently.
func (s *Server) StartTriggeredRun(agentKey, title, message string, taskID int64, mergeable bool, taskDesc, taskGoal string) {
	if s.m.pg == nil || s.chatAgentRef() == nil {
		return
	}
	cfg := s.readTriggerBehavior(agentKey) // DB read BEFORE the lock (never under queueMu)
	s.queueMu.Lock()
	s.triggerCfg[agentKey] = cfg
	s.triggerQ[agentKey] = append(s.triggerQ[agentKey], triggeredRun{agentKey: agentKey, title: title, message: message, taskID: taskID, taskDesc: taskDesc, taskGoal: taskGoal, mergeable: mergeable})
	s.pumpLocked(agentKey)
	s.queueMu.Unlock()
}

// pumpLocked launches queued fires for one agent up to its concurrency limit, then
// returns. Serial → limit 1; parallel → limit = maxParallel (<=0 → unlimited). Each
// launched run re-pumps on completion (runAndPump) to fill the freed slot. Caller
// holds queueMu.
func (s *Server) pumpLocked(agentKey string) {
	if s.ctx.Err() != nil {
		return
	}
	cfg := s.triggerCfg[agentKey]
	limit := 1
	if cfg.runMode == "parallel" {
		if cfg.maxParallel <= 0 {
			limit = math.MaxInt
		} else {
			limit = cfg.maxParallel
		}
	}
	for s.triggerActive[agentKey] < limit && len(s.triggerQ[agentKey]) > 0 {
		item := s.nextTriggerRun(agentKey, cfg)
		s.triggerActive[agentKey]++
		go s.runAndPump(agentKey, item)
	}
}

// runAndPump runs one fire to completion, then decrements the active counter and
// re-pumps to fill the freed slot (cleaning up the agent's maps when fully idle).
func (s *Server) runAndPump(agentKey string, item triggeredRun) {
	s.runTriggeredRun(item)
	s.queueMu.Lock()
	s.triggerActive[agentKey]--
	if s.triggerActive[agentKey] <= 0 && len(s.triggerQ[agentKey]) == 0 {
		delete(s.triggerActive, agentKey)
		delete(s.triggerQ, agentKey)
		delete(s.triggerCfg, agentKey)
	} else {
		s.pumpLocked(agentKey)
	}
	s.queueMu.Unlock()
}

// nextTriggerRun pops the next run from the agent's queue per the merge mode:
//
//	parallel / none → one head item, no merge
//	by_task         → head + all queued same-task mergeable fires merged into one
//	all             → the ENTIRE queue merged into one run (regardless of task/type)
//
// Caller holds queueMu.
func (s *Server) nextTriggerRun(agentKey string, cfg triggerBehavior) triggeredRun {
	q := s.triggerQ[agentKey]
	if cfg.runMode == "parallel" || cfg.mergeMode == "none" {
		s.triggerQ[agentKey] = q[1:]
		return q[0]
	}
	if cfg.mergeMode == "all" {
		s.triggerQ[agentKey] = q[:0:0]
		return mergeAllRuns(q)
	}
	// by_task: head + same-task mergeable fires.
	head := q[0]
	if !head.mergeable || head.taskID == 0 {
		s.triggerQ[agentKey] = q[1:]
		return head
	}
	group := []triggeredRun{head}
	rest := q[:0:0] // keep non-matching items in order
	for _, it := range q[1:] {
		if it.mergeable && it.taskID == head.taskID {
			group = append(group, it)
		} else {
			rest = append(rest, it)
		}
	}
	s.triggerQ[agentKey] = rest
	return mergeTriggeredRuns(group)
}

// taskContextHeader renders a task's description/goal once. Same-task fires share
// this block, so the scheduler no longer repeats it per event (a long task goal
// times N fires was the dominant bloat). Returns "" for interval/none triggers
// (taskID==0, no task context). desc/goal are truncated to keep even a single copy
// bounded.
func taskContextHeader(taskID int64, desc, goal string) string {
	if desc == "" && goal == "" {
		// No task context to show (interval/none fire, or a merged run that already
		// embedded its per-task headers and cleared these fields).
		return ""
	}
	if goal != "" {
		return fmt.Sprintf("【任务 #%d %s（目标：%s）】", taskID, trunc(desc, 200), trunc(goal, 500))
	}
	return fmt.Sprintf("【任务 #%d %s】", taskID, trunc(desc, 200))
}

// finalTriggerMessage renders the message actually sent to the agent for a single
// (non-merged) fire: the task-context header (written once) followed by the event
// body. Merged runs embed their per-task headers inline and clear taskDesc/taskGoal,
// so this returns their message unchanged.
func finalTriggerMessage(item triggeredRun) string {
	if h := taskContextHeader(item.taskID, item.taskDesc, item.taskGoal); h != "" {
		return h + "\n" + item.message
	}
	return item.message
}

// mergeTriggeredRuns folds several same-task event fires into one run: the shared
// task-context header written ONCE, then each fire's event body, so the agent handles
// the task's burst in a single conversation without repeating the (possibly long)
// task description/goal per event.
func mergeTriggeredRuns(items []triggeredRun) triggeredRun {
	if len(items) == 1 {
		return items[0]
	}
	first := items[0]
	var b strings.Builder
	fmt.Fprintf(&b, "【本会话合并了任务 #%d 的 %d 条触发事件，请一并处理】\n", first.taskID, len(items))
	if h := taskContextHeader(first.taskID, first.taskDesc, first.taskGoal); h != "" {
		fmt.Fprintf(&b, "%s\n", h) // same task → task context appears once
	}
	for i, it := range items {
		fmt.Fprintf(&b, "\n── 触发 %d ──\n%s\n", i+1, it.message)
	}
	return triggeredRun{
		agentKey:  first.agentKey,
		title:     fmt.Sprintf("合并触发 · task#%d · %d 条", first.taskID, len(items)),
		message:   b.String(),
		taskID:    first.taskID,
		mergeable: true,
		// taskDesc/taskGoal left empty: header already embedded above.
	}
}

// mergeAllRuns folds the ENTIRE queued burst into one run (merge_mode='all'),
// regardless of type. Events are grouped by task (tasks in first-appearance order,
// events in their original order within a task), so each task's context header — and
// its possibly long description/goal — is written exactly ONCE even when fires from
// different tasks interleave in the queue. Cross-task chronology is not preserved
// (event bodies carry no timestamps, so per-task grouping reads better for the agent).
func mergeAllRuns(items []triggeredRun) triggeredRun {
	if len(items) == 1 {
		return items[0]
	}
	first := items[0]
	order := []int64{}
	groups := map[int64][]triggeredRun{}
	for _, it := range items {
		if _, seen := groups[it.taskID]; !seen {
			order = append(order, it.taskID)
		}
		groups[it.taskID] = append(groups[it.taskID], it)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "【本会话合并了队列中的 %d 条触发事件（共 %d 个任务），请一并处理】\n", len(items), len(order))
	seq := 0
	for _, tid := range order {
		g := groups[tid]
		if h := taskContextHeader(tid, g[0].taskDesc, g[0].taskGoal); h != "" {
			fmt.Fprintf(&b, "\n%s\n", h) // same task → context appears once, even if interleaved
		}
		for _, it := range g {
			seq++
			fmt.Fprintf(&b, "\n── 触发 %d（task#%d）──\n%s\n", seq, tid, it.message)
		}
	}
	return triggeredRun{
		agentKey:  first.agentKey,
		title:     fmt.Sprintf("合并触发 · 全部 · %d 条", len(items)),
		message:   b.String(),
		taskID:    first.taskID,
		mergeable: true,
		// taskDesc/taskGoal left empty: per-task headers already embedded above.
	}
}

// runTriggeredRun creates the conversation for one queued fire, records the human
// turn, and runs it synchronously (blocks until the run ends). recover keeps a
// panic from killing the drain loop and wedging the agent's queue.
func (s *Server) runTriggeredRun(item triggeredRun) {
	defer func() {
		if r := recover(); r != nil {
			log.Printf("[trigger] run for %s panicked: %v", item.agentKey, r)
		}
	}()
	pg := s.m.pg
	c, err := pg.CreateConversation(item.agentKey, firstLine(item.title, 60), nil)
	if err != nil {
		log.Printf("[trigger] create conversation for %s failed: %v", item.agentKey, err)
		return
	}
	msg := finalTriggerMessage(item) // prepend the task-context header for single (non-merged) fires
	src := convTurnSource{Origin: "trigger"}
	activityID, err := pg.AppendConvActivity(c.ID, db.Activity{Worker: item.agentKey, Kind: "user", Summary: firstLine(msg, 200), Detail: msg, Metadata: src.metadata()})
	if err != nil {
		log.Printf("[trigger] append msg failed: %v", err)
	}
	src.SourceActivityIDs = []int64{activityID}
	busyKey := s.convBusyKey(c.ID)
	s.chatMu.Lock()
	s.chatBusy[busyKey] = true
	s.chatMu.Unlock()
	s.runConversationSync(c, msg, busyKey, src)
}

// firstLine returns a single-line, length-capped preview (shared with summaries).
func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}
