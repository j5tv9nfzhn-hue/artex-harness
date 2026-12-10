package db

import "testing"

// 控制台「新对话」硬编码 agent_key="harness"；agents 表没有该行时纯新库上
// 建对话会被 GetAgentByKey 判 404。种子必须自带该行（ADR-0010 顺带修复）。
func TestSeedProvidesHarnessAgentAndSkillDefaults(t *testing.T) {
	d := testDB(t)

	a, err := d.GetAgentByKey("harness")
	if err != nil {
		t.Fatal(err)
	}
	if a == nil {
		t.Fatal("built-in agent harness missing after seed; POST /api/conversations {agent_key:\"harness\"} would 404")
	}

	names, err := d.AgentSkillNames(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	// 至少覆盖通用纪律三段 + 一个漏洞类技能；scopesentry 保持手动、不计入。
	for _, want := range []string{
		"web-blackbox-recon", "sqli-test", "exploit-evidence-standard",
		"blackbox-report-writer", "playwright-cli",
	} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("harness agent missing default skill %q (have %v)", want, names)
		}
	}
	if len(names) < 18 {
		t.Fatalf("harness agent has %d default skills, want >= 18", len(names))
	}
	for _, want := range []string{"http-smuggling-test", "cloud-infra-test", "llm-app-test"} {
		found := false
		for _, n := range names {
			if n == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("harness agent missing second-batch skill %q", want)
		}
	}
	// 触发型 agent 要带对应纪律技能；harness 要能开交互 shell。
	// reporter/retester 由 server 侧 seedReporterAgent 等创建（不在 db 套件里），
	// 只在已存在时断言，server 集成测试负责它们的存在性。
	for _, pair := range [][2]string{{"reporter", "blackbox-report-writer"}, {"retester", "exploit-evidence-standard"}} {
		a, err := d.GetAgentByKey(pair[0])
		if err != nil {
			t.Fatalf("agent %s: %v", pair[0], err)
		}
		if a == nil {
			continue
		}
		names, err := d.AgentSkillNames(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		ok := false
		for _, n := range names {
			ok = ok || n == pair[1]
		}
		if !ok {
			t.Fatalf("agent %s missing skill %q (have %v)", pair[0], pair[1], names)
		}
	}
	if !a.InteractiveShell {
		t.Fatal("harness interactive_shell must be on")
	}
	// 死角色被禁用，对话角色保持启用。
	for key, want := range map[string]bool{"planner": false, "worker": false, "goals": false, "mainagent": false, "harness": true, "pentest": true} {
		row, err := d.GetAgentByKey(key)
		if err != nil || row == nil {
			t.Fatalf("agent %s: %v", key, err)
		}
		if row.Enabled != want {
			t.Fatalf("agent %s enabled=%v, want %v", key, row.Enabled, want)
		}
	}
}

// 软规则降级：这 11 条内置规则必须 ask（极端集仍 deny 绝不放松）。
func TestSoftInterceptRulesAreAsk(t *testing.T) {
	d := testDB(t)
	for _, name := range softInterceptRuleNames {
		var action string
		if err := d.QueryRow(`SELECT action FROM intercept_rules WHERE name=$1`, name).Scan(&action); err != nil {
			t.Fatalf("rule %q missing: %v", name, err)
		}
		if action != "ask" {
			t.Fatalf("rule %q action=%q, want ask", name, action)
		}
	}
	var hard string
	if err := d.QueryRow(`SELECT action FROM intercept_rules WHERE name='[内置] 递归强制删除 rm -rf'`).Scan(&hard); err != nil || hard != "deny" {
		t.Fatalf("rm -rf must stay deny, got %q err=%v", hard, err)
	}
}
