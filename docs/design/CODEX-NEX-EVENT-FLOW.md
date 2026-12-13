# Codex-Nex 事件流对照与宿主重构

## 研究基线

- 参考仓库：https://github.com/wuyiliu391-hub/Codex-Nex
- 固定提交：`c1c9693cd73ad55a67c3b7c624628216aed17864`，`master`，2026-07-24。
- 检查日期：2026-12-12。
- 根许可证：MIT，Copyright (c) 2026 Codex Contributors。
- 方法：拉取后静态定位事件接收、状态更新、渲染、历史刷新和命令交互；**没有执行参考仓库的应用、脚本、构建或测试**。

本文的参考路径/行号属于该固定提交，不代表官方 Codex app-server 协议，也不能据此宣称参考实现包含完整的 thread/turn/item reducer。Harness 仅借鉴交错分段和过程行机制，宿主实现独立编写；未复制参考源码、品牌或素材。Norma 独立维护来源、版本和快照锁不在本次修改范围。

## 一、参考端的真实链路

```text
internal/agent/agent.go Runner
  ├─ agent:event       user/start/delta/tool/approval/error/done/idle
  ├─ agent:runtime     tool/phase/tasks/diff/turn terminal
  └─ plan_mode/question
        ↓ Wails EventsOn + Go callback bridges
frontend/src/js/agent-events.js
  会话过滤 → applyAgentEvent / applyRuntimeEvent
        ↓
live-turn.js 单例 liveTurn
  streamingText + tools(callId) + text/tools segments
        ↓ codex:live-turn
home.js paintLiveTurn → render.js renderLiveTurn
        ↓ terminal → scheduleRefresh
bootstrap.js GetState/GetSession → renderMessage 历史消息
```

### 入口与状态定位

| 事件/操作 | 精确源码 | 状态变化及覆盖边界 |
|---|---|---|
| 原生流到 UI | `internal/agent/agent.go:241–345,488–721` | 模型文本同时产生 runtime `text.delta` 与 agent `delta`；正文主要由 agent 通道消费。完整 assistant 保存后发 `assistant_done`，随后 finish 路径发 runtime 终态及 idle。 |
| 接线 | `frontend/src/js/agent-events.js:149–199` | `EventsOn` 和 `OnAgent*` 回调同时注册；`wired` 只防重复注册，并不能去重双路投递。 |
| 会话过滤 | `agent-events.js:94–146` | 按活动 session 过滤；其他会话的 pending approval 可以提示。plan/question 回调没有同等 session 过滤。 |
| 标准化/身份 | `live-turn.js:112–143` | 兼容大小写字段；单例 liveTurn，`turnId/messageId` 直接覆盖。不能当作旧轮次拒收或终态单调保护。 |
| 工具与分段 | `live-turn.js:146–213` | 工具按 callId upsert；出现工具时关闭当前文本段，结果回填原工具段，保持文字/工具交错。 |
| Agent 生命周期 | `live-turn.js:270–428` | user/preparing → start/reset → delta append → tool call/result → approval/error → done/idle。文本是直接追加，没有 eventId/seq 去重。 |
| Runtime 子集 | `live-turn.js:436–520` | 处理 tool.started/completed、diff、tasks、phase、terminal；没有完整接通后端的 turn.started、text.*、message.recorded 等。 |
| 退忙/刷新 | `agent-events.js:29–84`、`bootstrap.js:54–108` | 60ms 合并刷新；另有可启动的 500ms running 查询校正忙闲。GetState/GetSession 是历史快照，不是丢失 delta 补流或 runtime seq 重放。 |
| 另一路 Codex 桥 | `app.go:740–755` | text/done 可映射；部分 phase/tool_result 名称与接收端所识别分支不同，不能认为与普通 Runner 等价。 |

### 呈现与交互定位

| 机制 | 精确源码 | 实际行为 |
|---|---|---|
| 连续工具聚合 | `frontend/src/js/render.js:231–266` | 连续、已完成、同分类工具聚合；running/approval/error/denied 单列。工具分类来自名称正则，不是并发执行分组；调用数不等于不同文件数。 |
| 工具详情折叠 | `render.js:174` | 展开主要保存在 DOM 的 hidden/class 中，未形成稳定的 session/item 展开存储。 |
| 审批提交 | `render.js:300–313` | 调用 ResolveApproval 后立即把本地行改为 running/denied，不 await、没有失败回滚，不适合宿主安全审批。 |
| 历史归并 | `render.js:356` | call/result 用 callId 归并，但 diff 挂最近工具，runtime 也未用 toolCallId 精确定位 diff。并发乱序场景不能沿用该启发式。 |
| 正文 | `render.js:440,599–692` | 历史及实时正文主要用 textContent，并非完整 Markdown 渲染。`live-thinking` 只是 Thinking 状态提示，不是可展开的 reasoning 正文。 |
| 实时重绘 | `home.js:453–469` | 删除并重建 live row；运行时无条件 scrollTop=scrollHeight，展开/工具内部阅读位置会丢，也会覆盖用户上滚意图。 |
| 历史滚动 | `home.js:405–450` | 全量重建历史前判定 140px near-bottom，提供 Jump to latest；没有可见消息锚点恢复。 |
| composer/停止 | `home.js:497` | 运行中发送走 interrupt，没有等价的 steer/queue；停止失败后也会乐观取消本地忙态。 |
| 问答 | `live-turn.js:53` | 包装为 waiting_approval 工具行，接收路径没有完整的自由文本/多选结构化答案提交。 |

限定读取范围中未发现独立 worklog 层、子代理时间线或前端回归测试入口。未执行参考端，所以这些是静态源码结论，不是对参考应用的实机测量。

## 二、与 Harness 的差异及取舍

| 层 | 参考端 | Harness 旧链路 | 本次采用 |
|---|---|---|---|
| 传输 | Wails 双通道推送 | HTTP `/messages?since=N` 增量轮询 | 保留 400/1200ms 轮询、since 排他游标、JWT、abort/generation、退避和 404 停止。 |
| 临时与持久态 | liveTurn 与历史快照两套状态 | draft(kind/text) 与 durable 行身份分离，UI 追加固定 `__draft` | 临时片段与持久片段共享 item_id；持久内容权威，preview 不落历史。 |
| 执行边界 | 单例 liveTurn | DB 已有 revision，主消息 API 未贯通 | 显式 revision、turn_started 与 source_activity_ids；人工输入不等同于每次执行。 |
| 工具 | callId upsert | call/result 配对，但每条事件扫描数组 | 保留按调用身份回填，增加跨 revision 隔离、结果先到、重发/乱序处理。 |
| 分组 | 已完成同类工具 | 工具组→过程组→工作日志 | 保留三层；活跃、失败/拒绝、待审批不藏进默认折叠；最终回答在日志外。 |
| reasoning/正文 | 状态提示/纯文本 | 完整 reasoning、Markdown | 保留完整正文、单行最新思考预览、点击查看全文和代码复制。 |
| 展开/滚动 | DOM 状态、重建、强制追底 | 稳定 disclosure 与阅读权已有雏形，DOM 控制散在 App | 抽取共享呈现/跟随控制；按会话/item 保留展开及阅读位置，跨帧 pin 可被上滚取消。 |
| 审批 | 乐观改状态 | 本地组件记住已处理，重挂载/外部决定后失真 | 现有 pending GET 为权威；提交后重新核对，失败原因可见；策略观测不是批准。 |
| 插队/子代理 | 没有等价完整语义 | user 行包含 steer 和 task-notification，被误判为新人工轮次 | 显式 origin，ack 回写气泡状态；保留 PendingNotes、后台唤醒与安全 interrupt 降级。 |

**没有引入** SSE/WebSocket、Wails、第二套 UI 设计系统、原生 Codex 专属问答/多模态载荷、模型切换路由或新的 Norma 内核行为。

## 三、宿主事件契约

### 身份与来源

- conversation_id：会话隔离。
- revision：一次宿主执行/检查点边界，不是消息 seq；一次执行可能消费多个插队和子代理通知。
- seq：持久 activity 的幂等去重与轮询游标。
- metadata.item_id：连续 text/thinking 片段的稳定身份，preview 与对应 flush/result 相同。
- tool_use_id：工具 call/result 配对；前端以 revision + 调用 ID 隔离。
- metadata.origin：human / steer / delegation / trigger / system，辅助恢复/回注路径可标记更具体来源。
- turn_started.metadata.source_activity_ids：这次执行实际消费的持久输入行，不从最近一条 user 盲猜。
- result.metadata.status/reason：结构化终态；旧记录仍保留摘要兼容，不改写历史正文。

`conversation_activities.metadata` 在 schema 尾部幂等添加。沿用 Activity.Metadata 和已有 conversation_revisions，不平行维护第二份事件历史。消息 API 增加 metadata/revision 为兼容扩展，旧字段与 since 含义不变。

### preview 与 durable 交接

```text
host capture 分配片段 item_id → versioned preview
  → emit 持久 Activity（同 item_id）
  → 成功提交后清除 preview / 推进提交版本

poll：先取 preview 快照 → 再查持久 activity
  → 可以同时返回同片段的旧 preview 与已提交 activity
  → reducer 根据 item_id 选择 durable，绝不显示两份
```

先读取 preview 可避免“DB 查询结束后 preview 已清，但 DB 结果仍未包含提交行”的空窗。ticker/clear 的单调版本和 run/revision 栅栏防止迟到 preview 复活。持久化失败必须记录诊断，不得伪造成功提交状态；进程中丢失的 preview 仍不可恢复。

### 前端边界

- `lib/activity-feed.js`：网络/重试/游标/生命周期，不把连接状态当生成状态。
- `lib/timeline.js`：纯 indexed reducer，持久 rows 与含 preview 的 projectedRows 分开；空闲快照引用稳定。
- `lib/process.js`：turn/item → 工具组/过程/工作日志的纯投影；按 turn 缓存完成对象，preview 不触发全历史重建。
- `Transcript.jsx`：主会话与子代理复用正文、思考、工具、通知、审批行；scope 隔离父子状态，子代理 preview 的 durable 身份只在其数据源实际提供时才能保证。
- `lib/approvals.js`：共享 pending 读取、提交与核对；实际审批门禁仍在后端唯一 veto 点。
- `lib/scroll-follow.js` + hooks：同一套用户意图跟随控制，width reflow/程序回声不夺取阅读权，jump 需连续多帧稳定。
- `hooks/useDisclosure.js`：持久虚拟卸载展开态；用户选择高于自动默认值。

兼容旧记录时只识别实际存在的 `<task-notification>` 外壳和插队载荷，不从工具名/任意 XML 标签猜测后台执行来源。未知 activity 保留为可展开系统记录；usage 和政策观测更新状态但不刷正文。

## 四、验证方法与局限

自动化入口：

```bash
npm --prefix web test
npm --prefix web ci --no-audit --no-fund
npm --prefix web run build
# 需安装 Python Playwright 与 Chromium；所有 API 拦截为合成记录，不调用真实模型。
npm --prefix web run dev -- --host 127.0.0.1 --port 3021 --strictPort
python -I web/tests/browser/transcript_smoke.py --url http://127.0.0.1:3021/app/ --out <scratch-dir>
go vet ./...
go test -p 1 ./... -count=1 -timeout=10m
```

DB 集成只用明确隔离的数据库，并设置与 DSN 相同的 HARNESS_TEST_DB。不得从本机开发库猜密码或修改认证来跑测试。数据库/服务器测试不能与运行中的应用共用同一个测试库。

浏览器 fixture 驱动实际 React 控制台和组件，但 API 数据是可辨识的本地合成记录，不证明真实 LLM 调用或断电恢复。数据库的持久化与恢复语义由相应 Go 测试覆盖；本次不承诺 token delta 可恢复。测试输出、截图和实际通过/失败/跳过在交付时分别报告，不把 fixture 当真实生产会话。
