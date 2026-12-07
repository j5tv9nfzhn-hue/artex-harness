> **{{STABILITY}}**：这是 artex-harness `{{VERSION}}` 的测试发布，用于评估「对话即任务」运行时与内嵌控制台。请先在隔离环境验证，不建议直接用于生产。

## 版本定位

artex-harness 是一个面向**已获明确授权**的安全测试场景的单进程 Go 服务：HTTP JSON API、agent 运行时与内嵌 React 19 控制台打包在同一个二进制中；任务、对话、活动、图谱、审批与发现落 PostgreSQL，transcript、检查点、截图与证据落本地数据目录。

本版本的核心产品面是**「对话即任务」**：新建对话、发消息即开始一轮，模型与推理深度属于对话本身；每轮分配 revision 并做工作区快照，因此轨迹、回放与检查点对对话直接生效。

## 主要能力

- **对话运行时**：多轮续聊、停止生成、手动停止保留草稿、对话级模型与思考深度、自动上下文压缩、上下文占用与输出速度显示。
- **子代理委派**：`general` / `explore` / `verify` 三类；支持前台等待与后台运行；后台子代理完成后以 `<task-notification>` 回到对话；独立上下文、实时进度、并发上限、不可递归。
- **审批门**：规则编译与 `allow/ask/deny`；事件流内就地允许/拒绝；子代理继承同一 hooks，审批门是唯一否决点。
- **观测与回放**：revision、轨迹、回放、每轮检查点与回滚；发现与证据清单；能力与就绪自检。
- **工作台与存储**：会话文件树、预览、终端（人工执行留痕）；数据目录占用、垃圾桶、恢复、复制与移动。
- **安全与边界**：JWT 鉴权、同源加 CORS 白名单、改密轮换密钥；单实例、单账户部署。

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
- **首发验收**：业主确认六条路径（新安装与首个模型激活、首次回复、同一会话连续两轮、停止/恢复/`cancelled`/草稿、重启续聊、审批允许与拒绝）与自动化测试（含隔离 PostgreSQL 集成）已通过。逐条验收的详细环境、会话 ID、日志与截图由业主本地保存，未随仓库发布。
- **测试版边界**：真实模型与浏览器行为取决于供应商、网络与运行环境；`/api/health` 只证明服务可用，不等于模型可达。

## 快速开始

1. 阅读 [README](https://github.com/{{REPO}}/blob/{{TAG}}/README.md) 的安装章节；Docker 或本地守护启动均可。
2. 准备 PostgreSQL 14+ 与管理密码；首次打开 `/app/` 设置管理密码（用户名固定 `ARTEX`）。
3. 在「设置 → 供应商与模型」添加真实端点与模型；默认端口 8797，流量录制代理 8798，控制台路径 `/app/`。
4. 新建对话并发送一条消息即可开始；六条验收步骤与判据见 [RELEASE-ACCEPTANCE](https://github.com/{{REPO}}/blob/{{TAG}}/docs/RELEASE-ACCEPTANCE.md)。

## 已知限制

- `{{VERSION}}` 为测试版，接口、数据目录布局与行为可能在后续版本调整；升级前请同时备份 PostgreSQL 与数据目录。
- 单实例、单账户；多个实例不能共享同一数据库。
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
