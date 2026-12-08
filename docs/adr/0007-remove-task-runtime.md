# ADR-0007 · 任务侧运行时与设定全面移除（对话即任务的唯一定义）

- 日期：2026-12-08
- 状态：已接受（业主指令本轮施工）
- 关联：[0004 HARNESS 运行模式](0004-harness-runtime-no-planner-worker.md) ·
  [0006 去双轨与重启续跑](0006-stop-dual-track-restart-resume-sdk-seam.md)

## 背景

ADR-0006 删除了 planner/worker 执行核，但保留了整套 ARTEX 任务运行时
（`Engine`/`harnessLoop`/`HarnessAgent`/`Manager.tasks`）与任务端点，仅靠
控制台隐藏。审计确认这层残留不是无害的：

- 死设定仍在生效面：`harness_runtime`、`constraints_inject_*`、`workers`
  并发数、任务并发上限、`plan_heartbeat_seconds`（planner/worker 已删，
  均无消费者）。
- `/api/harness/*?task=` 变体被前端以**会话 id 冒充 task 参数**调用，
  数值碰撞时会返回另一个旧任务的数据（回放、取证完整性、浏览器会话）。
- `spawn_task` 等编排工具仍绑定在 Auto 对话 agent 上，能在界面之外建出
  看不见的任务，与「对话即任务」的定义冲突。

业主裁定：HARNESS 对话即任务与原版 ARTEX 任务不是同一定义，冗余的任务侧
设定与功能移除清理。

## 决定

### 删除（运行时与表面）

- **运行时**：`Engine`（含 harnessLoop、deadlineCoordinator、pause/resume/
  force-stop）、`goals.go` 准入与并发协调、`task_llm.go` 任务 provider 链、
  `harness_wiring.go`（仅 `harnessReady` 迁至 `harness_ready.go`）、
  `agent.HarnessAgent` 及其提示词、`Manager` 的任务地图与生命周期方法、
  `restoreTaskRuntimes`、任务调度触发器（goals/timeouts/creates/toolcalls）。
- **端点**：全部 `/api/tasks*`（CRUD、control、say、exec、project、llm、
  scope、assets、intercept-rules、harness-mode）、`/api/active`、
  task-categories、task-templates、task-archives（含 restore/delete 作业）、
  `/api/agui/agent` SSE、`/api/harness/*` 的任务变体
  （thread/revisions/stream/replay/trajectory/search/checkpoints/
  files/file/diff/budget/todos）、浏览器会话端点
  （sessions/restart/tabs）与内容寻址截图端点、审计链与流量重放端点、
  渗透报告端点。任务侧死代码文件随之删除（含对应测试；保留测试价值者
  迁至 db 直连夹具）。
- **设定**：`harness_runtime`、`constraints_inject_planner/worker`、
  `workers`、`task_concurrency_enabled/limit`、`plan_heartbeat_seconds`
  管道（列保留）、Auto 编排工具（spawn/list/pause/hint 与任务读工具；
  Auto 提示词重写并一次性重刷，`auto_prompt_tasks_removed_v1`）。
- **前端**：Browser 面板删会话/重建/标签/截图页（只剩真实状态）；
  System 面板删取证完整性/审计链/报告页，回放改指对话端点；
  Stage2 删审计链与报告面板、流量面板删重放；Workbench/Checkpoints/
  TodoStrip/activity-feed 的任务分支全部删除；
  设置页删并发上限残留状态。

### 保留（共享面与历史数据）

- **数据层不动**：`tasks`、`explorations`、`exploration_*`、`activity`、
  `task_archives` 等表与 db store 保留为休眠历史。findings 的 `task_id`
  归属、面板筛选/统计/分组 LEFT JOIN、归档快照聚合、复测快照、流量证据
  绑定全部照常工作（均走 db 直读，不依赖已删运行时）。
- **共享面保留**：`subagent_max_parallel`（对话子代理并发上限）、
  `agent_traffic_binding`（发现级）、`/api/harness/ready`（去掉任务字段）、
  `/capabilities`、`/permission`、workers/subagent/delegations 的**对话分支**、
  存储管理的 `tasks/` 目录分类、tokens/daily 热力图的任务侧半边、
  interval/finding 调度触发器、Manager 容器本体（pg/assets/traffic/interceptor）。
- 顺修两个碰撞：workers/subagent/stop 的范围解析改为纯对话键
  （数值 id 不再可能命中旧任务）；`findingProvenanceInTask` 改为吃
  pg 行的来源列表，血统判定逻辑不变。

### 明确接受的损失

- 历史任务行不再能经 API 查看/恢复/归档（数据仍在库中，findings 面板
  的归属与统计不受影响）；归档快照成为惰性数据。
- 浏览器截图图床随会话管理器删除（对话浏览器走 MCP 结果回传）。
- AG-UI 外部客户端若存在即失效（仓内无活调用方，已核）。

## 后果

- 正面：单一定义——只有对话在执行；无死设定；id 碰撞类错误返回
  （会话 id 冒充 task 参数读到旧任务）整类消除；运行时代码减少约
  3 千行（含测试）。
- 代价：`db` 层保留任务写路径（休眠）与意图 FSM 函数（graph_overview
  与归档表清单仍引用面），后续确有需要时可按表逐项清理；
  `harness_mode` 列与任务表成为纯历史列。
- 风险：编排侧 Auto 失去任务工具（提示词已同步重写并重刷存量库）；
  历史任务的运维入口（恢复/归档）关闭——数据未删，需要时可直查库。
