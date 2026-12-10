# ADR-0010 · 内置黑盒技能库：让新手借纪律成为精准专家

- 日期：2026-12-09
- 状态：已接受（本轮施工）
- 关联：[0005 借鉴边界](0005-harness-maturity-and-borrowing-boundary.md)（只借设计不复制代码） ·
  [0009 利用验证门](0009-exploit-verification-gate.md)（证据标准技能与报告门的衔接） ·
  既有技能机制（agentskills.io 格式、渐进披露、`agent_skill_visibility` 绑定）

## 背景

产品承诺「便于小白与新手使用」，而小白与专家的差距不在工具而在**纪律**：探测点选择、
差分判据、假阳性甄别、证据标准。技能机制（按需加载的说明包，模型只先看到
name+description）正好承载这类纪律。现状仅 3 个技能（api-recon / playwright-cli /
scopesentry），漏洞验证与报告完全靠模型自由发挥，产出品质随机。

参考 claude-hadbug（recon / subdomain-enum / xss / sqli / ssrf / report-writer 的
bug-bounty 技能集）与 claude-red 一系（威胁建模、攻击面枚举、分诊）的公开分类，
按 ADR-0005 只借分类骨架、全部内容中文自写。

## 决定

建立 11 个内置技能，三段式：

1. **通用纪律**（全程默认可见）：`web-blackbox-recon`（侦察与攻击面测绘）、
   `exploit-evidence-standard`（证据分级与分诊，对接 ADR-0009 报告门）、
   `blackbox-report-writer`（面向修复的报告写作与自查清单）；
2. **资产面**：`subdomain-asm`（归属判定优先的枚举纪律）；
3. **漏洞类**：`sqli-test` / `xss-test` / `ssrf-test` / `idor-access-control` /
   `auth-session-test` / `file-and-path-test` / `server-side-injection-test`。
   每个技能固定四段：探测点选择 → 分型判据（必须差分的判定标准）→ 假阳性
   甄别 → 证据要求；

统一约定：description 写「何时用」触发条件（模型唯一触发依据）；判定标准一律
落到可重复的差分或执行证明；证据段直接引用验证门的信号（流量绑定/复测），
纯文字主张只算候选。

默认可见性：全部绑定 `harness`（控制台对话默认 agent）与 `pentest`（平台操作
助手 `auto` 不渗透，不挂）。`playwright-cli` 同为默认可见
（黑盒执行证明需要浏览器，MCP 未配时技能内写回退）。`scopesentry` 保持手动
（依赖外部实例）。非 HTTP 场景由证据技能的"候选/复测"路径承接。

## 顺带修复

- `App.jsx` 新建对话传 `agent_key:"harness"`，但内置 agent 种子表无 `harness`
  行，纯新库上 POST /api/conversations 会被判 404。补种子行；
- 工具绑定面同步：`builtinToolsByAgent` 与 traffic 工具默认绑定加入
  harness/pentest，并为存量库加一次性迁移（`harness_default_bindings_v1`），
  否则对话默认 agent 拿不到资产/漏洞/流量工具。

## 第二批：外部生态对照（2026-12-09 调研）

对照了开源社区现存红队技能库：elementalsouls/Claude-BugHunter（36.9k★，MIT+CC BY 4.0）、
SnailSploit/Claude-Red（12k★，MIT）、trailofbits/skills（8.7k★，CC-BY-SA-4.0，白盒为主）。

决议：**不全量安装**（163 个英文技能与内置技能重叠、爆 8K 列表预算、英文描述在中文
对话下触发差、不知道验证门与流量工具接口）。只做两件事：

1. 按其分类**补我们确认的缺口面**，中文四段结构自写：`http-smuggling-test`、
   `cache-poison-test`、`race-condition-test`、`cloud-infra-test`（元数据/IAM/k8s 合并）、
   `enterprise-identity-test`（M365/Entra/Okta 合并）、`apk-recon`、`cicd-test`、`llm-app-test`；
2. 修订 `exploit-evidence-standard`：逐节吸收 Claude-BugHunter 的 `evidence-hygiene`
   （脱敏分类、截图顺序、提交后轮换）、`triage-validation`（层序陷阱、越权双账号
   硬规则、始终拒绝/链式清单、撤回纪律）、`exploit-completion`（发送前声明、
   两次失败换变量、升级阶梯），内容为中文重写；文件前缀注明 CC BY 4.0 来源。

## 第三部分：触发纪律（2026-12-09 追加）

「有技能」不等于「会在对的时候用」。在 ChatAgent 系统提示追加技能路由段
（`agent/skill_routing.go`），仅在本轮工具面实际带 Skill meta-tool 时注入：

- 阶段主线（侦察 → 分流 → 单技能验证 → 证据 → 报告）与每阶段产物；
- 分流表：每条证据轮廓只指向一个具体技能，覆盖全部验证技能，防止同类叠载；
- 重复规则：同技能已载不重复载；验证有结论后必载证据技能、上报前必载报告技能；
- 运行时能力行：流量捕获开/关、浏览器工具可用/不可用，由 host 每轮读取
  （`server/skill_caps.go`），与技能引用不一致时以能力为准；
- 不调技能的情形（闲聊/平台操作/改写/单问单答）。

触发词纪律进测试：枚举描述必须含「何时用」句式；路由段与 `skills/` 目录
互校（增删技能不同步路由表先红）。两条旧描述（api-recon、playwright-cli）
顺带改为时机式中文。

## 不做什么

- 不复制 claude-hadbug/claude-red 文本与脚本；不引入其依赖；
- 不为每个技能配自动化脚本（先用说明纪律，脚本按实战缺口后补）；
- 不做技能市场/云同步。

## 后果与验证

- 技能注册表列表有预算降级（超预算转 name-only），14 个技能仍在描述预算内；
- 资产测试（`agent/skill_assets_test.go`）：全部可加载、name=目录名、description
  有长度下限；种子测试（`db/agents_seed_test.go`）：harness 行存在且默认技能齐全。
