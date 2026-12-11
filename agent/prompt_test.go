package agent

import (
	"strings"
	"testing"
)

func TestRenderSystemOverrideAndFallback(t *testing.T) {
	t.Cleanup(func() { PromptOverride = nil })

	// no override → built-in default
	PromptOverride = nil
	if got := renderSystem("planner", "DEFAULT", PlannerVars{Goal: "g"}); got != "DEFAULT" {
		t.Fatalf("no override should give default, got %q", got)
	}

	// override → rendered with vars
	PromptOverride = func(k string) (string, bool) {
		if k == "planner" {
			return "目标:{{.Goal}} 范围:{{.Scope}}", true
		}
		return "", false
	}
	if got := renderSystem("planner", "DEFAULT", PlannerVars{Goal: "拿下X", Scope: "*.x.com"}); got != "目标:拿下X 范围:*.x.com" {
		t.Fatalf("override render: %q", got)
	}

	// override referencing a non-catalog var → execution error → fallback to default
	PromptOverride = func(k string) (string, bool) { return "{{.NotInCatalog}}", true }
	if got := renderSystem("planner", "DEFAULT", PlannerVars{Goal: "x"}); got != "DEFAULT" {
		t.Fatalf("bad var should fall back to default, got %q", got)
	}

	// chatSystem path (survives ADR-0006 去双轨): DB body is honored, then the
	// code-owned workdir spec tail is ALWAYS appended — editing the body can't
	// drop it. (Former plannerSystem/workerSystem assertions were removed with
	// those agents.)
	PromptOverride = func(k string) (string, bool) { return "CHAT {{.DataDir}}", true }
	got := chatSystem("custom", "/data", "/data/sessions/conv-1")
	if !strings.HasPrefix(got, "CHAT /data") {
		t.Fatalf("chatSystem body not honored: %q", got)
	}
	if !strings.Contains(got, "文件输出规约") || !strings.Contains(got, "/data/sessions/conv-1") {
		t.Fatalf("chatSystem missing code-owned workdir tail: %q", got)
	}
}

// TestDefaultConversationAgentKeepsPentestRole locks the fix for the default
// console conversation (agent_key="harness"): with no DB prompt row it must use
// the same ARTEX authorized-pentest role as the pentest agent, never the generic
// assistant starter. Falling back to the generic body made the default work
// surface apply ordinary assistant safety boundaries on authorized tests.
func TestDefaultConversationAgentKeepsPentestRole(t *testing.T) {
	prev := PromptOverride
	t.Cleanup(func() { PromptOverride = prev })
	PromptOverride = nil

	for _, key := range []string{"harness", "pentest"} {
		got := chatSystem(key, "/data", "/data/sessions/conv-1")
		if !strings.Contains(got, "授权渗透测试系统的") {
			t.Fatalf("%s: missing authorized-pentest role: %q", key, got)
		}
		if !strings.Contains(got, "只在授权范围内操作") {
			t.Fatalf("%s: missing ARTEX scope line: %q", key, got)
		}
		if strings.Contains(got, "你是一个乐于助人的 AI 助手") {
			t.Fatalf("%s: fell back to the generic assistant prompt", key)
		}
	}

	// Custom agents keep the generic starter; only the built-in pentest-capable
	// conversation agents get the ARTEX role.
	custom := chatSystem("custom", "/data", "/data/sessions/conv-1")
	if !strings.Contains(custom, DefaultAssistantPrompt) {
		t.Fatalf("custom agent should keep the generic assistant fallback: %q", custom)
	}

	// A DB-stored body still takes precedence over the new fallback.
	PromptOverride = func(k string) (string, bool) {
		if k == "harness" {
			return "DB HARNESS {{.DataDir}}", true
		}
		return "", false
	}
	if got := chatSystem("harness", "/data", "/data/sessions/conv-1"); !strings.HasPrefix(got, "DB HARNESS /data") {
		t.Fatalf("DB prompt should override the fallback: %q", got)
	}
}

// TestBuiltinPromptSeedsIncludeHarness ensures the startup seeder fills the
// default conversation agent (harness) with the ARTEX pentest body. Existing DBs
// depend on this because SeedPromptIfEmpty only fills an empty current_prompt_id.
func TestBuiltinPromptSeedsIncludeHarness(t *testing.T) {
	seeds := BuiltinPromptSeeds()
	if got := seeds["harness"]; got != pentestDefaultTmpl {
		t.Fatalf("harness seed should be the ARTEX pentest body (want len %d, got %d)", len(pentestDefaultTmpl), len(got))
	}
	if got := seeds["pentest"]; got != pentestDefaultTmpl {
		t.Fatalf("pentest seed changed unexpectedly (want len %d, got %d)", len(pentestDefaultTmpl), len(got))
	}
}
