> **{{STABILITY}}**：这是 artex-harness `{{VERSION}}` 的测试发布，用于评估「对话即任务」运行时与内嵌控制台。请先在隔离环境验证，不建议直接用于生产。

> **适用性说明**：经公开靶场测试验证，本项目已可替代原双图项目（上游 ARTEX 的资产图 + 探索图任务运行时）承担**常规的、已获授权的网站渗透测试**任务；历史任务/图谱数据保留只读，不再作为运行时依赖。使用范围严格限于已获明确授权的目标。

## 版本定位

artex-harness 是一个面向**已获明确授权**的安全测试场景的单进程 Go 服务：HTTP JSON API、agent 运行时与内嵌 React 19 控制台打包在同一个二进制中；任务、对话、活动、图谱、审批与发现落 PostgreSQL，transcript、检查点、截图与证据落本地数据目录。

本版本的核心产品面是**「对话即任务」**：新建对话、发消息即开始一轮，模型与推理深度属于对话本身；每轮分配 revision 并做工作区快照，因此轨迹与回放对对话直接生效；检查点快照只作为消息气泡回滚的文件部分（ADR-0011），没有独立页面或接口。

## 主要能力

- **对话运行时**：多轮续聊、停止生成与草稿保留、运行中插队/立即打断、回合回滚、附件上传、对话级模型与思考深度、80% 自动上下文压缩、上下文占用与输出速度显示。
- **子代理委派**：`general` / `explore` / `verify` 三类；前台等待与后台运行；完成通知在父轮次运行中即注入；子代理可插队；独立上下文、实时进度、并发上限、不可递归、无墙钟预算。
- **报告与技能**：发现分「已验证 / 待验证」，正式统计与导出只计已验证；22 个内置技能，按 description 与阶段路由自动触发；`report_finding` 支持流量自动关联。
- **审批门**：规则编译与 `allow/ask/deny`；事件流内就地允许/拒绝；子代理继承同一 hooks，审批门是唯一否决点。
- **观测与回放**：revision、轨迹、回放、每轮快照与消息回滚（检查点无独立页面）；可见压缩过程与压缩后工作集回填；能力与就绪自检。
- **工作台与存储**：会话文件树、预览、终端（人工执行留痕）；数据目录占用、垃圾桶、恢复、复制与移动。
- **安全与边界**：JWT 鉴权、同源加 CORS 白名单、改密轮换密钥；单实例、单账户部署。

## v{{VERSION}} 主要变化（相对 v0.2.0）

### 报告验证门：无利用，不冒充已验证（ADR-0009）

- 发现新增「已验证 / 待验证」轴：绑有至少一条流量证据，或存在 `verdict=reproduced` 的独立复测，才算已验证；纯文本 `evidence` 只算候选。
- 正式统计、汇总导出与报告只计已验证发现；待验证候选进入附录并给出升级路径。CSV 尾部追加「已验证 / 验证来源」两列，既有列序不变。
- 面板增加行内徽章与「已验证」筛选卡；`report_finding` 登记后按证据文本里的 `METHOD /path`（有 host 则一并匹配）自动关联本对话录制流量，单条发现最多 4 条，未命中静默跳过。
- 人工越过确认门仍标「人工确认」，不冒充证据验证；已登记的原始候选完整保留，不拦登记、不删记录。

### 内置黑盒技能库（ADR-0010）

- 内置技能从 3 个扩充到 22 个：新增侦察、证据标准、报告写作、子域枚举，以及 SQLi / XSS / SSRF / IDOR / 认证会话 / 文件路径 / 服务端注入 / HTTP 走私 / 缓存投毒 / 竞态 / 云与容器 / 企业身份 / APK / CI-CD / LLM 应用等验证技能。
- 每个验证技能按「探测点选择 → 分型判据 → 假阳性甄别 → 证据要求」四段编写；系统提示新增技能路由段（阶段主线、分流表、重复规则、本轮流量/浏览器能力），只在带 Skill 工具时注入。
- `harness` / `pentest` 默认绑定新技能与工具；新库补齐 `harness` agent 种子行，修复纯新库新建对话 404。

### 回合回滚（ADR-0011）

- 任一用户气泡可回滚：撤回该条及之后全部消息/活动/revision，截断 transcript，并把该条文本放回输入框。
- 可勾选同时把会话工作区恢复到该轮开始前的检查点；运行中的轮次拒绝回滚。
- 已登记发现、用量账本与审批记录保留；检查点没有独立页面，只作为回滚的文件部分。

### 对话附件（ADR-0012）

- 输入区「+」改为真实上传（多文件，10 个/次、20MB/个），落会话目录 `uploads/`；发送时以附件清单随消息提交，`@` 仍用于引用会话文件。
- 附件以绝对路径清单交给模型，模型用 Read/Bash 读取；图片只是普通文件，界面显示缩略图，不发送 image 内容块，不做视觉/多模态。

### 运行中插队（ADR-0013）

- 生成中可发 `insert:"steer"`：用户气泡立即落库，指令在当前轮的下一个工具边界作为最高优先级要求送达；轮次先结束则自动开新一轮。
- `insert:"interrupt"` 先停止当前生成，再以新一轮执行；若正在跑 Bash / Write / Edit / Agent / MCP 等不可安全取消的工具，服务端自动降级为 steer，绝不静默杀掉有副作用的工具。
- 子代理同样支持插队：运行中可注入指令，未送达的指令在子代理结束时转投父对话并标注「未送达」；送达写 `steer_ack` 审计行。

### 移除墙钟预算（ADR-0014）

- 主对话与子代理不再有 `run_seconds` / `HARNESS_SUBAGENT_TIMEOUT` 墙钟上限，运行到完成或被显式停止/关闭服务；设置页对应行移除，`agents.run_seconds` 仅保留为历史列。
- 保留 `max_turns`（回合边界收尾，不在工具执行中砍断）。

### LLM 供应商重构（ADR-0015）

- 移除继承自上游的 LLM 轮询/故障转移/熔断/健康分：每次调用只使用当前解析到的一个模型，失败按重试策略重试后如实报错。
- 新增 `llm_providers` 持久连接容器：名称/协议/端点/代理/密钥；模型可自由增删，删除模型不删除供应商，删除默认模型自动提升存活模型，只有空供应商可删除；同名模型按供应商唯一。
- 旧库启动时按原分组键自动回填供应商；拒答检测保留并迁入 `agentsdk/refusal`，不再触发换模型。

### 界面与运行稳定性

- 右侧面板多标签：子代理、工作台、浏览器、系统等可同时打开；子代理详情在独立标签中查看，关闭活动标签后焦点按相邻标签接管。
- 思考过程改为单行流式（呼吸点，不撑高行），点击展开完整推理；结束收成一行，默认折叠，「设置 → 外观」可改为默认展开。
- 压缩可见：历史真正变化后出现居中过程行（微压缩/自动摘要 + 触发 token 数），并回填当前 TodoWrite 计划与最近 5 个会话文件（每个 6KB、总 24KB，限定会话目录），减少压缩后重复侦察。
- 子代理完成通知在父轮次运行中即注入，不再等父轮次结束。
- LLM 流式响应体空闲超时：远端端点默认 180s，本地端点默认不限，`HARNESS_LLM_IDLE_TIMEOUT` 可调/关闭；把「连上但不吐字节」转成可重试错误。
- 修复：控制台 favicon 404；PostgreSQL 启动迁移的 `GROUP BY` 错误（会阻断本版本启动）；文档中检查点、DIFF、子代理包等过时入口说明。

## 升级提示（v0.2.0 → v{{VERSION}}）

- 升级前同时备份 PostgreSQL 与数据目录；启动时自动执行 schema 迁移：新增 `llm_providers` 并回填现有模型连接，同时补齐验证门、回滚与对话字段所需列。
- LLM 不再有故障转移：供应商额度或密钥故障会直接报错，需手动切换模型；每次调用只使用当前解析到的一个模型。
- 主对话与子代理不再自动超时：长任务需要人工「停止生成」或关闭服务。
- 回滚会删除被撤消息之后的活动与 revision，并截断 transcript；勾选文件恢复时还会删除该轮之后新增的会话文件（确认框会提示）。
- 附件落在会话目录 `uploads/`；图片不进入模型视觉输入，模型通过 Read/Bash 读取文件。
- 旧任务数据仍以只读历史保留，控制台不提供任务运行时。

## 交付物

共 **6 个平台包**（Linux / macOS / Windows × amd64 / arm64）：

| 平台 | 下载 |
|---|---|
| Windows amd64 | [`artex-{{VERSION}}-windows-amd64.zip`](https://github.com/{{REPO}}/releases/download/{{TAG}}/artex-{{VERSION}}-windows-amd64.zip) |
| Windows arm64 | [`artex-{{VERSION}}-windows-arm64.zip`](https://github.com/{{REPO}}/releases/download/{{TAG}}/artex-{{VERSION}}-windows-arm64.zip) |
| Linux amd64 | [`artex-{{VERSION}}-linux-amd64.zip`](https://github.com/{{REPO}}/releases/download/{{TAG}}/artex-{{VERSION}}-linux-amd64.zip) |
| Linux arm64 | [`artex-{{VERSION}}-linux-arm64.zip`](https://github.com/{{REPO}}/releases/download/{{TAG}}/artex-{{VERSION}}-linux-arm64.zip) |
| macOS amd64 | [`artex-{{VERSION}}-darwin-amd64.zip`](https://github.com/{{REPO}}/releases/download/{{TAG}}/artex-{{VERSION}}-darwin-amd64.zip) |
| macOS arm64 | [`artex-{{VERSION}}-darwin-arm64.zip`](https://github.com/{{REPO}}/releases/download/{{TAG}}/artex-{{VERSION}}-darwin-arm64.zip) |

校验文件：[`SHA256SUMS`](https://github.com/{{REPO}}/releases/download/{{TAG}}/SHA256SUMS) · [`manifest.json`](https://github.com/{{REPO}}/releases/download/{{TAG}}/manifest.json)

每个包包含可执行文件、启动脚本（`start.sh` / `start.bat`）、`skills/`、配置示例与 README。控制台已通过 `go:embed` 打进二进制，运行预编译包不需要 Go、Node 或 npm。

签名：`{{SIGNING}}`（本版本未配置发布签名密钥，仅提供 SHA-256 校验）。

构建提交：`{{COMMIT}}`

## 验证状态

- **CI 硬门槛**：前端单元测试、构建与提交产物一致性；`go vet`；无数据库单元测试；隔离 PostgreSQL 集成测试；六平台编译与打包。
- **适用性验证**：经公开靶场测试（授权环境）验证，已可替代原双图项目承担常规已授权网站渗透测试任务。
- **本地核对**：`go vet ./...`、`go build ./cmd/artex`、前端 61 项测试通过；已实际启动服务验证 schema 迁移、`/app/` 与 favicon 资源无 404。完整六条手工验收不因这些检查而视为已通过。
- **首发验收**：业主已确认 **2026-12-07 构建**的六条路径（新安装与首个模型激活、首次回复、同一会话连续两轮、停止/恢复/`cancelled`/草稿、重启续聊、审批允许与拒绝）与自动化测试（含隔离 PostgreSQL 集成）通过。该记录早于 ADR-0007：任务侧步骤（恢复原轮次、`cancelled` 等）在当前构建已无对应入口，当前构建需按 [RELEASE-ACCEPTANCE](https://github.com/{{REPO}}/blob/{{TAG}}/docs/RELEASE-ACCEPTANCE.md) 重新复核；不能把历史结论直接当作本版本的端到端证明。逐条验收的详细环境、会话 ID、日志与截图由业主本地保存，未随仓库发布。
- **测试版边界**：真实模型与浏览器行为取决于供应商、网络与运行环境；`/api/health` 只证明服务可用，不等于模型可达。

## 快速开始

1. 阅读 [README](https://github.com/{{REPO}}/blob/{{TAG}}/README.md) 的安装章节；Docker 或本地守护启动均可。
2. 准备 PostgreSQL 14+ 与管理密码；首次打开 `/app/` 设置管理密码（用户名固定 `ARTEX`）。
3. 在「设置 → 供应商与模型」添加真实端点与模型；默认端口 8797，流量录制代理 8798，控制台路径 `/app/`。
4. 新建对话并发送一条消息即可开始；六条验收步骤与判据见 [RELEASE-ACCEPTANCE](https://github.com/{{REPO}}/blob/{{TAG}}/docs/RELEASE-ACCEPTANCE.md)。

## 已知限制

- `{{VERSION}}` 为测试版，接口、数据目录布局与行为可能在后续版本调整；升级前请同时备份 PostgreSQL 与数据目录。
- 单实例、单账户；多个实例不能共享同一数据库。
- 无视觉/多模态：图片按普通文件上传，模型通过 Read/Bash 读取，不发送 image 内容块（ADR-0012）。
- 主对话与子代理无墙钟预算：长任务不会自动超时，需人工停止或关闭服务（ADR-0014）。
- 无 LLM 故障转移：供应商额度/密钥故障直接报错，需手动切换模型（ADR-0015）。
- 浏览器 F12 的结构化 network 面板、任务级权限开关、跨进程停止委派不在本版本范围内（界面已明确标注）。
- 旧 planner/worker 任务仅保留后端与历史数据，控制台默认不展示。
- 网络部署需按 AGPL-3.0 开放对应源码；使用范围限于已获授权的系统，条款见 [DISCLAIMER](https://github.com/{{REPO}}/blob/{{TAG}}/DISCLAIMER.md)。
- 本版本未配置发布签名；请使用 `sha256sum -c SHA256SUMS` 校验下载包。

## 校验与来源

```bash
sha256sum -c SHA256SUMS
```

- 仓库与源码：https://github.com/{{REPO}}
- 架构说明：[ARCHITECTURE.md](https://github.com/{{REPO}}/blob/{{TAG}}/ARCHITECTURE.md)、[docs/16-ARCHITECTURE-DETAIL.md](https://github.com/{{REPO}}/blob/{{TAG}}/docs/16-ARCHITECTURE-DETAIL.md)
- 首发验收：[docs/RELEASE-ACCEPTANCE.md](https://github.com/{{REPO}}/blob/{{TAG}}/docs/RELEASE-ACCEPTANCE.md)
- CI 门槛：[.github/CI.md](https://github.com/{{REPO}}/blob/{{TAG}}/.github/CI.md)
- 许可证：[AGPL-3.0](https://github.com/{{REPO}}/blob/{{TAG}}/LICENSE)
