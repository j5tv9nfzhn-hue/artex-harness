package server

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// TestInheritedTaskRelationDeletionOnSourceDelete 覆盖任务继承关系的删除：
// 删掉 source 任务后，current 任务的 SourceTaskIDs 必须随之清空。
//
// ADR-0007 改写：Manager 不再持有 live task 句柄，本测试改为纯 db 层验证
// （pg 直建任务行、pg.DeleteTask 级联清 relation、pg.GetTask 复读）。原在
// 2026-11-21 已随 activity 端点删除而 trim 掉的可见性断言不再恢复。
func TestInheritedTaskRelationDeletionOnSourceDelete(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v) - skipping", err)
	}
	defer m.Close()

	source, err := m.pg.CreateTaskWithOptions("detail source", "source goal", db.TaskCreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	sourceID := source.ID
	current, err := m.pg.CreateTaskWithOptions("detail current", "current goal", db.TaskCreateOptions{SourceTaskIDs: []int64{sourceID}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = m.pg.DeleteTask(current.ID)
		_ = m.pg.DeleteTask(source.ID)
	})

	store := m.pg.Exploration(source.ExplorationID)
	if _, err := store.AppendActivity(db.Activity{
		Worker: "planner", Kind: "text", Summary: "private planner", Detail: "private planner detail",
	}); err != nil {
		t.Fatal(err)
	}
	intentID, err := store.AddIntent(map[string]any{"summary": "completed source work"}, 1, nil, "planner")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetIntentState(intentID, "done"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AppendActivity(db.Activity{
		NodeID: &intentID, Worker: "worker", Kind: "result", Summary: "shared result", Detail: "shared worker detail",
	}); err != nil {
		t.Fatal(err)
	}

	if err := m.pg.DeleteTask(source.ID); err != nil {
		t.Fatal(err)
	}
	currentAfter, err := m.pg.GetTask(current.ID)
	if err != nil {
		t.Fatal(err)
	}
	if currentAfter == nil || len(currentAfter.SourceTaskIDs) != 0 {
		t.Fatalf("deleted source remained in task relations: %+v", currentAfter)
	}
}

func mustTaskID(t *testing.T, raw string) int64 {
	t.Helper()
	var id int64
	if _, err := fmt.Sscan(strings.TrimSpace(raw), &id); err != nil || id <= 0 {
		t.Fatalf("bad task id %q: %v", raw, err)
	}
	return id
}
