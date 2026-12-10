// Package verify is the independent verification gate (stage 2, P1).
//
// Upstream's db/evidence_integrity.go is explicit that it is a REPORT,
// not a gate: a finding with no traffic evidence can still be marked
// confirmed, and a retest verdict of "inconclusive" changes nothing.
// This package turns that report into an enforced decision, in pure
// functions (no DB, no network) so the server handler and tests share
// exactly the same rule:
//
//	A finding may be marked confirmed only if ALL of:
//	  1. it has at least one bound traffic-evidence snapshot, and
//	  2. it has reproduction steps (non-empty report/evidence text), and
//	  3. the latest independent retest reproduced it (verdict "reproduced"),
//	     OR a human overrode the gate with an explicit, recorded reason.
//
// An override is not a bypass: it must carry a reason, it is recorded in
// the audit chain (evidence.AuditHumanOverride), and the report marks the
// finding as human-overridden so a reader can tell it apart from a
// retest-verified one.
//
// The gate only guards the transition TO confirmed. Moving a confirmed
// finding to fixed / resolved / false_positive / ignored is always
// allowed (those are human triage, not new claims), and moving a
// suspected finding to false_positive is the correct outcome when the
// retest did NOT reproduce it.
package verify

import (
	"fmt"
	"strings"
)

// RetestVerdict mirrors db FindingRetest verdicts.
type RetestVerdict string

const (
	RetestReproduced   RetestVerdict = "reproduced"
	RetestFixed        RetestVerdict = "fixed"
	RetestInconclusive RetestVerdict = "inconclusive"
	RetestNone         RetestVerdict = ""
)

// Input is everything the gate needs about one finding.
type Input struct {
	// Severity must be critical/high/medium/low (db.ValidSeverity).
	Severity string
	// EvidenceBindings is the count of bound traffic-evidence snapshots.
	EvidenceBindings int
	// HasRepro is true when the finding carries reproduction steps
	// (report or evidence text, non-empty after trimming).
	HasRepro bool
	// Retest is the latest independent retest verdict, "" when never retested.
	Retest RetestVerdict
	// HumanOverride, when set, must carry Reason. It records a human
	// decision to confirm despite a failed/missing retest.
	HumanOverride string
}

// Decision is the gate outcome. Reasons lists every failing check, in
// check order, so the API can return them verbatim.
type Decision struct {
	Allow   bool
	Reasons []string
	// Overridden is true when Allow rests on a human override.
	Overridden bool
}

// Check decides whether a finding may be marked confirmed.
func Check(in Input) Decision {
	var reasons []string
	switch strings.ToLower(strings.TrimSpace(in.Severity)) {
	case "critical", "high", "medium", "low":
	default:
		reasons = append(reasons, fmt.Sprintf("严重等级无效：%q（应为 critical/high/medium/low）", in.Severity))
	}
	if in.EvidenceBindings <= 0 {
		reasons = append(reasons, "无流量证据绑定：先用 bind_finding_traffic 绑定已核实的流量，再确认")
	}
	if !in.HasRepro {
		reasons = append(reasons, "无复现步骤：报告/证据为空，无法复核")
	}
	override := strings.TrimSpace(in.HumanOverride)
	if in.Retest != RetestReproduced {
		switch in.Retest {
		case RetestNone:
			reasons = append(reasons, "未独立复测：先发起复测并得到 reproduced 结论")
		case RetestFixed:
			reasons = append(reasons, "复测结论为 fixed：漏洞已修复，不应再标记为已确认")
		case RetestInconclusive:
			reasons = append(reasons, "复测结论为 inconclusive：未复现也未证伪，需人工判定")
		default:
			reasons = append(reasons, fmt.Sprintf("复测结论未知：%q", string(in.Retest)))
		}
	}
	if len(reasons) == 0 {
		return Decision{Allow: true}
	}
	if override == "" {
		return Decision{Allow: false, Reasons: reasons}
	}
	// Human override: allowed, but only with a reason, and flagged.
	return Decision{Allow: true, Overridden: true,
		Reasons: append([]string{"人工越过验证门：" + override}, reasons...)}
}

// EvidenceStatus 报告门（ADR-0009）：一条发现是否被真实利用或独立复测证明。
//
// 与 Check 的分工：Check 守的是处置状态迁移（→confirmed 需要全套证据或人工
// override）；这里守的是【结论资格】——统计、导出与正式报告只把已验证计入
// 正式结论，待验证只作候选附录。两门共用同一组信号（EvidenceBindings / Retest），
// 不另立第二套判据，避免口径漂移。
//
// 判定信号（历史事实口径）：
//   - Retest == reproduced：独立复测曾复现该漏洞（不论之后是否 fixed——它确实被利用过）；
//   - EvidenceBindings > 0：绑有真实流量证据快照（请求/响应可复核）。
//
// 任一成立即 verified。source 返回 "traffic" / "retest" / "traffic+retest" / ""，
// 供界面与报告标注验证来源；人工越过确认门（Check 的 Overridden）的发现证据信号
// 仍为空——报告面如实标「人工确认」，不冒充证据验证。
func EvidenceStatus(in Input) (verified bool, source string) {
	traffic := in.EvidenceBindings > 0
	retest := in.Retest == RetestReproduced
	switch {
	case traffic && retest:
		return true, "traffic+retest"
	case retest:
		return true, "retest"
	case traffic:
		return true, "traffic"
	default:
		return false, ""
	}
}

// ReproducedVerdict 把「存在 reproduced 复测」的布尔信号转回 RetestVerdict，
// 供只读侧（列表/导出）按 EvidenceStatus 判定时组装 Input；它不携带 fixed/
// inconclusive 等后续状态——那是确认门（Check，看最新结论）才关心的。
func ReproducedVerdict(reproduced bool) RetestVerdict {
	if reproduced {
		return RetestReproduced
	}
	return RetestNone
}

// RiskScore maps a severity to a CVSS-style numeric band. It is a
// coarse, documented mapping for report ordering — not a CVSS calculation:
// the harness does not score vectors, it only orders by declared severity.
func RiskScore(severity string) (low, high float64, ok bool) {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return 9.0, 10.0, true
	case "high":
		return 7.0, 8.9, true
	case "medium":
		return 4.0, 6.9, true
	case "low":
		return 0.1, 3.9, true
	default:
		return 0, 0, false
	}
}

// RiskLabel is the Chinese label for a severity, for report tables.
func RiskLabel(severity string) string {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return "严重"
	case "high":
		return "高危"
	case "medium":
		return "中危"
	case "low":
		return "低危"
	default:
		return "未评级"
	}
}

// Rank orders severities for report sorting (lower = more severe).
func Rank(severity string) int {
	switch strings.ToLower(strings.TrimSpace(severity)) {
	case "critical":
		return 0
	case "high":
		return 1
	case "medium":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

// AllowTransition reports whether a finding may move from one triage
// state to another. The only guarded transition is * -> confirmed,
// which must go through Check; every other transition is human triage
// and is allowed (including confirmed -> false_positive, which is how a
// retest that failed to reproduce is recorded).
func AllowTransition(from, to string, gate Decision) (bool, string) {
	from, to = strings.ToLower(strings.TrimSpace(from)), strings.ToLower(strings.TrimSpace(to))
	if from == to {
		return true, ""
	}
	if to == "confirmed" {
		if !gate.Allow {
			return false, "验证门未通过：" + strings.Join(gate.Reasons, "；")
		}
		return true, ""
	}
	// No other transition is gated.
	return true, ""
}
