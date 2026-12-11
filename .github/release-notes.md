> **紧急修复版（Beta）**：这是 artex-harness `{{VERSION}}` 的紧急修复发布，集中修复 0.3.0 的回滚上下文、流式并行工具参数与删除竞态，并补上工具并发设置、过程折叠和滚动记忆。请先在隔离环境验证，不建议直接用于生产。

> **适用性说明**：经公开靶场测试验证，本项目已可替代原双图项目（上游 ARTEX 的资产图 + 探索图任务运行时）承担**常规的、已获授权的网站渗透测试**任务；历史任务/图谱数据保留只读，不再作为运行时依赖。使用范围严格限于已获明确授权的目标。

## 版本定位

artex-harness 是一个面向**已获明确授权**的安全测试场景的单进程 Go 服务：HTTP JSON API、agent 运行时与内嵌 React 19 控制台打包在同一个二进制中；任务、对话、活动、图谱、审批与发现落 PostgreSQL，transcript、检查点、截图与证据落本地数据目录。

本版本是 `v0.3.0` 之后的累积修复/补强版，核心产品面仍是**「对话即任务」**：新建对话、发消息即开始一轮，模型与推理深度属于对话本身；每轮分配 revision 并做工作区快照，轨迹与回放对对话直接生效。本版本重点加固回滚上下文、并行工具调用的流式拼装、工具执行并发控制，以及长任务转录区的折叠与滚动体验。

## 主要能力

- **对话运行时**：多轮续聊、停止生成与草稿保留、运行中插队/立即打断、回合回滚、附件上传、对话级模型与思考深度、80% 自动上下文压缩、上下文占用与输出速度显示；转录区支持过程折叠、整轮工作日志与按对话记忆阅读位置。
- **子代理委派**：`general` / `explore` / `verify` 三类；前台等待与后台运行；完成通知在父轮次运行中即注入；子代理可插队；独立上下文、实时进度、并发上限、不可递归、无墙钟预算；子代理明细按 child 记忆滚动位置。
- **工具并发**：可配置同一轮次内的工具执行并发上限（默认 25）；只读 Bash 命令可安全并行，重定向、命令替换、后台任务等仍独占执行；审批、审计与人工授权链不受影响。
- **报告与技能**：发现分「已验证 / 待验证」，正式统计与导出只计已验证；22 个内置技能，按 description 与阶段路由自动触发；`report_finding` 支持流量自动关联。
- **审批门**：规则编译与 `allow/ask/deny`；事件流内就地允许/拒绝；子代理继承同一 hooks，审批门是唯一否决点。
- **观测与回放**：revision、轨迹、回放、每轮快照与消息回滚（检查点无独立页面）；可见压缩过程与压缩后工作集回填；能力与就绪自检。
- **工作台与存储**：会话文件树、预览、终端（人工执行留痕）；数据目录占用、垃圾桶、恢复、复制与移动。
- **安全与边界**：JWT 鉴权、同源加 CORS 白名单、改密轮换密钥；单实例、单账户部署。

## v{{VERSION}} 主要变化（相对 v0.3.0）

### 回滚与上下文连续性

- 回滚切点改为在删除前计数，避免 transcript 截断少算一轮；回滚时按整轮 revision 删除活动（`id >= cut OR revision >= cutRev`），修复消息之前的活动残留、下一次复用 revision 时重新出现的问题。
- transcript 截断只把真正的人类消息当作轮次边界：工具结果、`<system-reminder>`、子代理通知都不再被误计；找不到切点时显式报错，不再静默继续。
- 删除对话时静默终止后台委派并抑制完成通知，避免通知插入与 `DELETE` 竞争外键；新增 `KillSilent` 与删除中标记。
- 新增回归测试：`TestRollbackDropsWholeCutRevision`、`TestKillSilent` 及 transcript 截断测试。

### 工具并发与并行调用

- 新增「工具最大并发数量」设置：`tool_max_concurrency`，0 = 默认 25，范围 0–256，下一轮生效；只控制执行并行度，不改变审批、审计或工具自身的并发安全分类。
- 对话系统提示增加并行工具调用纪律：独立、轻量、马上要用的只读调用可同批发出；有依赖的链必须串行；自包含的大块工作仍交给子代理。
- 新增只读 Bash 分类器 `bashConcurrent`：无重定向、无命令替换、无后台任务且属于只读命令时才允许与其他安全工具并行；未知命令与交互式命令保持独占。

### 流式响应稳定性

- `StreamEvent` 新增 `ToolIndex`，工具参数片段按调用索引路由，不再统一追加到「最后一个」工具。
- 覆盖 OpenAI、Anthropic 与 OpenAI Responses：Anthropic 使用 content block `index`，Responses 使用 `output_index`；provider 复用 index 0 时按调用 ID 识别新调用，避免第二个调用被吞。
- `harness/query.go` 按调用维护参数缓冲、支持同帧批量开始与交错片段，并在收尾时逐个 finalize；顺序 provider 的「边流边执行」保持不变。
- 新增回归测试 `TestParallelToolStartsKeepTheirOwnArguments`，确保并行工具调用各自拿到完整 JSON。

### 控制台滚动与渲染

- 转录区改为显式跟随状态机：滚轮/触摸离开立即脱离吸底，程序化滚动与测高回声不抢滚动权；左右栏拖动改宽时暂停吸底，宽度稳定后恢复。
- 每个对话记住上次阅读位置；贴底时恢复最新底部，向上阅读时不被打断。
- 子代理明细按 child 独立记忆：运行中无记忆时贴底跟随，已完成无记忆时停在顶部；完成后只在原本跟随时定位，不再把正在阅读历史的人拽回底部。
- 展开/收起状态按对话/行持久化，虚拟滚动卸载重挂不丢；思考行结束后只自动收起一次，操作者手动展开的选择优先。

### 过程折叠与整轮工作日志

- 连续思考 + 工具行合并为一行「过程」统计行（思考 N · 查阅 N · 执行 N）；运行中显示最新动作，展开后内部限高并只在内层跟随。
- 每个人类轮次增加 worklog：完成后收成「已工作 N 秒 · M 步」，最终助手回复留在折叠外；较早的中间正文折叠进工作日志。
- 组内同名连续工具再合并为「工具 × N」，展开逐条查看；活动行补齐时间戳，用于时长与整轮统计。

### 默认对话提示词

- 控制台「新对话」默认使用 `harness` agent；该 agent 缺少提示词时会回退为通用助手，导致授权测试中出现不必要的自我设限。
- 现已为 `harness` 播种 ARTEX 授权渗透提示词，并在运行时把它作为 `harness`/`pentest` 的代码回退；不新增额外 RoE 声明或操作约束。
- 启动播种只填充空的 `current_prompt_id`，已有自定义提示词不会被覆盖；DB 中已保存的提示词仍然优先。

## 升级提示（v0.3.0 → v{{VERSION}}）

- 升级前同时备份 PostgreSQL 与数据目录；本版本**无 schema 变更**，启动迁移保持幂等。
- 新增 `tool_max_concurrency` 设置：0 = 默认 25，范围 0–256，下一轮生效；只影响工具执行并行度，不改变审批与审计。
- 回滚行为修正：中间轮次回滚会整轮撤回活动；transcript 找不到切点时返回错误，不再静默截断。回滚仍会删除被撤消息之后的活动与 revision。
- `harness` 默认对话提示词：空的 `current_prompt_id` 会在启动时自动播种 ARTEX 渗透提示词；已有自定义提示词不覆盖。现有对话下一轮自动使用新的系统提示。
- 前端控制台已重新构建并写入 `server/console-app/`；使用预编译包时直接替换二进制即可，不需要 Node。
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
- **本地验证**：`go build ./...`、`go vet ./...` 通过；`go test -p 1 ./...`（不依赖数据库）通过；`third_party/norma` 的 `go test ./llm ./harness ./tool` 通过；前端 `npm --prefix web test` 81 项通过；`npm --prefix web run build` 成功并重建 `server/console-app/`。
- **数据库集成测试**：本轮未在本地生产库上运行破坏性 DB 套件；CI 在隔离 PostgreSQL 上执行 `go test -p 1 ./db ./server ./agent`，以 CI 结果为准。数据库跳过不等于通过。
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
