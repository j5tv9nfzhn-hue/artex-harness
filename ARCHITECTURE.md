# 架构总览

> 面向新加入的人（和 AI）。读完这一页应该能回答三个问题：**东西在哪、为什么这样分层、
> 我要动的地方归谁管**。设计取舍的来龙去脉在 `docs/`，这里是地图不是论文。
>
> **配套三份主文档**（本页是快速版）：
> - 功能清单（每项的行为 / 入口 / 使用方式）→ [`docs/15-FEATURES.md`](docs/15-FEATURES.md)
> - 模块划分 / 依赖关系 / 数据流的展开版 → [`docs/16-ARCHITECTURE-DETAIL.md`](docs/16-ARCHITECTURE-DETAIL.md)
> - 参考界面截图与本实现的逐项对照 → [`docs/17-REFERENCE-UI-MAPPING.md`](docs/17-REFERENCE-UI-MAPPING.md)

## 一句话

一个**单进程 Go 服务**：HTTP API + 对话轮次运行器 + 内嵌的 React 控制台。
数据落 PostgreSQL（对话/活动/历史任务），文件落 `data/`（会话工作区、transcript、证据截图）。

## 分层

```
┌──────────────────────────────────────────────────────────────┐
│  web/            React 19 + Vite 控制台（约 11k 行，Node 内置测试在 web/tests/） │
│                  构建产物 → server/console-app/ → go:embed     │
├──────────────────────────────────────────────────────────────┤
│  server/         HTTP 层：路由、鉴权、DTO、SSE、对话轮次调度     │
│  ├ conversations.go 对话轮次；conversation_turn/observe/workspace.go │
│  │                 对话即任务：revision、轨迹/回放/检查点/工作台/存储 │
│  ├ conversation_notifications.go  后台子代理完成通知回注        │
│  ├ storage.go      本地数据目录占用与批量删除/垃圾桶/复制/移动  │
│  └ harness_*.go    HARNESS 观测面：就绪/能力/子代理/委派/回放    │
├──────────────────────────────────────────────────────────────┤
│  agent/          LLM 接入与运行编排（ChatAgent、provider、提示词、压缩钩子）│
│  harness/        运行期能力（委派注册表、检查点、回放、评测闸门）│
├──────────────────────────────────────────────────────────────┤
│  db/             PostgreSQL schema.sql + 各领域 store           │
├──────────────────────────────────────────────────────────────┤
│  third_party/norma/   我方独立 Norma 核心的固定源码快照          │
└──────────────────────────────────────────────────────────────┘
```

## 目录职责（改代码前先认领）

| 目录 | 归它管 | 不该出现在这里 |
|---|---|---|
| `cmd/artex/` | 进程入口：flag、信号、优雅关停（先收尾在跑的轮次再退出） | 业务逻辑 |
| `server/` | HTTP 路由、鉴权、DTO 映射、SSE 日志流、对话轮次调度 | SQL 细节、提示词 |
| `db/` | `schema.sql`、迁移（`ALTER ... IF NOT EXISTS` 追加在尾部）、各 store | HTTP 概念 |
| `agent/` | 直接使用自维护 Norma 的 `llm` / `agentcore`：provider 构建、提示词、压缩策略、工具装配；不再维护 agentsdk 类型镜像与转换 | 路由、鉴权 |
| `harness/` | 运行期能力：委派注册表、检查点、回放/轨迹、权限策略、评测 | 数据库 schema |
| `web/` | React 19 + Vite 控制台，产物写 `server/console-app/` 由 `go:embed` 进二进制 |
| `web/src/tokens.css` | **唯一视觉来源**：CLAUDE 主题令牌（浅/深两套，从参考截图测量） |
| `web/src/ui.jsx` | 手写原语层：只读令牌，不自带调色板/半径/阴影 |
| `web/src/{toast,Palette,Sparkline}.jsx` | 自有通知 / 命令面板 / 折线图（替代 sonner / cmdk / recharts） |
| `docs/` | 设计与 ADR（`docs/adr/NNNN-*.md`） | 教程 |
| `eval/ evidence/` | 评测与取证相关 | 运行时代码 |

## 产品面：对话即任务

控制台当前只展示**对话**：`POST /api/conversations`，无 goal，发第一条消息才开跑；模型与推理深度属于该对话（`conversations.llm_profile_id / thinking_type / reasoning_effort`）。每轮开始时 `openConversationTurn` 分配 revision（`conversation_revisions`）并做会话目录快照，于是轨迹与回放对对话成立；检查点快照只用于消息气泡回滚（ADR-0011），没有独立页面。子代理与漏洞上报也在对话侧接入（`Agent` 工具 / `report_finding`）。

历史 **task** 表（`tasks`/`explorations`/`activity`）与 db 层仅为旧数据与发现归属服务（发现保留 `task_id`，面板通过 LEFT JOIN 读取）；任务运行时、`/api/tasks*` 与 AG-UI 端点在 ADR-0007 中删除。两者仍是不同表（`conversations` / `tasks`），不要为了省事把对话塞进任务表。

## 数据流（一次发言）

```
浏览器 POST /api/conversations/{id}/messages
   → openConversationTurn：分配 revision + 会话目录快照
   → ChatAgent 起一轮 agent（norma），事件写 conversation_activities
     （revision 标记，summary=首行索引，detail=完整正文）
   → 前端轮询 /api/conversations/{id}/messages?since=N
```

**关键约定**：`activity.summary` 只是 `firstLine(s, 200/400)` 的索引，**完整正文在
`detail`**。任何要展示正文的地方都必须取 detail，否则用户看到的是被砍掉第一行之后的内容。

## 必须守住的几条不变量

1. **审批门不能绕**：`ChatAgent.SetGuard` 把 `guard.Hooks()` 装到 `opts.Hooks` 上，这是唯一否决点；
   子代理必须继承同一份 hooks（`conversationDelegation.hooks`），否则就等于没有 gate。
2. **上下文是工作台，不是档案柜**：对话没有探索图，图谱工具（`graph_overview`/`list_facts` 等）
   在 `ChatStream` 边界被摘除；压缩阈值按窗口比例（默认 auto 0.8 / micro 0.5），不是固定 token 数。
3. **失败必须可见**：不允许静默吞异常；前端非 2xx 统一走 `lib/auth.js` 的 `assertOk/errorText`，
   失败态要给原因 + 重试入口，不要把 `{"error":"…"}` 原始 JSON 直接显示给操作者。
4. **不做假控件**：后端没有的能力，界面上禁用并写明原因，不要伪造开关。
   典型例子：F12 的 network 表后端没有建模，面板就直接写"不在此版本"，不画空表格。
5. **界面只有一个视觉来源**：`web/src/tokens.css`。新控件从这里取令牌，不要再引入
   带自己调色板/半径/阴影的组件库——每一次引入都要在 `styles.css` 里逐条打回去，
   这也是"零散库观感"的来源。
6. **进程内状态要么落盘、要么标注**：委派注册表有 journal（重启后 `running` 恢复为 `interrupted`
   并重派）；关停 drain 必须同时覆盖 conversation 轮次和运行中委派，超时后 kill 脱离父上下文的子代理。
7. **鉴权不留旁门**：令牌只走 Bearer 头或 cookie；CORS 是同源 + `ARTEX_CORS_ORIGINS`
   白名单，没有 `*`；改密轮换 JWT 密钥使旧会话立即失效。

## 运行期子系统（`harness/delegation`）

子代理委派不是"调一个工具"那么简单：它要跨轮次存活、可审计、可恢复，因此单独成包。

| 关注点 | 做法 |
|---|---|
| 一对话一注册表 | `Registry` 按 `conv-<id>` 键控，输出目录 `<data>/delegations/conv-<id>/`，与历史任务 id 不会碰撞 |
| 后台存活 | `context.WithoutCancel(parent)`，**无墙钟预算**（ADR-0014）；父轮次结束只拒绝**新开**子代理，已在跑的子代理运行到完成或被显式停止 |
| 并发上限 | `Registry.TryStart` 按 `subagent_max_parallel` 限流（0=不限），达上限时 Agent 工具回报"等待已有子代理完成" |
| 完成回注 | 结果写正文并立即通知控制台；父轮运行中经 `PendingNotes` 工具边界注入，空闲时由 `drainConvNotifications` 开续轮 |
| 重启恢复 | journal 里 `running` 的记录启动时恢复为 `interrupted` 并在同一记录/工作目录上重派；前台委派封为失败 |
| 实时预览 | `subagent.Config.OnEvent/OnAgentID` 把子代理流写入 `Registry.Live*`（不落 journal），面板每 1.5s 轮询 |

> 浏览器工具现在走 MCP 工具面（`mcp__browser__*`），由 agent 直接调用。任务时代的
> `harness/browser` 与 `harness/diff` 包已在 ADR-0007 中删除；控制台「浏览器」面板只展示
> MCP 状态与 console 输出，不再有会话/标签/截图页。

## 构建与产物

- `server/console-app/` 是**被提交进仓库的构建产物**，因为 `go:embed` 需要它在编译时存在，
  这样纯 Go 构建不需要 node_modules。改前端后必须 `make web && npm --prefix web test` 再提交。
- 前端测试用 Node 内置 `node --test`，不需要额外测试依赖；CI 的 `frontend` 作业会先跑
  `npm test`，再 `npm run build`，最后校验提交的产物与源码一致。
- `web/node_modules/`、`data-harness/`、`harness-jwt.key`、`*.log`、编译出的 `artex-harness` 一律不进版本库。

## 相关文档

- [docs/15-FEATURES.md](docs/15-FEATURES.md) — 功能清单：行为 · 入口 · 使用方式
- [docs/16-ARCHITECTURE-DETAIL.md](docs/16-ARCHITECTURE-DETAIL.md) — 模块划分 / 依赖关系 / 数据流
- [docs/17-REFERENCE-UI-MAPPING.md](docs/17-REFERENCE-UI-MAPPING.md) — 参考界面逐项对照
- [docs/screenshots/](docs/screenshots/) — 控制台真实截图（可脚本复算）+ 参考图说明
- `docs/03-ARCHITECTURE.md` — 设计取舍
- `docs/07-HARNESS-RUNTIME.md` — HARNESS 运行期
- `docs/adr/` — 已定型的决策（含"以 ARTEX 为执行底座"的由来）
- `README-ARTEX.md` — 上游 ARTEX 的原始说明（保留作为来源说明）
