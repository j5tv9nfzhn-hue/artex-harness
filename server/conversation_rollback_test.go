package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

// transcript 截断只为下轮 resume：保留切点人类消息之前的全部记录。工具结果与
// 注入提醒同样是 user role，绝不能被当成人类轮次——否则切点会落在前几次工具调用
// 之后，已完成的多轮上下文被整段丢掉。
func TestTruncateTranscriptBeforeLastUser(t *testing.T) {
	dir := t.TempDir()
	st := transcript.NewStore(dir)
	sid := "conv-9"
	msg := func(role llm.Role, text string) transcript.Record {
		return transcript.Record{SessionID: sid, Type: "message", Message: &llm.Message{Role: role, Content: []llm.ContentBlock{llm.TextBlock(text)}}}
	}
	toolResult := func(id string) transcript.Record {
		m := llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{llm.ToolResultText(id, "ok", false)}}
		return transcript.Record{SessionID: sid, Type: "message", Message: &m}
	}
	recs := []transcript.Record{
		msg(llm.RoleUser, "u1"),
		msg(llm.RoleAssistant, "a1"),
		toolResult("t1"),
		msg(llm.RoleAssistant, "a2"),
		msg(llm.RoleUser, "<system-reminder>injected</system-reminder>"),
		msg(llm.RoleUser, "<task-notification>done</task-notification>"),
		msg(llm.RoleUser, "u2"),
		msg(llm.RoleAssistant, "a3"),
	}
	if err := st.Append(st.MainPath(sid), recs...); err != nil {
		t.Fatal(err)
	}
	if err := truncateTranscriptBeforeUser(dir, sid, 2); err != nil {
		t.Fatal(err)
	}
	got, err := st.Load(st.MainPath(sid))
	if err != nil || len(got) != 6 {
		t.Fatalf("recs=%d err=%v, want 6 (u1..notification kept)", len(got), err)
	}
	if got[0].Message.Content[0].Text != "u1" || got[3].Message.Content[0].Text != "a2" {
		t.Fatalf("wrong tail kept: %+v", got)
	}

	// 回滚第一条人类消息 → 清空 transcript，下一轮从零开始，而不是重放旧内容。
	sid2 := "conv-10"
	if err := st.Append(st.MainPath(sid2), msg(llm.RoleUser, "only"), msg(llm.RoleAssistant, "answer")); err != nil {
		t.Fatal(err)
	}
	if err := truncateTranscriptBeforeUser(dir, sid2, 1); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load(st.MainPath(sid2)); err != nil || len(got) != 0 {
		t.Fatalf("first-turn truncate left %d records (err=%v), want 0", len(got), err)
	}

	// 序号找不到（transcript 与 DB 不一致）必须报错，让端点以 warning 暴露，
	// 不能静默保留错误的历史。
	if err := truncateTranscriptBeforeUser(dir, sid, 99); err == nil {
		t.Fatal("missing ordinal must be an error")
	}

	// 无文件 → 无事发生。
	if err := truncateTranscriptBeforeUser(dir, "conv-none", 1); err != nil {
		t.Fatal(err)
	}
}

// 端点：restore_files=false 不动文件；true 恢复该轮开始前的快照；running 拒绝。
func TestConversationRollbackEndpoint(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	s := &Server{m: m}
	ctx := context.Background()

	conv, err := m.pg.CreateConversation("harness", "rollback-http", nil)
	if err != nil {
		t.Fatal(err)
	}
	ws := s.conversationWorkspace(conv.ID)
	if err := os.MkdirAll(ws, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v1"), 0o644); err != nil {
		t.Fatal(err)
	}
	appendAct := func(kind, detail string) int64 {
		t.Helper()
		id, err := m.pg.AppendConvActivity(conv.ID, db.Activity{Kind: kind, Summary: detail, Detail: detail})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	firstID := appendAct("user", "第一问")
	rev1, _ := m.pg.NextConversationRevision(ctx, conv.ID, "harness", "chat", "第一问")
	if _, err := s.conversationCheckpointStore(conv.ID).Capture(rev1, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.AppendConvActivityRev(conv.ID, rev1, db.Activity{Kind: "text", Summary: "第一答", Detail: "第一答"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v2-改坏"), 0o644); err != nil {
		t.Fatal(err)
	}

	call := func(restore bool, activityID int64) *httptest.ResponseRecorder {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"restore_files": restore, "activity_id": activityID})
		r := httptest.NewRequest("POST", "/api/conversations/"+strconv.FormatInt(conv.ID, 10)+"/rollback", bytes.NewReader(body))
		r.SetPathValue("id", strconv.FormatInt(conv.ID, 10))
		w := httptest.NewRecorder()
		s.conversationRollback(w, r)
		return w
	}

	if w := call(true, firstID); w.Code != 200 {
		t.Fatalf("rollback status=%d body=%s", w.Code, w.Body.String())
	}
	got, _ := os.ReadFile(filepath.Join(ws, "a.txt"))
	if string(got) != "v1" {
		t.Fatalf("file not restored: %q", got)
	}

	// 第二轮：restore_files=false 保留文件改动。
	secondID := appendAct("user", "第二问")
	rev2, err := m.pg.NextConversationRevision(ctx, conv.ID, "harness", "chat", "第二问")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.pg.AppendConvActivityRev(conv.ID, rev2, db.Activity{Kind: "text", Summary: "第二答", Detail: "第二答"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "a.txt"), []byte("v3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if w := call(false, secondID); w.Code != 200 {
		t.Fatalf("second rollback=%d", w.Code)
	}
	got, _ = os.ReadFile(filepath.Join(ws, "a.txt"))
	if string(got) != "v3" {
		t.Fatalf("file should stay changed, got %q", got)
	}

	// 空会话 → 409。
	if w := call(false, 0); w.Code != 409 {
		t.Fatalf("empty rollback=%d want 409", w.Code)
	}

	// running 拒绝。
	appendAct("user", "第三问")
	s.chatBusy = map[string]bool{s.convBusyKey(conv.ID): true}
	if w := call(false, 0); w.Code != 409 {
		t.Fatalf("running rollback=%d want 409", w.Code)
	}

	if err := m.pg.DeleteConversation(conv.ID); err != nil && !errors.Is(err, nil) {
		_ = err
	}
}
