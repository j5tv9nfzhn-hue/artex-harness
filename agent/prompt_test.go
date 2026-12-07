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
