package agent

// Conversation findings: the chat runtime has no task/exploration graph, but a
// confirmed vulnerability still has to reach the findings panel. This tool
// writes a standalone findings row attributed to the conversation. Subagents
// receive the same tool through their parent tool pool.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Autumn-27/artex/db"
	acperm "github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

const conversationFindingGuidance = "\n\n**漏洞上报**：确认漏洞（真实触发、拿到可复现证据）后用 `report_finding` 登记；" +
	"无需任务上下文，发现面板会直接显示。只有证据充分的结论才报，嫌疑未证实请继续验证。"

func conversationFindingTool(agentKey string, convID int64, report func(context.Context, db.RecordFindingInput) (int64, error)) actool.CoreTool {
	schema := obj(map[string]any{
		"vulnclass": str("漏洞类别，例如 SQL 注入 / 越权 / 信息泄露"),
		"name":      str("漏洞名称（可读标题，可选）"),
		"severity": map[string]any{"type": "string", "enum": []string{"critical", "high", "medium", "low"},
			"description": "严重程度：critical 严重 / high 高 / medium 中 / low 低"},
		"summary":   str("一句话结论：哪里、什么条件、造成什么影响"),
		"evidence":  str("可复现证据：命令与关键输出、请求/响应、PoC 步骤。无证据的猜测不要上报。"),
		"asset_ids": map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "可选：受影响的资产 id"},
	}, "vulnclass", "severity", "summary")
	return actool.Build(actool.Spec{
		Name:        "report_finding",
		Description: "登记一个已确认的漏洞。对话与子代理都可用；返回 finding_id，发现面板立即可见。只有真实触发并有可复现证据时才调用。",
		Schema:      schema,
		Permissions: func(context.Context, json.RawMessage, acperm.Context) acperm.Decision {
			return acperm.Allowed()
		},
		Run: func(ctx context.Context, in json.RawMessage, _ *actool.ToolContext) (actool.Result, error) {
			var a struct {
				VulnClass, Name, Severity, Summary, Evidence string
				AssetIDs                                     []json.RawMessage `json:"asset_ids"`
			}
			if err := json.Unmarshal(in, &a); err != nil {
				return actool.Errorf(err.Error()), nil
			}
			severity := strings.ToLower(strings.TrimSpace(a.Severity))
			switch severity {
			case "critical", "high", "medium", "low":
			default:
				return actool.Errorf("severity 必须是 critical / high / medium / low"), nil
			}
			if strings.TrimSpace(a.VulnClass) == "" || strings.TrimSpace(a.Summary) == "" {
				return actool.Errorf("vulnclass 与 summary 不能为空"), nil
			}
			if report == nil {
				return actool.Errorf("漏洞存储不可用，未登记"), nil
			}
			id, err := report(ctx, db.RecordFindingInput{
				ConversationID: convID, VulnClass: strings.TrimSpace(a.VulnClass),
				Name: strings.TrimSpace(a.Name), Severity: severity,
				Summary: strings.TrimSpace(a.Summary), Evidence: a.Evidence,
				Worker: agentKey, AssetIDs: pidList(a.AssetIDs),
			})
			if err != nil {
				return actool.Errorf("登记失败：" + err.Error()), nil
			}
			return actool.Text(fmt.Sprintf("finding recorded: %d\n漏洞已登记到发现面板（conversation_id=%d）。", id, convID)), nil
		},
	})
}

// conversationListFindingsTool is the conversation-surface list_findings: the
// domain variant reads the exploration graph (nil store in chat -> always an
// error, which sent models into retry loops trying legacy tools). This one
// reads the conversation's standalone findings directly.
func conversationListFindingsTool(convID int64, list func(context.Context, int64) ([]*db.DBFinding, error)) actool.CoreTool {
	return readTool("list_findings",
		"列出本对话已登记的确认漏洞（仅本对话；上报前先查避免重复登记）。",
		obj(map[string]any{}),
		func(ctx context.Context, _ json.RawMessage) (actool.Result, error) {
			if list == nil {
				return actool.Errorf("漏洞列表不可用"), nil
			}
			fs, err := list(ctx, convID)
			if err != nil {
				return actool.Errorf("查询漏洞失败："+err.Error()), nil
			}
			out := make([]map[string]any, 0, len(fs))
			for _, f := range fs {
				out = append(out, map[string]any{
					"finding_id": f.ID, "vulnclass": f.VulnClass, "name": f.Name,
					"severity": f.Severity, "summary": firstLine(f.Summary, 120), "status": f.Status,
				})
			}
			return jsonResult(out)
		})
}
