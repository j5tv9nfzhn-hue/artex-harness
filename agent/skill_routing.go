package agent

// 技能路由纪律（ADR-0010 的第三部分）：让模型在正确的时间载入正确的技能。
//
// 技能清单本身只有 name+description；没有纪律段时模型的表现是随机的——跳过
// 侦察直接打、一次叠两个验证技能、验证完忘了证据标准、不调用就上报。这里
// 用一段短系统提示把阶段顺序、选择规则、重复规则和运行时能力写清楚。段只在
// 本轮实际带 Skill 工具时注入（没可见技能就不占上下文）。
//
// 运行时能力行来自 host 注入的 resolver（流量捕获、browser MCP 是否可用），
// 技能正文里引用这些工具时模型能知道当下能不能用，而不是照着技能空打。

import (
	"fmt"
	"strings"

	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

// SkillRuntime 是本轮的能力事实，用于生成能力行。
type SkillRuntime struct {
	Traffic bool // 流量捕获开（bind_finding_traffic / traffic_* 可用）
	Browser bool // browser MCP 已连通（浏览器工具可用）
}

// skillRoutingSpec 生成技能使用纪律段。技能名写死在这里，但由测试与 skills/
// 目录互校，增删技能必须同步（路由表漂移时资产测试先红）。
func skillRoutingSpec(rt SkillRuntime) string {
	var b strings.Builder
	b.WriteString("\n\n## 技能使用纪律（技能是纪律，不是装饰）\n\n")
	b.WriteString("阶段主线，进入下一阶段前先拿到本阶段产物：\n")
	b.WriteString("1. 侦察：`web-blackbox-recon` / `subdomain-asm` / `api-recon` / `apk-recon`，产物是攻击面清单；\n")
	b.WriteString("2. 分流：按清单里每条入口的证据轮廓，选**一个**验证技能；\n")
	b.WriteString("3. 验证：同一类漏洞同一时刻只载一个技能，判据不成立先按它的升级阶梯换变量，不叠第二个技能；\n")
	b.WriteString("4. 证据：任何验证有结论（成立或否定）后载 `exploit-evidence-standard`；\n")
	b.WriteString("5. 报告：准备 `report_finding` / `update_finding_report` 前载 `blackbox-report-writer`。\n")
	b.WriteString("工具类按需：`playwright-cli`（浏览器驱动）、`scopesentry`（仅当 ScopeSentry MCP 已配置）。\n\n")
	b.WriteString("**不调技能**：闲聊、平台操作、已有结论只改写、单条命令问答。\n\n")
	b.WriteString("分流表（按入口的证据轮廓查；一行只指向一个技能）：\n")
	b.WriteString("- 参数进查询/排序 → `sqli-test`；回答或字段被 HTML 渲染 → `xss-test`；\n")
	b.WriteString("- URL/回调/抓取类参数 → `ssrf-test`；对象 id 或角色差异 → `idor-access-control`；\n")
	b.WriteString("- 登录/找回/MFA/OAuth/JWT → `auth-session-test`；上传/下载/路径参数 → `file-and-path-test`；\n")
	b.WriteString("- 模板、XML、系统命令拼接 → `server-side-injection-test`；代理链解析差异 → `http-smuggling-test`；\n")
	b.WriteString("- CDN/反代缓存 → `cache-poison-test`；限次/余额/唯一性并发 → `race-condition-test`；\n")
	b.WriteString("- 元数据/k8s/桶/容器面板 → `cloud-infra-test`；IdP/租户/SSO → `enterprise-identity-test`；\n")
	b.WriteString("- CI/CD 面板/Actuator/webhook → `cicd-test`；聊天/摘要/RAG/模型 API → `llm-app-test`。\n")
	b.WriteString("先读候选 description 的时机/前提句，选前提全部满足且更**具体**的那个；")
	b.WriteString("同一技能已载过不重复载；载入后按步骤与判据执行，产物落工作目录；证据不够按证据技能降级为候选，不硬报。\n\n")
	traffic := "关（绑定流量证据不可用：证据走命令输出+复测，或提醒用户开启流量捕获）"
	if rt.Traffic {
		traffic = "开（验证时按证据标准绑定流量，`traffic_search`/`bind_finding_traffic` 可用）"
	}
	browser := "不可用（XSS 执行证明等改用响应原文+复现说明，结论标候选）"
	if rt.Browser {
		browser = "可用（XSS 等执行证明用浏览器快照）"
	}
	fmt.Fprintf(&b, "本轮能力：流量捕获 %s；浏览器工具 %s。技能内容与能力不符时以能力为准调整。", traffic, browser)
	return b.String()
}

// hasSkillTool 报告本轮工具面是否含技能 meta-tool（AugmentTools 在可见技能
// 非空时才注入它）。
func hasSkillTool(tools []actool.CoreTool) bool {
	for _, t := range tools {
		if t.Name() == "Skill" {
			return true
		}
	}
	return false
}
