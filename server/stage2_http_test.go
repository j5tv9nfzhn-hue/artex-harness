package server

import (
	"encoding/json"
	"fmt"
	"github.com/Autumn-27/artex/evidence"
	"testing"
)

// Stage 2（S6-P1）HTTP 表面回归测试：确认验证门、审计链、流量重放、专业报告。
// 2026-11-21 真库验证时补：此前这四个口没有任何测试覆盖。

// TestStage2ConfirmGateBlocksAndOverridePasses：无证据/无复现/无复测的发现
// 标 confirmed 必须 422 并给出原因；人工越过（带理由）放行，且越过记录进审计链。
func TestStage2ConfirmGateBlocksAndOverridePasses(t *testing.T) {
	s, initial, request := trafficEvidenceServer(t)

	r := request("PATCH", fmt.Sprintf("/api/exploration/findings/%d", initial.FindingID), `{"status":"confirmed"}`)
	if r.Code != 422 {
		t.Fatalf("unproven confirm: %d %s", r.Code, r.Body.String())
	}
	var blocked struct {
		Error   string   `json:"error"`
		Reasons []string `json:"reasons"`
	}
	if err := json.Unmarshal(r.Body.Bytes(), &blocked); err != nil || len(blocked.Reasons) == 0 {
		t.Fatalf("422 must list failing checks: %s (err=%v)", r.Body.String(), err)
	}

	r = request("PATCH", fmt.Sprintf("/api/exploration/findings/%d", initial.FindingID),
		`{"status":"confirmed","human_override":"人工复核：已在隔离环境复现"}`)
	if r.Code != 200 {
		t.Fatalf("human override: %d %s", r.Code, r.Body.String())
	}

	// 越过记录进审计链，且链校验通过。端点随任务运行时删除（ADR-0007），
	// 改为直读证据链文件验证（auditAppend 仍写、LoadFile+Verify 仍是真值）。
	f, err := s.m.pg.GetFinding(initial.FindingID)
	if err != nil || f == nil || f.TaskID == nil {
		t.Fatal("finding without task", err, f)
	}
	chain, err := evidence.LoadFile(s.m.dir, *f.TaskID)
	if err != nil {
		t.Fatal("load audit chain:", err)
	}
	res := chain.Verify()
	if !res.Valid || len(chain.Entries) < 1 {
		t.Fatalf("override must land in a valid audit chain: %+v problem=%q", res, res.Problem)
	}
}
