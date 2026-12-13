# 16 · 架构：模块划分、依赖关系、数据流

> 这一页回答三个问题：**代码分成哪些块、谁依赖谁、一次请求的数据怎么流动**。
> 设计取舍的来龙去脉在 `docs/03-ARCHITECTURE.md` 与 `docs/adr/`，这里是地图。
> 快速上手看 `ARCHITECTURE.md`（根目录），本文是它的展开版。
>
> **配套**：功能的行为 / 入口 / 使用方式 → [`15-FEATURES.md`](15-FEATURES.md)；
> 参考界面截图逐项对照 → [`17-REFERENCE-UI-MAPPING.md`](17-REFERENCE-UI-MAPPING.md)；
> 控制台真实截图（含复算脚本）→ [`screenshots/README.md`](screenshots/README.md)。

---

## 一、进程与部署形态

**一个进程，两种监听，一个静态资源根。**

```
                     ┌─────────────────────────────────────┐
  浏览器 ──HTTP─────▶ │ /app/      内嵌控制台（go:embed）      │
                     │ /api/*     JSON API（约 200 条路由）   │
                     │ /api/logs/stream, /api/update/stream  │ SSE
                     └──────────────┬──────────────────────┘
                                    │
                     ┌──────────────▼──────────────────────┐
   目标站点 ─mitm──▶  │ -proxy :8798  流量记录代理（可关）     │
                     └──────────────┬──────────────────────┘
                                    │
        ┌───────────────────────────┼───────────────────────────┐
        ▼                           ▼                           ▼
  PostgreSQL 14+            <data>/ 磁盘                 外部子进程
  （对话/活动/历史任务/      （会话工作区/transcript/      （Bash / MCP server
    审批/通知/发现）            证据 blob）                  / npx playwright）
```

- 启动：`artex -addr :8797 -data ./data -proxy 127.0.0.1:8798`
- 单二进制：控制台产物 `server/console-app/` 被 `go:embed` 打进二进制，目标机不需要 Node。
- 数据库：`HARNESS_PG_DSN` 环境变量；首次启动自动建表（`db/schema.sql`，54 张表）。

## 二、模块划分

| 目录 | 行数 / 文件（含测试） | 职责 | 不该出现在这里 |
|---|---|---|---|
| `cmd/artex/` | 0.38k / 4 文件 | 进程入口：flag、信号、自更新引导、优雅关停 | 业务逻辑 |
| `server/` | 28.1k / 113 文件 | HTTP 路由、JWT 鉴权、DTO、SSE 日志流、对话轮次调度、HARNESS 观测面、对话轨迹/回放、回滚检查点、存储管理 | SQL 细节、提示词正文 |
| `db/` | 33.7k / 115 文件 | `schema.sql` + 各领域 store（资产/探索图/活动/发现/审批/通知/委派） | HTTP 概念 |
| `agent/` | 11.9k / 76 文件 | LLM 接入与运行编排：ChatAgent、provider、提示词、压缩钩子、工具装配 | 路由、鉴权 |
| `harness/` | 6.2k / 32 文件 | 运行期能力包（见下表） | 数据库 schema |
| `intercept/` + `guard/` | 2.8k / 14 文件 | 审批门：规则编译、LLM judge、pending 决议、hook 拦截与审计 | 界面 |
| `traffic/` | 4.6k / 12 文件 | mitmproxy 流量记录与取证 | 业务决策 |
| `notify/` | 5.1k / 26 文件 | 通知渠道与投递重试 | 任务逻辑 |
| `selfupdate/` | 1.6k / 6 文件 | 自更新与回滚（退出码是协议的一部分） | — |
| `harness/refusal/` `llmrec/` `sidequestion/` `evidence/` `mcphttp/` | 0.2–1.4k；合计 22 文件 | 拒答检测 / LLM 原文录制 / 旁路问答 / 证据绑定 / MCP 客户端 | — |
| `web/` | 12.3k / 54 文件 | React 19 + Vite 控制台（src + tests），产物写 `server/console-app/` | 业务规则 |
| `third_party/norma/` | 37.9k / 205 文件 | 自维护 Norma 核心固定源码快照（本地打过补丁） | 本项目代码 |
| `eval/` | — | 评测与取证（`harness-gate` CLI） | 运行时代码 |

> 口径说明：上表行数**含 `_test.go`**（`server` 28.1k 里约 7.2k 是测试；只看非测试代码是 21.0k / 62 文件）。
> 之所以按含测试的口径给数：它反映"改一处要连带看懂多少代码"。文件数同理。

### `harness/` 内部的包

| 包 | 职责 |
|---|---|
| `protocol` | Item / Turn / Thread 三概念 + 事件信封（带 `revision`） |
| `delegation` | 子代理委派的进程内权威注册表 + journal 持久化 + 隔离目录 TTL |
| `checkpoint` | 每轮文件快照与回滚（对话侧只作为消息回滚的文件部分，无独立视图） |
| `capability` | 把 5 类供给面统一成"能力"对象（`exec` / `concurrency_safe` / `deferred` 是事实描述） |
| `permission` | 权限授予模型 |
| `replay` | 按 `rev` 区间重建一次运行（只读投影） |
| `eval` | 行为指纹（`Steps` / `Tools` / `TurnKinds` / `Hash`） |
| `consistency` | 双跑对照，输出硬/软检查表 |
| `trajectory` | 回放历史的按轮次行模型 |

**`capability` 的 surface 取值**（能力页直接呈现这些）：`builtin`、`custom-command`、
`custom-script`、`custom-http`、`cli-wrapper`、`mcp`、`skill`。

## 三、依赖关系

### 3.1 内部包的依赖（实测 import 计数）

```
                 ┌────────┐
                 │  cmd   │
                 └───┬────┘
        ┌────────────┼────────────┐
        ▼            ▼            ▼
   ┌────────┐   ┌────────┐   ┌──────────┐
   │server  │   │ agent  │   │selfupdate│
   └───┬────┘   └───┬────┘   └──────────┘
       │            │
       │  ┌─────────┴──────────┬─────────────┐
       │  ▼                    ▼             ▼
       │ guard ──▶ intercept   harness/*    evidence
       │            │             │
       ▼            ▼             ▼
   ┌────────────────────────────────────┐
   │              db                    │──────▶ config
   └────────────────────────────────────┘
              │
              ▼
        ┌──────────┐
        │  notify  │  (db 反向依赖 notify：投递记录的读写)
        └──────────┘
```

**关键事实（都从 import 语句里数出来的，不是画的）：**

- `server` 依赖 `db`(67) > `agent`(27) > `intercept`(7) > `traffic`(6) > `evidence`(5)。
- `agent` 直接依赖自维护 `norma/llm` 与 `norma/agentcore`，并装配 `db`、`llmrec`、`harness/delegation`、`sidequestion` 与 `intercept`；ADR-0017 已移除 agentsdk 镜像及双向转换，旧 import 计数不再适用。
- `guard` 依赖 `db`(4) + `intercept`(2) + `harness/sandbox`(2)：它是 hook 的唯一否决点，不碰 HTTP。
- `harness/*` 只依赖 `db`(3)，**不反向依赖** `server`/`agent`——所以这些包可以单独测。
- `db` 反向依赖 `notify`(3) 与 `sidequestion`(2)：投递记录/旁路会话的种类由对应层定义，避免两处各写一份枚举。
- `harness/refusal` / `notify` / `selfupdate` / `traffic` 之间无互相依赖，是叶节点。
- **没有循环依赖**；`db` 是唯一的共享底座。

### 3.2 外部依赖（`go.mod` 直接依赖）

| 依赖 | 用途 |
|---|---|
| `j5tv9nfzhn-hue/norma` | 我方独立维护的 Harness 核心（`replace` 到固定源码快照 `third_party/norma`；版本/commit 见 `third_party/norma.lock.json`，不再与原作者同步；ADR-0016） |
| `jackc/pgx/v5` | PostgreSQL 驱动 |
| `golang-jwt/v5` | 鉴权令牌 |
| `go-mitmproxy` | 流量记录代理 |
| `projectdiscovery/dnsx` + `miekg/dns` | 资产解析 |
| `modernc.org/sqlite` | 流量索引库（`traffic/_index/index.sqlite`） |
| `google/uuid`, `klauspost/compress`, `golang.org/x/*` | 工具类 |

### 3.3 前端依赖（刻意精简）

运行时 10 个：`react` / `react-dom` / `lucide-react`（图标）/ `motion`（过渡）/ `react-markdown` + `remark-gfm` /
`@tanstack/react-virtual`（虚拟化）/ `date-fns`（相对时间）/ `@fontsource-variable/nunito` + `@fontsource-variable/jetbrains-mono`（字体）；
开发依赖 2 个：`vite`、`@vitejs/plugin-react`。

**视觉只有一个来源**：`web/src/tokens.css`。`ui.jsx` 是手写原语层，只读令牌。
通知、命令面板、折线图都是仓库内实现（`toast.jsx` / `Palette.jsx` / `Sparkline.jsx`）——
上一版并存的 sonner / cmdk / recharts / highlight.js 主题已移除，它们各自带一套设计系统。

## 四、数据流

### 4.1 一次发言（对话）

```
浏览器  POST /api/conversations/{id}/messages
   │
   ▼
server/conversations.go: pgSendConversationMessage
   │  · reserveConversation（每对话一轮，忙则 409）
   │  · openConversationTurn → NextConversationRevision + 会话目录快照
   ▼
agent/chat.go: ChatAgent.ChatStream
   │  · 工具 = DefaultTools + report_finding + Agent（子代理）+ 可见 skills/MCP
   │  · filterConversationTools 摘掉探索图谱工具
   │  · opts.Hooks = guard.Hooks() ← **唯一否决点**
   │  · opts.Compaction ← TuneHarnessCompaction（窗口 80%）
   ▼
agent/capture.go: 每个事件 → emit(db.Activity)
   ▼
db: conversation_activities（revision 标记，summary = firstLine(200/400)，detail = 完整正文）
   │
   ▼
前端轮询 GET /api/conversations/{id}/messages?since=N（draft 字段带流式预览）
```

**关键约定**：`activity.summary` **只是首行索引**，完整正文在 `detail`。任何展示正文的地方
都必须取 `detail`，否则用户看到的是被砍掉第一行之后的内容（这是 `ARCHITECTURE.md` 写明的不变量）。

### 4.2 一次运行（历史 task，已删除）

任务侧运行时（`Engine`/`harnessLoop`/`HarnessAgent`/`/api/tasks*`）已在 ADR-0007 删除，
本小节只说明历史数据为何还在：`tasks`/`explorations`/`activity` 表保留，发现的 `task_id`
归属、归档聚合与复测快照仍按 LEFT JOIN 读取。新工作不再走这条路径。

### 4.3 日志事件流（SSE）

```
server/logsink.go: logSink（内存环） ──▶ GET /api/logs/stream?since=<seq>
                                          │  · since = 断点续传游标
                                          │  · 20s 心跳（": ping"）
                                          ▼
                              前端：按 seq 续传，不重放、不丢事件
```

> 对话事件不走 SSE：客户端轮询 `GET /api/conversations/{id}/messages?since=N`，服务端以
> `conversation_activities.id` 作游标。AG-UI 投影（`server/agui.go`、`/api/agui/agent`）已随 ADR-0007 删除。

### 4.4 审批门（唯一的否决点）

```
agent 要调工具
   │
   ▼ norma 触发 PreToolUse hook
guard/guard.go: preToolUse
   │
   ▼ intercept.Interceptor.Match(tool, input)
compile 后的规则 → {allow | ask | deny}
   │
   ├─ allow → 放行
   ├─ deny  → 拦截，理由回给模型（琥珀色「平台拦截」，≠ 目标失败）
   └─ ask   → 写 intercept_pending + 发 intercept_request 活动
                 │
                 ├─ 前端事件流内卡片 → POST /api/intercept/pending/{id}/decide
                 │     （前端词汇 allow/deny → 后端 allowed/denied）
                 └─ 无人在线 → LLM judge 兜底（失败动作/等待超时动作可配）
```

**不变量**：`ChatAgent.SetGuard` 把 `guard.Hooks()` 装到 `opts.Hooks` 上，这是唯一否决点；
**子代理继承同一份 hooks**（`conversationDelegation.hooks`），否则等于没有 gate。
前端只是这个门的入口，不是门本身。

### 4.5 子代理委派

```
模型调 Agent 工具 {agent_type, prompt, run_in_background}
   │
   ▼ agent/conversation_delegation.go: conversationDelegation.tool
   ├─ 同步：直接在当轮内跑完，返回结果
   └─ 后台：注册到 harness/delegation.Registry（键 conv-<id>）→ 立即返回 id
                │
                ├─ 隔离目录 <data>/delegations/conv-<id>/<did>/（不污染会话工作区/检查点）
                ├─ ctx = context.WithoutCancel(parent)，无墙钟预算（ADR-0014）
                ├─ 工具白名单不含 Agent → 无法递归
                └─ 完成 → 写内容寻址结果文件 → 配对 tool_result
                          → 投递 <task-notification> 到父会话
                          → 父会话空闲则**自动唤醒**（drainConvNotifications）
```

**持久化边界**：记录追加到 `delegations/conv-<id>/delegations.jsonl`；重启后仍可审计，
`running` 的后台委派恢复为 `interrupted` 并在同一记录上重派，前台委派封为失败（不能再 stop）。

### 4.6 浏览器（MCP 工具面）

```
agent 调 mcp__browser__* / mcp__chrome-devtools__* 工具
   │
   ▼ mcphttp / norma 的 MCP 客户端（stdio 子进程，由 mcp_servers 行配置）
   │  · 服务端断线 → 下一次工具调用自动重连
   ▼
GET /api/harness/browser  →  configured / enabled / tools_cached / npx / devtools 状态
```

> `harness/browser` 的会话管理器（`Ensure`/`MarkBroken`/`OpenTab`/截图管线）已随 ADR-0007 移除，
> 控制台不再有会话/标签/截图页，也没有内容寻址图床。

### 4.7 一次读请求（典型）

```
GET /api/conversations/{id}/files
   ▼ 鉴权（JWT）→ conversationForPath
   ▼ 工作区根 = <data>/sessions/conv-<id>（不存在则创建）
   ▼ 遍历（跳过 .git / node_modules），返回 baseline=false
   ▼ 单文件：safeJoin 防路径穿越，1 MiB 上限，二进制拒绝
   ▼ DTO（json tag）→ 前端
```

## 五、数据库与磁盘

### 5.1 表的分区（`db/schema.sql`，53 张 `CREATE TABLE`）

| 组 | 表 |
|---|---|
| 产品实体 | `conversations`、`conversation_activities`、`conversation_revisions`；历史任务 `tasks`、`task_categories`、`task_templates`、`task_archives`、`task_relations` |
| 探索图谱 | `explorations`、`exploration_nodes`、`exploration_edges`、`exploration_anchors`、`activity` |
| 资产 | `companies`、`assets`、`company_scope`、`task_scope`、`task_asset_links` |
| 发现与取证 | `findings`、`finding_retests`、`traffic_evidence_snapshots`、`finding_traffic_bindings` |
| 审批 | `intercept_rules`、`intercept_pending`、`asset_intercept_rules`、`task_intercept_rules` |
| 能力与配置 | `llm_profiles`、`llm_profile_health`、`task_llm_profiles`、`agents`、`agent_prompts`、`agent_prompt_vars`、`tools`、`mcp_servers`、`mcp_tools_cache`、`skill_usage`、`tool_usage`、`settings` |
| 观测 | `harness_revisions`、`harness_turn_items`、`server_logs`、`scheduler_state` |
| 通知 | `notification_channels`、`notification_events`、`notification_deliveries` |

> 迁移约定：`ALTER ... IF NOT EXISTS` **追加在 `schema.sql` 尾部**，不改历史语句。

### 5.2 磁盘

```
<data>/
├── sessions/conv-<id>/             会话工作区（文件树/终端/检查点）
│   └── .harness-checkpoints/       每轮文件快照（内容寻址 blob）
├── transcripts/<session>.jsonl     transcript（子代理在 <session>/subagents）
├── delegations/conv-<id>/
│   ├── <did>/                      后台委派的隔离目录（TTL 回收）
│   ├── <hash>.txt                  内容寻址的结果正文（永不删除）
│   └── delegations.jsonl           委派 journal（重启恢复审计）
├── evidence/blobs/<ab>/<hash>.bin  流量证据 blob
├── traffic/                        mitmproxy 记录
└── tasks/<id>/、baselines/<taskID>/  历史任务数据（只读）
```

## 六、进程内状态（重启即失，已知边界）

| 状态 | 位置 | 重启后 |
|---|---|---|
| 对话运行态 | `chatBusy` / `chatCancel` / `chatDraft` | 丢失；未完成轮次由 `resumeInterruptedConversations` 重驱动（token 流不恢复） |
| 委派注册表 | `delegation.Global` | 从 journal 恢复；`running` 的后台委派变 `interrupted` 并重派，前台封为失败 |
| 事件游标 | 客户端 `since` | 服务端不存，客户端自己续传 |
| 日志订阅者 | `logSink` 订阅 | 丢失，前端自动重连 |
| 历史任务运行时 | — | 已删除（ADR-0007），不存在需要重建的任务状态 |

## 七、并发与生命周期要点

| 关注点 | 做法 |
|---|---|
| 一对话一轮 | `reserveConversation` 占位，忙则 `409`；一轮结束才释放 |
| 停止生成 | `POST /api/conversations/{id}/stop` 取消该轮 ctx（`AbortChatStoppedByUser`），草稿保留 |
| 活动写入 | `AppendConvActivityRev` 失败显式记日志，不静默吞 |
| 子代理预算 | **无墙钟预算**（ADR-0014）：`context.WithoutCancel(parent)`，运行到完成；模型自主观察进度，只有显式停止/服务关闭会取消；父轮次取消只拒绝**新开**子代理 |
| 子代理实时 | `subagent.Config.OnEvent/OnAgentID` 把子代理流式事件写入 `delegation.Registry`（临时预览，不写 journal）；worker/明细接口返回 `live/live_tool`，面板轮询显示 |
| 子代理并发 | `delegation.Registry.TryStart` 按 `subagent_max_parallel` 限流，达上限时 Agent 工具回报"等待已有子代理完成" |
| 工具并发 | 流式执行器按 `IsConcurrencySafe` 并行安全工具，非安全工具互为屏障 |
| 关停 drain | `quiet()` = 无活跃对话轮次且无运行中委派；超时后 `CancelAllDelegations` |

## 八、构建与产物

```bash
make web        # cd web && npm ci && npm run build → server/console-app/
make build      # go build -o artex ./cmd/artex（用仓库里已有的产物）
make build-all  # 两者
make vet        # go vet ./...
make test       # 单元测试（不碰数据库）：agent/harness/config/guard
HARNESS_TEST_DB=<库名> make test-db   # 需要 PG 的测试；会重建 schema，必须显式指名
```

- `server/console-app/` 是**被提交进仓库的构建产物**：`go:embed` 需要它在编译时存在，
  这样纯 Go 构建不需要 node_modules。**改前端后必须 `make web` 再提交**，否则二进制里是旧界面。
- `web/node_modules/`、`data-harness/`、`harness-jwt.key`、`*.log`、编译出的 `artex-harness` 一律不进版本库。
- CI 四段式：gate（判定构建什么、要不要发布）→ plan（校验三端六包）→ job（前端产物 + 六包编译）
  → release（仅显式 tag 时）。见 `.github/CI.md`。

## 九、技术债与已知缺陷（诚实清单）

| 项 | 现状 |
|---|---|
| 巨型文件 | `server/server.go` 2554 行、`db/exploration.go` 2198 行、`server/conversations.go` 1295 行 |
| 无直接 Go 测试的包 | `enrich`（`skills/` 是技能文件目录，不是 Go 包） |
| F12 network 面板 | 后端未建模请求/响应表，界面明确写"不在此版本" |
| 无任务级权限开关 | 后端没有这个能力，界面禁用并写明 |
| 跨进程停止委派 | 需要另一个 ADR |
| 任务侧遗留 | 表与 db 层仍在（发现归属/归档/复测），运行时已删（ADR-0007）；`harness/browser`、`harness/diff` 包已一并删除，浏览器状态由 `server/harness_browser.go` 读取 MCP |
| 旧文档 | `docs/03`、`docs/07`、`docs/09`、`docs/10`、`docs/13` 是任务时代/接线阶段的设计记录，保留作历史，当前行为以本页与 `15-FEATURES.md` 为准 |