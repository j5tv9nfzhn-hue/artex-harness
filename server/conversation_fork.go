package server

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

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
	s.chatMu.Unlock()
}

// convDraft is the live preview of a streaming turn: the kind being streamed and
// the partial text so far. Replace-on-write; "" text means "nothing pending".
type convDraft struct {
	Kind string `json:"kind"`
	Text string `json:"text"`
}

// setConvDraft records the partial text for an in-flight turn. Empty text clears
// the entry (the durable record for that kind has just been written).
func (s *Server) setConvDraft(id int64, kind, text string) {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.chatDraft == nil {
		s.chatDraft = make(map[int64]convDraft)
	}
	if text == "" {
		delete(s.chatDraft, id)
		return
	}
	s.chatDraft[id] = convDraft{Kind: kind, Text: text}
}

// convDraftFor returns the current preview (zero value when idle).
func (s *Server) convDraftFor(id int64) convDraft {
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	return s.chatDraft[id]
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
