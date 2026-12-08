package server

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"testing"

	"github.com/Autumn-27/artex/db"
)

// S6-FIX-PUNCHLIST 回归测试（2026-11-21）：真实任务 #1 与浏览器核查攒下的
// 7 项小问题里服务端可测的部分。夹具见 trafficEvidenceServer
// （server/finding_traffic_test.go），它已登记 1 条 low 发现。

func punchlistTaskID(t *testing.T, s *Server, f *db.RecordedFinding) int64 {
	t.Helper()
	got, err := s.m.pg.GetFinding(f.FindingID)
	if err != nil || got == nil || got.TaskID == nil {
		t.Fatalf("GetFinding(%d): %v %+v", f.FindingID, err, got)
	}
	return *got.TaskID
}

// 项 1：GET /api/tasks/{id} 的 findings 须是真实的按严重度计数，
// 不再恒为 0（根因：getTask 从不填充 dto.Findings）。
func TestPunchlistFindingDetailBindingsAndLineage(t *testing.T) {
	s, initial, request := trafficEvidenceServer(t)
	seedServerEvidenceFlow(t, s, "punchlist-1", []byte("poc-body"))
	if _, err := s.evidenceStore().Bind(context.Background(), initial.FindingID,
		[]db.TrafficRef{{TrafficID: "punchlist-1", Role: "baseline"}}); err != nil {
		t.Fatalf("Bind: %v", err)
	}
	w := request("GET", "/api/exploration/findings/"+strconv.FormatInt(initial.FindingID, 10), "")
	if w.Code != 200 {
		t.Fatalf("getFinding: %d %s", w.Code, w.Body.String())
	}
	var detail map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	bindings, _ := detail["traffic_bindings"].([]any)
	if len(bindings) != 1 {
		t.Fatalf("traffic_bindings = %d, want 1 (full: %v)", len(bindings), detail)
	}
	if got, _ := detail["traffic_count"].(float64); got != 1 {
		t.Errorf("traffic_count = %v, want 1", got)
	}
	w = request("GET", "/api/exploration/findings/"+strconv.FormatInt(initial.FindingID, 10)+"/lineage", "")
	if w.Code != 200 {
		t.Fatalf("lineage: %d %s", w.Code, w.Body.String())
	}
	var lin struct {
		Nodes []map[string]any `json:"nodes"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &lin); err != nil {
		t.Fatal(err)
	}
	wantID := strconv.FormatInt(initial.NodeID, 10)
	for _, n := range lin.Nodes {
		if fmt.Sprint(n["id"]) == wantID {
			if n["state"] != "pending" {
				t.Errorf("finding node state = %v, want pending (discovery is pending, not confirmed)", n["state"])
			}
			return
		}
	}
	t.Errorf("finding node %s not in lineage: %v", wantID, lin.Nodes)
}

// 项 2：报告按状态计数（pending 不得写成“确认发现”），修复建议取自
// 发现详细报告里的「修复建议」一节；没有建议时才写未提供。
