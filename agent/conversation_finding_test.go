package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Autumn-27/artex/db"
	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

func TestConversationFindingToolRecordsStandalone(t *testing.T) {
	var got db.RecordFindingInput
	tool := conversationFindingTool("harness", 42, func(_ context.Context, in db.RecordFindingInput) (int64, error) {
		got = in
		return 7, nil
	})
	in, _ := json.Marshal(map[string]any{
		"vulnclass": "SQL 注入", "name": "登录框报错注入",
		"severity": "high", "summary": "username 参数可注入", "evidence": "sqlmap: parameter 'username' is vulnerable",
	})
	res, err := tool.Call(context.Background(), in, &actool.ToolContext{})
	if err != nil || res.IsError {
		t.Fatalf("call = %+v, %v", res, err)
	}
	if got.ConversationID != 42 || got.Worker != "harness" || got.Severity != "high" || got.VulnClass != "SQL 注入" {
		t.Fatalf("recorded input = %+v", got)
	}

	bad, _ := json.Marshal(map[string]any{"vulnclass": "XSS", "severity": "urgent", "summary": "x"})
	if res, _ := tool.Call(context.Background(), bad, &actool.ToolContext{}); !res.IsError {
		t.Fatal("invalid severity must be rejected")
	}
}
