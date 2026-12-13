package agent

import (
	"strings"
	"testing"

	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

func TestConversationSubagentDefinitionsAreRecursionSafe(t *testing.T) {
	base := actool.DefaultTools()
	base = append(base, actool.NewRead()) // duplicate name is harmless in a slice
	d := &conversationDelegation{}
	defs := d.definitions(base)
	for _, name := range []string{"general", "explore", "verify"} {
		def, ok := defs[name]
		if !ok {
			t.Fatalf("missing subagent definition %q", name)
		}
		if len(def.Tools) == 0 {
			t.Fatalf("%s has no tools", name)
		}
		for _, toolName := range def.Tools {
			switch toolName {
			case "Agent", "TaskOutput", "TaskStop", "TaskList", "Monitor", "AskUserQuestion":
				t.Fatalf("%s must not receive %s", name, toolName)
			}
		}
	}
	// MCP tools are always reachable by subagents.
	mcp := actool.Build(actool.Spec{Name: "mcp__browser__navigate"})
	defs = d.definitions(append(actool.DefaultTools(), mcp))
	for _, name := range []string{"general", "explore", "verify"} {
		found := false
		for _, toolName := range defs[name].Tools {
			if toolName == "mcp__browser__navigate" {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s missing MCP tool", name)
		}
	}
}

func TestConversationAgentToolExposesBackgroundFlag(t *testing.T) {
	d := &conversationDelegation{key: "conv-1", root: t.TempDir()}
	tool := d.tool(actool.DefaultTools())
	if tool.Name() != "Agent" {
		t.Fatalf("tool name = %q, want Agent", tool.Name())
	}
	props, ok := tool.InputSchema()["properties"].(map[string]any)
	if !ok {
		t.Fatal("schema properties missing")
	}
	for _, key := range []string{"agent_type", "prompt", "run_in_background", "description"} {
		if _, ok := props[key]; !ok {
			t.Fatalf("schema missing %q", key)
		}
	}
	desc, _ := props["run_in_background"].(map[string]any)["description"].(string)
	if !strings.Contains(desc, "notification") && !strings.Contains(desc, "通知") {
		t.Fatalf("background description does not explain completion delivery: %q", desc)
	}
}
