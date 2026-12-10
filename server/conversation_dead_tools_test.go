package server

import (
	"encoding/json"
	"testing"
)

// 对话配置层与运行时对齐（2026-12-09 审计）：filterConversationTools 会在运行时
// 摘掉的图谱工具不允许继续挂在 harness/pentest 的 DB 绑定上；迁移必须解绑它们、
// 保留有效绑定，且一次性 flag 之后的用户重新绑定不被覆盖。
func TestUnbindConversationDeadTools(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	s := &Server{m: m}
	pg := m.pg

	// 工具行平时由 wireTools 播种；本测试直接起行（首插语义一致）。
	for _, key := range []string{"graph_overview", "list_untested_assets", "list_assets"} {
		if err := pg.SeedTool(key, "t", json.RawMessage("{}"), json.RawMessage("[]")); err != nil {
			t.Fatal(err)
		}
	}

	// 制造脏绑定：graph_overview / list_untested_assets 挂到 harness 与 pentest。
	if err := pg.AddAgentToToolBinding("harness", []string{"graph_overview", "list_untested_assets", "list_assets"}); err != nil {
		t.Fatal(err)
	}
	if err := pg.AddAgentToToolBinding("pentest", []string{"graph_overview"}); err != nil {
		t.Fatal(err)
	}
	if err := pg.SetSetting("unbind_conversation_dead_tools_v1", "false"); err != nil {
		t.Fatal(err)
	}
	s.unbindConversationDeadTools()

	check := func(tool, agent string, want bool) {
		t.Helper()
		toolRow, err := pg.GetTool(tool)
		if err != nil || toolRow == nil {
			t.Fatalf("tool %s: %v", tool, err)
		}
		got := contains(toolRow.Agents, agent)
		if got != want {
			t.Fatalf("tool %s bound to %s = %v, want %v (agents=%v)", tool, agent, got, want, toolRow.Agents)
		}
	}
	check("graph_overview", "harness", false)
	check("list_untested_assets", "harness", false)
	check("graph_overview", "pentest", false)
	check("list_assets", "harness", true) // 有效绑定不动

	// 用户迁移后重新绑回 graph_overview → 重启不再解绑。
	if err := pg.AddAgentToToolBinding("harness", []string{"graph_overview"}); err != nil {
		t.Fatal(err)
	}
	s.unbindConversationDeadTools()
	check("graph_overview", "harness", true)
}
