package server

// 回滚到上一轮（ADR-0011）：撤回最近一轮人类消息，可选同时把会话工作区文件
// 恢复到该轮开始前的检查点。运行中的轮次不允许回滚。消息删除在 DB 事务里；
// 文件恢复与 transcript 截断在事务之后，失败以 warning 返回（消息已回滚）。

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

// truncateTranscriptBeforeUser 去掉 transcript 里第 ordinal 条人类消息（从 1 数，
// 跳过 <task-notification> 注入）及其后的全部记录，与 DB 删除对齐——下一轮 resume
// 的历史不再包含被撤内容。文件不存在视为无事可做。
func truncateTranscriptBeforeUser(dir, sessionID string, ordinal int64) error {
	if ordinal <= 0 {
		return nil
	}
	st := transcript.NewStore(dir)
	path := st.MainPath(sessionID)
	recs, err := st.Load(path)
	if err != nil {
		return err
	}
	if len(recs) == 0 {
		return nil // missing/empty transcript: nothing to trim
	}
	// A transcript user record is not automatically a human turn: tool results,
	// injected reminders and subagent completion notes are all RoleUser too. The
	// DB ordinal counts only kind='user' activities (which exclude notifications),
	// so counting tool results here would cut after the first few tool calls and
	// silently drop every completed turn — the next Resume then starts from the
	// initial prompt. Match the DB's definition exactly.
	isHuman := func(r transcript.Record) bool {
		if r.Type != "message" || r.Message == nil || r.Message.Role != llm.RoleUser {
			return false
		}
		text := ""
		for _, b := range r.Message.Content {
			if b.Type == llm.BlockToolResult {
				return false
			}
			if b.Type == llm.BlockText && text == "" {
				text = strings.TrimSpace(b.Text)
			}
		}
		return !strings.HasPrefix(text, "<task-notification>") &&
			!strings.HasPrefix(text, "<system-reminder>")
	}
	cut := -1
	var seen int64
	for i, r := range recs {
		if !isHuman(r) {
			continue
		}
		seen++
		if seen == ordinal {
			cut = i
			break
		}
	}
	if cut < 0 {
		return fmt.Errorf("transcript 中未找到第 %d 条人类消息（共 %d 条记录）", ordinal, len(recs))
	}
	tmp, err := os.CreateTemp(dir, ".truncate-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	for _, r := range recs[:cut] {
		line, err := json.Marshal(r)
		if err != nil {
			tmp.Close()
			os.Remove(name)
			return err
		}
		if _, err := tmp.Write(append(line, '\n')); err != nil {
			tmp.Close()
			os.Remove(name)
			return err
		}
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	return os.Rename(name, path)
}

// respond rollback endpoint: POST /api/conversations/{id}/rollback
// body: {"restore_files": true|false}
func (s *Server) conversationRollback(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	var body struct {
		ActivityID   int64 `json:"activity_id"`
		RestoreFiles bool  `json:"restore_files"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body)

	key := s.convBusyKey(c.ID)
	if s.chatBusy[key] {
		writeErr(w, 409, "对话正在运行，先停止生成再回滚")
		return
	}
	var (
		res *db.RollbackTurn
		err error
	)
	if body.ActivityID > 0 {
		res, err = s.m.pg.RollbackFromTurn(r.Context(), c.ID, body.ActivityID)
	} else {
		res, err = s.m.pg.RollbackLastTurn(r.Context(), c.ID)
	}
	if err != nil {
		if errors.Is(err, db.ErrNothingToRollback) {
			writeErr(w, 409, "没有可撤回的轮次")
			return
		}
		writeErr(w, 500, err.Error())
		return
	}

	warning := ""
	if body.RestoreFiles && res.Revision > 0 {
		if _, err := s.conversationCheckpointStore(c.ID).Restore(res.Revision); err != nil {
			warning = "消息已撤回，但文件恢复失败：" + err.Error()
			log.Printf("[conv %d] rev=%d 回滚文件失败: %v", c.ID, res.Revision, err)
		}
	}
	if err := truncateTranscriptBeforeUser(filepath.Join(s.m.dir, "transcripts"), s.convBusyKey(c.ID), res.CutOrdinal); err != nil {
		if warning == "" {
			warning = "消息已撤回，但历史裁剪失败：" + err.Error()
		} else {
			warning += "；历史裁剪失败：" + err.Error()
		}
		log.Printf("[conv %d] 截断 transcript 失败: %v", c.ID, err)
	}
	// 被撤轮次可能还有排队的完成通知，清掉免得下一轮收到过期消息。
	s.convNoteMu.Lock()
	delete(s.convNotes, c.ID)
	s.convNoteMu.Unlock()
	_ = s.m.pg.TouchConversation(c.ID)

	writeJSON(w, 200, map[string]any{
		"rolled_back_revision": res.Revision,
		"last_seq":             res.LastSeq,
		"draft":                res.Draft,
		"has_attachments":      res.HasAttach,
		"warning":              strings.TrimSpace(warning),
	})
}
