# ADR-0013 · 运行中插队：边界送达、显式打断与子代理注入

- 日期：2026-12-10
- 状态：已接受（业主裁定：边界插队 + 显式打断；父对话与子代理同时实施）
- 关联：[0007 对话即任务](0007-remove-task-runtime.md) ·
  [0008 开局派发](0008-subagent-opening-modes.md) ·
  `QueryInput.PendingNotes`（PROVENANCE 3.36）

## 背景

AI 执行（含子代理）大部分时间是自动化流水线。想在中途插入新要求或纠正时，现有实现
只有两条路：排队/引导，或者暂停任务、新建对话强制发送。后者破坏前端连续性，也让
「当前工具结束到下一轮开始」这段缓冲时间没有被精确利用。

代码核实：
- 父对话忙时 `pgSendConversationMessage` 直接 409，唯一出路是「停止生成」；
- 底层已有 `harness.QueryInput.PendingNotes`（每个工具轮边界与模型自然收尾前轮询，
  非空则作为 user 消息注入并多跑一轮），但此前只用于投递子代理完成通知；
- 子代理内部同样走 `harness.Query`，`subagent.Config` 未暴露这个注入点。

## 决定

1. **插入是一等输入**，不是暂停或排队。`POST /api/conversations/{id}/messages`
   增加 `insert: "steer" | "interrupt"`：忙时也接受（202），空闲时直接开一轮；
   普通发送（无 `insert`）忙时仍 409，语义不变。
2. **steer（默认档，零中断）**：用户气泡立即落库（`detail` 带 `insert` 与
   `insert_state=queued`）；指令在当前轮的**下一个工具边界**（或模型准备收尾前）
   作为高优先级 user 消息注入，同一轮继续。若消息到达时轮次已结束，收尾 drain
   自动开新一轮，不丢指令。送达时写 `kind='steer_ack'` 审计活动（当前 revision +
   `tool-boundary` / `new-turn`），前端渲染为居中分界行。
3. **interrupt（显式档）**：先取消当前轮（复用 stop 的取消语义），指令**不**进入
   被中止的轮；收尾 drain 把它作为新一轮执行。界面先弹确认框，明确会取消正在跑的
   工具、可能留下未完成的副作用。
4. **子代理插队**：`subagent.Config` 增加 `PendingNotes`，`run()` 透传到
   `QueryInput`；`harness/delegation.Registry` 为每个委派维护 drain-once 队列；
   `POST /api/harness/delegations/{id}/{did}/insert`；子代理面板在运行中显示输入框
   与「待送达 N」。子代理结束仍未送达的指令**转投父对话队列并标注未送达**，不得静默丢弃。
5. **不做 SDK 真抢占**：本 SDK 在流式期间执行工具，取消模型流会连带中断工具；
   省几十秒的收益抵不上半副作用的代价。若未来要做，先解决工具执行的原子性。
6. **顺序与前言**：用户插队先于子代理完成通知；指令带明确前言（"这是用户的新要求，
   最高优先级，不要只回复收到"），避免模型当成完成通知来致谢。

## 边界

- 送达延迟 = 当前模型调用 + 正在跑的工具的剩余时间。工具执行中**不抢占**是设计
  原则，不是缺陷；长工具在界面显示「下个工具边界生效」。
- 插队指令仍走审批门与 RoE；它是用户授权的新要求，不是绕过管控。
- 内存队列（与 `chatBusy` 同类）重启即失；用户气泡与 `steer_ack` 审计仍留在
  transcript。已送达的插队不能"撤回"——模型已看到；回滚删的是数据，不是副作用。
- 子代理上下文隔离：给子代理的指令只影响该子代理；父级通过完成通知或转投的未送达
  指令获知。
- `steer_ack` 是只读投影，不改变 usage、发现或审批记录。

## 验证

- `server`：`TestConversationInsertQueuesAndDelivers`（气泡持久化、steer 边界送达 +
  ack、interrupt 取消且不被边界轮询消费）。
- `harness/delegation`：`TestInjectNotesDeliveredAtBoundary`（drain-once、终态拒绝）。
- `norma`：`TestPendingNotesReachChild`（配置透传后子代理多跑一轮并看到指令）；
  既有 `TestPendingNotesInjectedMidTurn` 覆盖注入语义。
- 前端：`conversation-controls`（canInsert/canInterrupt）、`activity-feed`
  （插队标记 + steer_ack 居中行）；55 项通过；构建产物同步到 `server/console-app/`。

## 后果

操作者不再需要"暂停 + 新对话"：插入点可审计到轮次与边界，长工具期间等待透明。
真抢占未做；这是有意保留的未实现项，而非遗漏。
