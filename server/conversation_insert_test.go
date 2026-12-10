package server

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

// 运行中插队：气泡立即持久化；steer 在工具边界作为高优先级 user 消息送达并写
// 送达审计；interrupt 取消当前轮且不被边界轮询吃掉，留给随后的新一轮取用。
func TestConversationInsertQueuesAndDelivers(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	s := &Server{m: m}
	conv, err := m.pg.CreateConversation("harness", "insert", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.pg.Exec(`DELETE FROM conversations WHERE id=$1`, conv.ID) })

	// Pretend a turn is running: the held reservation is what makes this an
	// insert instead of an ordinary send.
	if !s.reserveConversation(conv.ID) {
		t.Fatal("reserve failed")
	}
	t.Cleanup(func() { s.releaseConversation(conv.ID) })
	key := s.convBusyKey(conv.ID)
	cancelled := false
	s.chatMu.Lock()
	if s.chatCancel == nil {
		s.chatCancel = map[string]context.CancelCauseFunc{}
	}
	if s.chatRunning == nil {
		s.chatRunning = map[string]interruptInspector{}
	}
	s.chatCancel[key] = func(error) { cancelled = true }
	// No running tools → an interrupt is safe and must cancel the turn.
	s.chatRunning[key] = fakeInterrupt{safe: true}
	s.chatMu.Unlock()

	rec := httptest.NewRecorder()
	s.insertConversationMessage(rec, m.pg, conv, "改为只测 /login", "改为只测 /login", nil, "steer")
	if rec.Code != 202 {
		t.Fatalf("steer insert=%d %s", rec.Code, rec.Body.String())
	}

	// The operator's bubble is durable at once and marked as a queued insert.
	var detail string
	if err := m.pg.QueryRow(`SELECT detail FROM conversation_activities
		WHERE conversation_id=$1 AND kind='user' ORDER BY id DESC LIMIT 1`, conv.ID).Scan(&detail); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(detail, `"insert":"steer"`) || !strings.Contains(detail, `"insert_state":"queued"`) {
		t.Fatalf("insert metadata missing from detail: %s", detail)
	}

	// steer is delivered at the next boundary with the priority preamble, and
	// the delivery point is recorded as a steer_ack activity.
	blocks := s.convPendingNotes(key)
	if len(blocks) != 1 || !strings.Contains(blocks[0], "用户插队指令") || !strings.Contains(blocks[0], "只测 /login") {
		t.Fatalf("pending blocks=%q", blocks)
	}
	var acks int
	if err := m.pg.QueryRow(`SELECT count(*) FROM conversation_activities
		WHERE conversation_id=$1 AND kind='steer_ack'`, conv.ID).Scan(&acks); err != nil {
		t.Fatal(err)
	}
	if acks != 1 {
		t.Fatalf("steer acks=%d want 1", acks)
	}

	// interrupt aborts the current generation and must NOT be folded into the
	// aborted turn: the boundary poll leaves it for the fresh-turn drain.
	rec = httptest.NewRecorder()
	s.insertConversationMessage(rec, m.pg, conv, "立即停止扫描", "立即停止扫描", nil, "interrupt")
	if rec.Code != 202 {
		t.Fatalf("interrupt insert=%d %s", rec.Code, rec.Body.String())
	}
	if !cancelled {
		t.Fatal("interrupt must cancel the in-flight turn")
	}
	if blocks := s.convPendingNotes(key); len(blocks) != 0 {
		t.Fatalf("interrupt note must not be delivered into the aborted turn: %q", blocks)
	}
	left := s.takeConvSteers(conv.ID, "")
	if len(left) != 1 || left[0].Mode != "interrupt" || !strings.Contains(left[0].Text, "立即停止扫描") {
		t.Fatalf("interrupt queue=%+v", left)
	}

	// A non-cancel-safe running tool (Bash) downgrades the explicit interrupt to
	// a boundary steer: no cancel, the instruction enters the steer lane, and
	// the response tells the caller what actually happened.
	cancelled = false
	s.chatMu.Lock()
	s.chatRunning[key] = fakeInterrupt{safe: false, names: []string{"Bash"}}
	s.chatMu.Unlock()
	rec = httptest.NewRecorder()
	s.insertConversationMessage(rec, m.pg, conv, "改为只测登入", "改为只测登入", nil, "interrupt")
	if rec.Code != 202 {
		t.Fatalf("downgrade insert=%d %s", rec.Code, rec.Body.String())
	}
	if cancelled {
		t.Fatal("a downgraded interrupt must not cancel the turn")
	}
	if body := rec.Body.String(); !strings.Contains(body, `"mode":"steer"`) || !strings.Contains(body, `"downgraded":true`) {
		t.Fatalf("downgrade response missing details: %s", body)
	}
	downgraded := s.takeConvSteers(conv.ID, "steer")
	if len(downgraded) != 1 || downgraded[0].Mode != "steer" || !strings.Contains(downgraded[0].Text, "只测登入") {
		t.Fatalf("downgraded queue=%+v", downgraded)
	}
	// The bubble records the effective mode, not the requested one, so the
	// transcript badge never claims an interrupt that did not happen.
	var d string
	if err := m.pg.QueryRow(`SELECT detail FROM conversation_activities
		WHERE conversation_id=$1 AND kind='user' ORDER BY id DESC LIMIT 1`, conv.ID).Scan(&d); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(d, `"insert":"steer"`) {
		t.Fatalf("downgraded bubble should record steer, got %s", d)
	}
}

type fakeInterrupt struct {
	safe  bool
	names []string
}

func (f fakeInterrupt) InterruptSafe(string) (bool, []string) { return f.safe, f.names }
