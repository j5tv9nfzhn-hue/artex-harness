package db

import (
	"testing"
)

// ADR-0009 报告门的数据面：流量绑定 / reproduced 复测两类信号经同一谓词
// （findingVerifiedExpr）投影到列表行、verified 筛选与统计计数。
func TestFindingVerifiedGateSignals(t *testing.T) {
	d := testDB(t)
	before, err := d.FindingStats()
	if err != nil {
		t.Fatal(err)
	}

	var expID int64
	if err := d.QueryRow(`INSERT INTO explorations(description, goal) VALUES ('vgate','vgate') RETURNING id`).Scan(&expID); err != nil {
		t.Fatal(err)
	}
	var taskID int64
	if err := d.QueryRow(`INSERT INTO tasks(description, goal, exploration_id, status)
VALUES ('vgate','vgate',$1,'running') RETURNING id`, expID).Scan(&taskID); err != nil {
		t.Fatal(err)
	}
	var ids [3]int64 // A: traffic-bound, B: retest-reproduced, C: candidate
	names := [3]string{"vgate-traffic", "vgate-retest", "vgate-candidate"}
	for i, name := range names {
		if err := d.QueryRow(`INSERT INTO findings(task_id, name, severity, status)
VALUES ($1,$2,'high','pending') RETURNING id`, taskID, name).Scan(&ids[i]); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, id := range ids {
			_, _ = d.Exec(`DELETE FROM findings WHERE id=$1`, id)
		}
		_, _ = d.Exec(`DELETE FROM traffic_evidence_snapshots WHERE id='snap-verify-gate-1'`)
		_, _ = d.Exec(`DELETE FROM tasks WHERE id=$1`, taskID)
		_, _ = d.Exec(`DELETE FROM explorations WHERE id=$1`, expID)
	})

	if _, err := d.Exec(`INSERT INTO traffic_evidence_snapshots
(id, source_traffic_id, captured_at, url, method, status, req_head, resp_head, req_hash, resp_hash, req_len, resp_len)
VALUES ('snap-verify-gate-1','t-vgate',1,'http://t/x','GET',200,'req','resp','h1','h2',10,20)`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO finding_traffic_bindings(finding_id, snapshot_id, role, position)
VALUES ($1,'snap-verify-gate-1','proof',0)`, ids[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO finding_retests(finding_id, status, verdict, snapshot)
VALUES ($1,'completed','reproduced','{}'::jsonb)`, ids[1]); err != nil {
		t.Fatal(err)
	}

	// 行投影：复测信号随 findingSelectCols 到达。
	gotB, err := d.GetFinding(ids[1])
	if err != nil || gotB == nil {
		t.Fatalf("GetFinding(B): %v", err)
	}
	if !gotB.RetestReproduced || gotB.TrafficCount != 0 {
		t.Fatalf("B signals: reproduced=%v traffic=%d, want true/0", gotB.RetestReproduced, gotB.TrafficCount)
	}
	gotC, err := d.GetFinding(ids[2])
	if err != nil || gotC == nil {
		t.Fatalf("GetFinding(C): %v", err)
	}
	if gotC.RetestReproduced || gotC.TrafficCount != 0 {
		t.Fatalf("C signals must be empty: reproduced=%v traffic=%d", gotC.RetestReproduced, gotC.TrafficCount)
	}

	// 筛选：verified=true 收 A/B，false 只收 C（在本次三条内按名核对）。
	tru, fls := true, false
	only := func(f FindingFilter) map[string]bool {
		t.Helper()
		rows, _, err := d.ListFindingsPage(f, 1, 50)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, r := range rows {
			out[r.Name] = true
		}
		return out
	}
	// q 限定本测试三条，避免其他用例遗留行干扰集合断言。
	q := "vgate-"
	if got := only(FindingFilter{Query: q, Verified: &tru}); !got["vgate-traffic"] || !got["vgate-retest"] || got["vgate-candidate"] {
		t.Fatalf("verified=true set = %v, want traffic+retest only", got)
	}
	if got := only(FindingFilter{Query: q, Verified: &fls}); got["vgate-traffic"] || got["vgate-retest"] || !got["vgate-candidate"] {
		t.Fatalf("verified=false set = %v, want candidate only", got)
	}

	// 统计：插入前基线差分（整表口径会被同包其他用例的存量行影响，增量才精确）。
	after, err := d.FindingStats()
	if err != nil {
		t.Fatal(err)
	}
	if delta := after.Verified - before.Verified; delta != 2 {
		t.Fatalf("verified delta=%d, want 2 (traffic-bound + reproduced)", delta)
	}
	if delta := after.Unverified - before.Unverified; delta != 1 {
		t.Fatalf("unverified delta=%d, want 1 (bare candidate)", delta)
	}
}
