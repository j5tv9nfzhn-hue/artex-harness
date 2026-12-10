package report

import (
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

// ADR-0009 报告门:汇总报告的等级计数与正式明细只计已验证（绑流量证据或有
// reproduced 复测）；待验证只进附录，不冒充正式结论。
func TestFindingsMarkdownGatePartitionsVerified(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	fs := []*db.DBFinding{
		{ID: 1, Name: "流量已验证高危", VulnClass: "SQL 注入", Severity: "critical", Status: "confirmed", Summary: "s1", TrafficCount: 1, CreatedAt: now},
		{ID: 2, Name: "复测已验证", VulnClass: "越权", Severity: "high", Status: "pending", Summary: "s2", RetestReproduced: true, CreatedAt: now},
		{ID: 3, Name: "仅文字证据", VulnClass: "信息泄露", Severity: "low", Status: "pending", Summary: "s3", Evidence: "命令输出显示……", CreatedAt: now},
		{ID: 4, Name: "无证据猜想", VulnClass: "未分类", Severity: "medium", Status: "pending", Summary: "s4", CreatedAt: now},
	}
	md := FindingsMarkdown(fs, now)

	if !strings.Contains(md, "发现总数**：4 个（已验证 2 个 · 待验证候选 2 个）") {
		t.Fatalf("headline does not partition verified/unverified:\n%s", md)
	}
	// 摘要等级计数只计已验证：critical=1、high=1、medium=0、low=0。
	for _, want := range []string{"| 严重 | 1 |", "| 高危 | 1 |", "| 中危 | 0 |", "| 低危 | 0 |"} {
		if !strings.Contains(md, want) {
			t.Fatalf("summary missing %q:\n%s", want, md)
		}
	}
	detailIdx := strings.Index(md, "## 已验证漏洞明细")
	appendixIdx := strings.Index(md, "## 附录：待验证候选")
	if detailIdx < 0 || appendixIdx < 0 || appendixIdx < detailIdx {
		t.Fatalf("missing verified section or appendix (detail=%d appendix=%d):\n%s", detailIdx, appendixIdx, md)
	}
	for _, title := range []string{"流量已验证高危", "复测已验证"} {
		if i := strings.Index(md, title); i < detailIdx || i > appendixIdx {
			t.Fatalf("verified %q should be in detail section, found at %d:\n%s", title, i, md)
		}
	}
	for _, title := range []string{"仅文字证据", "无证据猜想"} {
		if i := strings.Index(md, title); i < appendixIdx {
			t.Fatalf("unverified %q must only appear in appendix, found at %d:\n%s", title, i, md)
		}
	}
}

func TestFindingsCSVAndSingleCarryVerification(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	verified := &db.DBFinding{ID: 1, Name: "已绑流量", Severity: "high", Status: "pending", TrafficCount: 2, CreatedAt: now}
	unverified := &db.DBFinding{ID: 2, Name: "仅文字", Severity: "low", Status: "pending", Evidence: "x", CreatedAt: now}

	csv := string(FindingsCSV([]*db.DBFinding{verified, unverified}))
	if !strings.Contains(csv, "已验证,验证来源") || !strings.Contains(csv, ",是,流量证据") || !strings.Contains(csv, ",否,") {
		t.Fatalf("csv missing verification columns:\n%s", csv)
	}

	single := SingleFindingMarkdown(unverified, now)
	if !strings.Contains(single, "验证状态**：待验证（无流量绑定、无复测复现）") {
		t.Fatalf("single unverified finding should be labelled 待验证:\n%s", single)
	}
	single = SingleFindingMarkdown(verified, now)
	if !strings.Contains(single, "验证状态**：已验证（流量证据）") {
		t.Fatalf("single verified finding should be labelled 已验证:\n%s", single)
	}
}
