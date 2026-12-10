// Verification gate + audit chain + pentest report endpoints (stage 2, P1).
//
// Wiring, not new rules: the rules live in harness/verify (pure) and
// evidence/audit (hash chain). This file only connects them to the
// existing data:
//   - PATCH /api/exploration/findings/{id} with status=confirmed now
//     runs the gate (see patchFinding in server.go). A blocked confirm
//     returns 422 with the failing checks; a human override
//     (human_override + reason in the PATCH body) is allowed and is
//     written to the audit chain as AuditHumanOverride.
//   - GET /api/harness/audit-chain?task= verifies the task's audit.jsonl.
//   - POST /api/traffic/replay replays one recorded exchange and reports
//     whether it reproduced the original.
//   - GET /api/report/pentest?task= renders the professional report
//     template (report.PentestMarkdown).
package server

import (
	"log"
	"strings"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/evidence"
	"github.com/Autumn-27/artex/harness/verify"
)

// firstNonEmpty returns the first non-blank string, or "".
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// findingEvidenceStatus 把一条发现的证据信号折算成报告门状态（ADR-0009）。
// 规则唯一定义在 harness/verify.EvidenceStatus；这里只负责组装信号：流量绑定数
// 与「存在 reproduced 复测」布尔（列表查询已算好，避免逐条查复测表）。
func findingEvidenceStatus(bindings int, reproduced bool) (bool, string) {
	return verify.EvidenceStatus(verify.Input{
		EvidenceBindings: bindings,
		Retest:           verify.ReproducedVerdict(reproduced),
	})
}

// findingVerifyGate builds the gate input for one finding from the
// database: traffic bindings count (GetFinding.TrafficCount), repro text
// (report or evidence), and the latest retest verdict.
func (s *Server) findingVerifyGate(f *db.DBFinding, humanOverride string) (verify.Decision, error) {
	in := verify.Input{
		Severity:         f.Severity,
		EvidenceBindings: f.TrafficCount,
		HasRepro:         strings.TrimSpace(f.Report) != "" || strings.TrimSpace(f.Evidence) != "",
		HumanOverride:    humanOverride,
	}
	retests, err := s.m.pg.ListFindingRetests(f.ID)
	if err != nil {
		return verify.Decision{}, err
	}
	for _, r := range retests {
		if r.Verdict != "" {
			in.Retest = verify.RetestVerdict(r.Verdict)
			break
		}
	}
	return verify.Check(in), nil
}

// auditAppend writes one entry to the task's audit.jsonl. It never fails
// a request: a corrupt chain is logged (and surfaced by the audit-chain
// endpoint), not silently ignored.
func (s *Server) auditAppend(taskID int64, kind evidence.AuditKind, actor, summary string, findingID int64, refs []string) {
	if taskID <= 0 {
		return
	}
	if _, err := evidence.AppendToFile(s.m.dir, taskID, kind, actor, summary, findingID, refs); err != nil {
		log.Printf("[audit] task=%d kind=%s: %v", taskID, kind, err)
	}
}
