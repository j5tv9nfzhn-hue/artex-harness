package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

// Reserve the SAME busy key as a model turn, then do IO without holding chatMu.
// Archive and send both reserve before reading/updating archived state, so a
// stale lookup cannot start a turn after a successful archive.
func (s *Server) reserveConversation(id int64) bool {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	key := s.convBusyKey(id)
	if s.chatBusy[key] {
		return false
	}
	if s.chatBusy == nil {
		s.chatBusy = make(map[string]bool)
	}
	if s.chatDraft == nil {
		s.chatDraft = make(map[int64]convDraft)
	}
	s.chatBusy[key] = true
	return true
}

func (s *Server) releaseConversation(id int64) {
	s.chatMu.Lock()
	delete(s.chatBusy, s.convBusyKey(id))
	delete(s.chatDraft, id)
	delete(s.chatPreviewRuns, id)
	s.chatMu.Unlock()
}

// convDraft is the live preview of a streaming turn: the kind being streamed and
// the partial text so far. Replace-on-write; "" text means "nothing pending".
type convDraft struct {
	Kind      string     `json:"kind"`
	Text      string     `json:"text"`
	ItemID    string     `json:"item_id"`
	Revision  int64      `json:"revision"`
	Version   int64      `json:"version"`
	StartedAt *time.Time `json:"started_at,omitempty"`
}

// convPreviewRun is independent of revision: revision allocation can fail, and
// two revision-0 runs must still reject callbacks from an earlier generation.
type convPreviewRun struct {
	ID       string
	Revision int64
	Version  int64
}

func (s *Server) beginConvPreview(id, revision int64) string {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.chatPreviewRuns == nil {
		s.chatPreviewRuns = map[int64]convPreviewRun{}
	}
	runID := uuid.NewString()
	s.chatPreviewRuns[id] = convPreviewRun{ID: runID, Revision: revision}
	delete(s.chatDraft, id)
	return runID
}

// setConvDraft keeps a version tombstone after a clear. Deleting only the draft
// would allow a delayed ticker with a smaller version to resurrect old text.
func (s *Server) setConvDraft(id int64, runID string, p agent.StreamPreview) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	run, ok := s.chatPreviewRuns[id]
	if !ok || run.ID != runID || p.Version <= run.Version {
		return
	}
	run.Version = p.Version
	s.chatPreviewRuns[id] = run
	if s.chatDraft == nil {
		s.chatDraft = make(map[int64]convDraft)
	}
	draft := convDraft{Kind: p.Kind, Text: p.Text, ItemID: p.ItemID, Revision: run.Revision, Version: p.Version}
	if !p.StartedAt.IsZero() {
		at := p.StartedAt
		draft.StartedAt = &at
	}
	s.chatDraft[id] = draft
}

// convDraftFor returns the current preview (zero value when idle).
func (s *Server) convDraftFor(id int64) convDraft {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	return s.chatDraft[id]
}

// readConvMessageSnapshot fixes the preview/DB ordering for both poll modes. A
// flush during load may retire the live draft, but not the snapshot we took first.
func (s *Server) readConvMessageSnapshot(id int64, load func() ([]db.Activity, error)) ([]db.Activity, bool, convDraft, error) {
	s.chatMu.Lock()
	running, draft := s.chatBusy[s.convBusyKey(id)], s.chatDraft[id]
	s.chatMu.Unlock()
	items, err := load()
	return items, running, convDraftAfterActivities(draft, items), err
}

// Suppress an overlapping preview only when this response carries its durable
// replacement. The frontend can also reconcile across polls by item_id.
func convDraftAfterActivities(draft convDraft, items []db.Activity) convDraft {
	if draft.Text == "" || draft.ItemID == "" {
		return draft
	}
	for _, a := range items {
		var meta struct {
			ItemID string `json:"item_id"`
		}
		if a.Revision == draft.Revision && json.Unmarshal(a.Metadata, &meta) == nil && meta.ItemID == draft.ItemID {
			draft.Text = ""
			break
		}
	}
	return draft
}

func (s *Server) pgForkConversation(w http.ResponseWriter, r *http.Request) {
	pg, source, ok := s.convByID(w, r)
	if !ok {
		return
	}
	var req struct {
		Title *string `json:"title"`
	}
	// Both an absent body and {} mean the default title.
	r.Body = http.MaxBytesReader(w, r.Body, maxConversationRequestBytes)
	if err := decode(r, &req); err != nil && err != io.EOF {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeErr(w, http.StatusRequestEntityTooLarge, "请求正文过大")
		} else {
			writeErr(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	if req.Title != nil {
		title := strings.TrimSpace(*req.Title)
		if title == "" || utf8.RuneCountInString(title) > maxConversationTitleRunes {
			writeErr(w, 400, "标题不能为空且最多 200 个字符")
			return
		}
		req.Title = &title
	}
	if !s.reserveConversation(source.ID) {
		writeErr(w, 409, "该会话正在运行或处理其他操作，请先停止并等待完成后再创建分支")
		return
	}
	defer s.releaseConversation(source.ID)
	// Refresh after reserving to include the last completed message/rename.
	source, err := pg.GetConversation(source.ID)
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if source == nil {
		writeErr(w, 404, "conversation not found")
		return
	}
	title := defaultForkTitle(source.Title)
	if req.Title != nil {
		title = *req.Title
	}
	child, err := pg.ForkConversation(source.ID, title, func(child *db.Conversation, history []db.Activity) (func(), error) {
		return agent.ForkChatTranscript(s.m.dir, s.convBusyKey(source.ID), s.convBusyKey(child.ID), history)
	})
	if err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if child == nil {
		writeErr(w, 404, "conversation not found")
		return
	}
	writeJSON(w, http.StatusCreated, child)
}

func defaultForkTitle(source string) string {
	const suffix = " · 分支"
	runes := []rune(strings.TrimSpace(source))
	if len(runes) == 0 {
		runes = []rune("新对话")
	}
	limit := maxConversationTitleRunes - utf8.RuneCountInString(suffix)
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes) + suffix
}
