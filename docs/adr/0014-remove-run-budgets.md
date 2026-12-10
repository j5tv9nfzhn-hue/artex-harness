# ADR-0014 · 移除主对话与子代理的墙钟预算

- 日期：2026-12-10
- 状态：已接受（业主指令）
- 关联：[0007 删除任务运行时](0007-remove-task-runtime.md) ·
  [0013 运行中插队](0013-mid-turn-insert.md)

## 背景

对话运行链从 HARNESS 任务运行时继承了每 agent 的 `run_seconds` 墙钟预算（默认
1200 秒）。到点后 norma 的 `toolCtx` deadline 会**中断正在执行的工具**并合成
`tool execution interrupted`，随后进入收尾。子代理另有可选的
`HARNESS_SUBAGENT_TIMEOUT` 上限。

任务运行时删除（ADR-0007）后，这套墙钟预算对「对话即任务」是冗余遗留：操作者
随时可以停止生成或运行中插队（ADR-0013），模型也按自身进度判断；定时器只会砍断
健康的长时间工具（扫描、长连接、浏览器操作），把 "tool execution interrupted"
变成正常的结束语。

## 决定

1. **ChatAgent 不再接收或透传 `MaxDuration`**：`Chat` / `ChatStream` 去掉该参数，
   `Options.MaxDuration` 恒为 0。`agents.run_seconds` 不再被读取（列保留为休眠历史，
   不改 schema、不删 seed 写入）。
2. **移除 `HARNESS_SUBAGENT_TIMEOUT`**：子代理前台、后台与重启重派一律没有
   deadline。只有显式停止（registry `Kill`）或进程关闭（drain 后 `KillAll`）取消。
3. **删除暴露面**：设置 → 运行环境的「单轮墙钟预算」「子代理运行时长」两行、
   agent 配置 API 的 `run_seconds` 字段与 `SetAgentRunSeconds` 全部移除。
4. **保留 `agents.max_turns`**（步数上限，默认 0 = 不限）：它在回合边界停止并走
   收尾，不会在工具执行中砍断，语义与墙钟预算不同。
5. **保留所有显式取消路径**：停止生成、停止后台委派、删除/归档会话、进程关闭。

## 边界

- 失去"兜底闹钟"：模型或工具卡死时会一直运行，直到操作者停止或进程关闭。
  这是业主接受的代价；审批门与 guard 仍在工具执行前把关。
- 进程关闭仍按 `HARNESS_SHUTDOWN_DRAIN`（默认 30s）等待，超时后取消；与运行预算无关。
- `ReasonTimeout` 的 SDK 映射保留（vendored 代码），但对话链不再产生该原因；
  收尾（settlement）仍会因 `max_turns` 触发。
- 重启续跑不受影响：子代理的 `interrupted` 恢复/重派逻辑不依赖 timeout。

## 验证

- `go build ./...`、`go vet ./...` 通过。
- `ChatStream` 签名全量更新（server 与 agent 测试）；`agent.TestSubagentContextHasNoWallClock`
  断言子代理上下文**没有** deadline，`TestSubagentContextSurvivesParentCancel` 保持。
- `server`/`agent`/`db` 套件在隔离库通过；前端测试与构建产物同步（设置页文案）。
