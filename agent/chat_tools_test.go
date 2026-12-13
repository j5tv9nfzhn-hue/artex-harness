package agent

import (
	"context"
	"encoding/json"
	"testing"

	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

func fakeTool(name string) actool.CoreTool {
	return actool.Build(actool.Spec{
		Name: name,
		Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
			return actool.Text("ok"), nil
		},
	})
}

// Conversations have no exploration graph: the dual-graph tool set must never
// reach ChatAgent even when the tools table binds it to the agent key.
func TestFilterConversationToolsDropsDualGraph(t *testing.T) {
	in := []actool.CoreTool{
		fakeTool("graph_overview"), fakeTool("list_facts"), fakeTool("node_detail"),
		fakeTool("expand_digest"), fakeTool("add_hint"), fakeTool("set_goals"),
		fakeTool("set_constraints"), fakeTool("record_fact"),
		fakeTool("Bash"), fakeTool("insert_assets"), fakeTool("report_finding"),
		fakeTool("list_assets"), fakeTool("Agent"),
	}
	out := filterConversationTools(in)
	want := map[string]bool{"Bash": true, "insert_assets": true, "report_finding": true, "list_assets": true, "Agent": true}
	if len(out) != len(want) {
		names := []string{}
		for _, tool := range out {
			names = append(names, tool.Name())
		}
		t.Fatalf("kept = %v, want only %v", names, want)
	}
	for _, tool := range out {
		if conversationExcludedTools[tool.Name()] {
			t.Fatalf("excluded tool %q survived the filter", tool.Name())
		}
	}
}
