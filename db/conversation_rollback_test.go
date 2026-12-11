package db

import (
	"context"
	"errors"
	"testing"
)

func appendAct(t *testing.T, d *DB, convID, rev int64, kind, detail string) int64 {
	t.Helper()
	a := Activity{Worker: "harness", Kind: kind, Summary: detail, Detail: detail}
	var (
		id  int64
		err error
	)
	if rev > 0 {
		id, err = d.AppendConvActivityRev(convID, rev, a)
	} else {
		id, err = d.AppendConvActivity(convID, a)
	}
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// 回滚删掉最后人类轮及其后全部产出（含尾部通知），恢复草稿并回退 revision。
func TestRollbackLastTurn(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()
	conv, err := d.CreateConversation("harness", "rollback", nil)
	if err != nil {
		t.Fatal(err)
	}

	appendAct(t, d, conv.ID, 0, "user", "第一问")
	rev1, err := d.NextConversationRevision(ctx, conv.ID, "harness", "chat", "第一问")
	if err != nil || rev1 == 0 {
		t.Fatalf("rev1: %v", err)
	}
	appendAct(t, d, conv.ID, rev1, "text", "第一答")

	appendAct(t, d, conv.ID, 0, "user", "第二问")
	rev2, err := d.NextConversationRevision(ctx, conv.ID, "harness", "chat", "第二问")
	if err != nil || rev2 <= rev1 {
		t.Fatalf("rev2: %v", err)
	}
	appendAct(t, d, conv.ID, rev2, "text", "第二答")
	// 尾部完成通知不算轮次起点，但随轮次一并删除。
	appendAct(t, d, conv.ID, 0, "user", taskNotificationPrefix+"\n子代理完成")

	out, err := d.RollbackLastTurn(ctx, conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Revision != rev2 || out.Draft != "第二问" {
		t.Fatalf("rollback result = %+v", out)
	}
	if out.CutOrdinal != 2 {
		t.Fatalf("cut ordinal = %d, want 2 (the rolled-back message is the 2nd human turn)", out.CutOrdinal)
	}
	rows, _, err := d.ConvActivityList(conv.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Summary != "第一问" || rows[1].Summary != "第一答" {
		t.Fatalf("remaining activities = %+v", rows)
	}
	var revision int64
	if err := d.QueryRow(`SELECT revision FROM conversations WHERE id=$1`, conv.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	if revision != rev2-1 {
		t.Fatalf("conversation revision = %d, want %d", revision, rev2-1)
	}
	if out.LastSeq != rows[len(rows)-1].ID {
		t.Fatalf("last_seq=%d want %d", out.LastSeq, rows[len(rows)-1].ID)
	}

	// 再回滚一次撤走第一轮，然后空。
	if _, err := d.RollbackLastTurn(ctx, conv.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RollbackLastTurn(ctx, conv.ID); !errors.Is(err, ErrNothingToRollback) {
		t.Fatalf("empty rollback err = %v", err)
	}
}

// 气泡回滚（RollbackFromTurn）：从中间任意一条人类消息撤，其后全部轮次一起删。
func TestRollbackFromMiddleTurn(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()
	conv, err := d.CreateConversation("harness", "rollback-mid", nil)
	if err != nil {
		t.Fatal(err)
	}
	appendAct(t, d, conv.ID, 0, "user", "一")
	rev1, _ := d.NextConversationRevision(ctx, conv.ID, "harness", "chat", "一")
	appendAct(t, d, conv.ID, rev1, "text", "答一")
	mid := appendAct(t, d, conv.ID, 0, "user", "二")
	rev2, _ := d.NextConversationRevision(ctx, conv.ID, "harness", "chat", "二")
	appendAct(t, d, conv.ID, rev2, "text", "答二")
	appendAct(t, d, conv.ID, 0, "user", "三")
	rev3, _ := d.NextConversationRevision(ctx, conv.ID, "harness", "chat", "三")
	appendAct(t, d, conv.ID, rev3, "text", "答三")

	out, err := d.RollbackFromTurn(ctx, conv.ID, mid)
	if err != nil {
		t.Fatal(err)
	}
	if out.Draft != "二" || out.Revision != rev2 {
		t.Fatalf("result=%+v", out)
	}
	if out.CutOrdinal != 2 {
		t.Fatalf("cut ordinal=%d want 2", out.CutOrdinal)
	}
	rows, _, _ := d.ConvActivityList(conv.ID, 0, 100)
	if len(rows) != 2 || rows[0].Summary != "一" || rows[1].Summary != "答一" {
		t.Fatalf("remaining=%+v", rows)
	}
	var revisions int
	if err := d.QueryRow(`SELECT count(*) FROM conversation_revisions WHERE conversation_id=$1`, conv.ID).Scan(&revisions); err != nil {
		t.Fatal(err)
	}
	if revisions != 1 {
		t.Fatalf("revisions left=%d want 1", revisions)
	}
	// 中间回滚删掉 rev2、rev3 两个 revision；计数器必须回到 rev1，而不是只减一。
	var convRev int64
	if err := d.QueryRow(`SELECT revision FROM conversations WHERE id=$1`, conv.ID).Scan(&convRev); err != nil {
		t.Fatal(err)
	}
	if convRev != rev1 {
		t.Fatalf("conversation revision=%d want %d", convRev, rev1)
	}
	// 切点校验：非 user / 别的会话的消息报 ErrNothingToRollback。
	if _, err := d.RollbackFromTurn(ctx, conv.ID, rows[1].ID); !errors.Is(err, ErrNothingToRollback) {
		t.Fatalf("non-user cut err=%v", err)
	}
}

// 附件消息的草稿取 text 字段；未起跑的轮（revision 0）也能撤。
func TestRollbackAttachmentDraftAndNoRevision(t *testing.T) {
	d := testDB(t)
	conv, err := d.CreateConversation("harness", "rollback-attach", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.AppendConvActivity(conv.ID, Activity{Kind: "user", Summary: "带附件", Detail: `{"text":"看这个包","attachments":[{"name":"a.txt"}]}`}); err != nil {
		t.Fatal(err)
	}
	out, err := d.RollbackLastTurn(context.Background(), conv.ID)
	if err != nil {
		t.Fatal(err)
	}
	if out.Draft != "看这个包" || !out.HasAttach || out.Revision != 0 {
		t.Fatalf("result = %+v", out)
	}
}

// 人类消息可能插进一个由通知启动的轮次：该轮 revision 早于消息 id。回滚这条消息
// 必须连它的整个 revision 一起撤，否则消息之前的活动会残留并在下一次复用 revision
// 时重新出现在界面上。
func TestRollbackDropsWholeCutRevision(t *testing.T) {
	d := testDB(t)
	ctx := context.Background()
	conv, err := d.CreateConversation("harness", "rollback-orphan", nil)
	if err != nil {
		t.Fatal(err)
	}
	appendAct(t, d, conv.ID, 0, "user", "一")
	rev1, _ := d.NextConversationRevision(ctx, conv.ID, "harness", "chat", "一")
	appendAct(t, d, conv.ID, rev1, "text", "答一")

	// rev2 starts from a background notification; the human message arrives later.
	rev2, _ := d.NextConversationRevision(ctx, conv.ID, "harness", "chat", "通知续跑")
	appendAct(t, d, conv.ID, rev2, "text", "通知后的工作")
	mid := appendAct(t, d, conv.ID, 0, "user", "二")
	appendAct(t, d, conv.ID, rev2, "text", "二之后的工作")

	out, err := d.RollbackFromTurn(ctx, conv.ID, mid)
	if err != nil {
		t.Fatal(err)
	}
	if out.Revision != rev2 || out.CutOrdinal != 2 {
		t.Fatalf("result=%+v", out)
	}
	rows, _, _ := d.ConvActivityList(conv.ID, 0, 100)
	if len(rows) != 2 || rows[0].Summary != "一" || rows[1].Summary != "答一" {
		t.Fatalf("cut revision left orphans: %+v", rows)
	}
	var convRev int64
	if err := d.QueryRow(`SELECT revision FROM conversations WHERE id=$1`, conv.ID).Scan(&convRev); err != nil {
		t.Fatal(err)
	}
	if convRev != rev1 {
		t.Fatalf("conversation revision=%d want %d", convRev, rev1)
	}
}
