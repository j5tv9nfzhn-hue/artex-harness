# ADR-0006 · 去双轨、重启续跑与 Agent SDK 抽象层

- 日期：2026-12-07
- 状态：已接受（业主指令本轮施工）
- 关联：[0002 以 ARTEX 为执行底座](0002-copy-artex-as-execution-base.md) ·
  [0004 HARNESS 运行模式](0004-harness-runtime-no-planner-worker.md)（其「两套运行模式长期并存」
  条款被本 ADR 取代） · [0005 成熟度与借鉴边界](0005-harness-maturity-and-borrowing-boundary.md)

> 2026-12-12：第4节 SDK 抽象层已由 [ADR-0017](0017-direct-independent-norma.md) 取代；当前宿主直接使用自维护 Norma，原文保留为历史。

## 背景

三件事在本轮一起落地：

1. **旧双轨已无保留价值**：控制台只暴露对话，任务面历史管线（planner/worker/
   mainagent + 意图队列）仅剩维护成本；且 `spawn_task` 漏传 `HarnessMode` 的老 bug
   会持续误建旧管线任务。
2. **进程重启/崩溃后在跑的工作直接蒸发**：对话轮次无结果行却无人续答；任务
   循环靠通用首轮输入近似续跑；后台子代理一律判 failed 且通知丢失。
3. **本地 HTTP 模型端点连不上**：格式/路径错配、全局代理劫持回环、无 scheme、
   空 key 被拒，四类问题都表现为运行期「连接失败」而非配置期报错。
4. **norma 深耦合**（118 个宿主文件 import norma，12 个包）：直接替换 SDK 不可行，
   但供应商层（llm）已是接口形状，可先立自有抽象层。

## 决定

### 1. 移除 planner/worker 执行核（双轨终结）

- 删除 `agent/planner.go`、`agent/worker.go`、`agent/mainagent.go`（Chat 部分）、
  `agent/goals.go`（目标拆解）、`agent/constraints.go`（约束注入段）、
  `agent/compaction.go` 的 Compactor（图压缩维护）；`server/engine.go` 的
  planner/worker 循环、意图认领、steer/kill/control-work 全部删除；
  `runFinalPlannerRound` 删除（超时收尾只剩 drain + 定终态）。
- `agent/tools.go` 的 `PlannerTools/WorkerTools` 及 add_intent/prove_goal/
  goal_met/kill_work/steer_work 工具删除；`MainAgentTools()` 收敛为当前
  单 agent 领域面（保留 set_goals/set_constraints/add_hint 的运行时写回）。
  worker-trace 只读工具保留为公开包装器供 Auto 跨任务读历史。
- **保留数据面不动**：`tasks` 表、`harness_mode` 列（兼容 DTO/存量）、探索图谱、
  findings、AG-UI、浏览器管理器、归档/恢复路径。`db` 的意图 FSM 函数保留
  （Frontier 仍供 graph_overview 渲染；其余暂无运行时调用方，删之会牵连
  archive/restore 硬编码表清单）。
- `harness_mode` 只进不出：列默认与存量行在 `db/schema.sql` 尾部迁移翻转为
  true；新建任务（HTTP 与 spawn_task）恒 true；`PUT .../harness-mode` 收到
  false 也按 true 执行并回 `deprecated`。运行时所有 `!HarnessMode` 门禁已删，
  内存态旧行同样按 HARNESS 跑。
- 从 `worker.go/planner.go` 抽出的共享 helper 落到 `agent/runhelpers.go`
  （defaultToolsExcept、truncOutput、bashEnv/proxyEnv、ensureRunDir、
  cmdOutDir、artifactSpec、WebSearchOpts、TriggerEvent）。

### 2. 重启/异常续跑

优雅关停路径不变（drain 窗口内轮次落库完成）。硬崩溃后启动恢复：

- **任务**：循环恢复时若 `FirstRunAt>0`，合成输入改用 resume 文案
  （「继续刚才被暂停中断的执行…」）而非首轮文案；transcript 续跑不变。
  已知残余窗口：handoff 已落 PG、transcript 未 append 的毫秒级间隙里被接收的
  输入仍可能丢失（PG↔JSONL 不可同事务，维持 ADR 既有注释结论）。
- **对话**：`db.UnansweredConversations` 扫描「最新 user 活动之后无 result 行」
  的会话（归档与复测会话排除；复测有自己的封存恢复）。轮次没开始（无 agent
  步骤）→ 以活动 detail 中的原话重发；已开始 → 发续答指令（transcript 已含
  原话，重发会重复）。附一条 system 说明活动。无可用模型时跳过（手动发消息
  仍从 transcript 续上）。实现：`server/conversations.go:resumeInterruptedConversations`。
- **子代理**：journal 里 running 的记录 Restore 时标 `interrupted` 并落盘
  （不再直接 failed）。启动时后台委派按原记录重派：同一条记录、同一隔离
  工作目录、原 prompt + 续跑注记 + 旧 sidechain 尾部（`agent/delegation_resume.go`）。
  前台委派落 failed（父轮次自动续答/续跑，由父 agent 决定是否再派）。
  任务侧在 `restoreTaskRuntimes` 起循环后、对话侧扫 `<data>/delegations/conv-*/`。
  顺修一个审计发现：任务侧后台委派此前没给 bg context 挂父会话 id，sidechain
  落在随机 UUID 目录（detail 视图找不到）；现与对话侧一致挂 `exp<N>-harness`。
- **明确不承诺**：生成途中的 token 流不可续（delta 从不落盘）；子代理重派是
  新会话（subagent.Run 无 resume API），进度靠工作目录文件 + 图谱已写回内容 +
  sidechain 尾部三路接续；运行时内存态（live 预览、回调）重启即失。

### 3. 本地 HTTP 模型端点修复

- `agent.ConfigFrom` 统一归一化：缺 scheme 时本地目标补 `http://`、公网补
  `https://`；anthropic 格式剥尾随 `/v1` 与完整端点后缀（杜绝 `/v1/v1/...`）；
  本地端点免 key 时发占位哨兵 `LocalNoKeySentinel` 放行建连。
- `agent.ProxyFuncFor`：LLM 代理对回环/私有/单标签主机恒直连（全局代理是为
  目标流量设的，远端代理连本地端点必然失败）；代理串缺 scheme 自动补 `http://`。
- `pgSaveProfile` 保存时归一化回存 base_url/proxy 并校验合法性（错误在配置期，
  不是运行期）；`pgListModels` 与真实调用共用同一归一化与代理解析（消除
  「列表通、对话连不上」假信号）；本地端点允许免 key 拉模型。
- 恢复 `POST /api/llm/test`：真实一轮最小补全的连接测试（媒体面板新增
  「测试连接」按钮），本地冷启动超时放宽到 90s。

### 4. Agent SDK 抽象层（norma 替换的准备）

> **已被 ADR-0017 取代（2026-12-12）**：以下保留为当时的决策记录。
> 宿主现已删除 `agentsdk` 与适配器，直接依赖自维护 Norma；下列“未迁”不再是待办。

- 新增 `agentsdk`（自有类型：Message/ContentBlock/Usage/CompletionRequest/
  StreamEvent/Provider/Accumulator/边界工具）与 `agentsdk/normabackend`
  （`norma/llm` 建连与双向类型转换的唯一适配器：
  `ToNormaProvider`/`WrapNormaProvider`）。
- 宿主代码的 llm 层已全量迁到 agentsdk 类型；norma 边界只剩转换点：
  `agentcore.Options.Provider`、`subagent.Config.Provider`、
  `harness.QueryDeps` 回调（`sidequestion/capture.go` Attach 内转换）、
  `transcript.Messages()/Record.Message`、`compaction.EstimateTokens`、
  浏览器截图标记块（`harness/browser/shim.go`，刻意保留 norma 类型并注明）。
- **未迁（下一轮按序）**：tool 契约（`tool.CoreTool`，62 文件）→
  Session/Event/HookRunner（agentcore/harness）→ transcript 落盘格式 →
  subagent/compaction/skill/MCP-stdio。映射表见调研结论（118 文件、
  12 包的耦合清单曾在本轮计划中产出，关键结论已并入本 ADR 附注）。

## 后果

- 正面：单一执行路径；崩溃后对话/任务/子代理三面都自动续跑；本地模型常见
  误配在保存期或直连规则下自愈；换 SDK 的第一刀（供应商层）已切完。
- 代价：`db` 层保留未被运行时使用的意图 FSM 函数（历史兼容）；`harness_mode`
  列成为恒真兼容列；子代理重派是「同记录新会话」而非真续跑（行为如实标注）；
  llm 层转换在每轮请求边界做字段拷贝（量级为消息数组，相对网络往返可忽略）。
- 风险：见 §2 的不承诺清单；`PUT harness-mode` 旧客户端若依赖 false 行为将
  收到 true + deprecated 字段，前端已无此入口。
