# ADR-0015 · 移除 LLM 路由轮询，供应商改为持久连接容器

- 日期：2026-12-10
- 状态：已接受（业主指令）
- 关联：[0001 业主决策](0001-owner-decisions.md)（决策 3 被本 ADR 取代） ·
  [0007 删除任务运行时](0007-remove-task-runtime.md)

## 背景

从上游 ARTEX 继承的 `llmpool` 把全部 LLM 配置串成一条轮询链：激活配置排链首，
其余按 `priority` 排序，同优先级组内轮换，失败进入冷却（熔断），还支持
`pool_exclude`、每配置健康分与「绑定配置失败也回退到链」的开关。

HARNESS 的「对话即任务」只有一个执行链，模型由操作者在会话/设置里显式选择。
这条轮询链带来的是：多条连接互相掩盖故障、成本与错误归因变模糊、设置页多出
与产品无关的优先级/排除/冷却概念；而且模型与连接被压在同一张
`llm_profiles` 表里，删掉最后一个模型就等于删掉供应商，无法先清空模型再换一批。

## 决定

1. **删除 LLM 路由轮询**：删除 `llmpool` 的 Pool/Registry/健康落库（
   `llm_profile_health`）、`server/llmpool.go`、`/api/llm/pool*`、
   `llm_pool_enabled` / `llm_pool_bind_fallback` 设置与运行开关 UI、
   `priority` / `pool_exclude` 列与 DTO 字段，以及重试策略里的 `breaker` 层。
   每次调用只使用解析到的那一个模型；失败按重试策略重试后如实报错，不再切模型。
2. **拒答检测保留**：`llmpool/refusal.go` 与拒答检测无关地搬进
   `agentsdk/refusal`，子代理收尾与 refusal eval 继续使用；拒答不再触发换模型。
3. **供应商成为持久连接容器**：新增 `llm_providers`（名称/协议/端点/代理/密钥），
   `llm_profiles.provider_id` 指向它；模型表保留连接字段作为同步副本，写入以供应商
   为准。供应商编辑在同一事务里传播到其全部模型。旧库启动时按原分组键一次性回填。
4. **模型可自由增删**：删除模型不会删除供应商；删除全局默认模型时在同一事务里
   提升最早存活的模型；删掉最后一个模型时系统回到「未配置」，下次保存模型时自动
   恢复默认。供应商只有在没有模型时才能显式删除。
5. **同名模型按供应商唯一**：`(provider_id, name)` 唯一，不再全局唯一。

## 边界

- 没有故障转移：供应商额度耗尽/密钥失效时，调用直接失败并显示原因；操作者需
  手动切换模型。这是业主明确接受的取舍。
- 任务时代遗留的 `task_llm_profiles` / `llm_chain_revision` 等休眠数据不动
  （ADR-0007 的边界）；它们没有运行时读者。
- 供应商行与模型行之间是级联关系：显式删除供应商会删除其模型，但接口拒绝删除
  仍有模型的供应商，UI 只对空供应商提供删除入口。

## 验证

- `go build ./...`、`go vet ./...` 通过；`agentsdk/refusal` 单测通过。
- `db.TestProviderSurvivesLastModelDelete`（删最后一个模型后供应商仍在、空供应商
  才可删）、`TestDeleteActiveProfilePromotesSurvivor`、
  `TestProviderUpdatePropagatesToModels` 在隔离库通过。
- `server.TestProfileParamsPersistThroughAPI` 覆盖供应商创建→模型保存→供应商改协议
  传播→模型参数更新/负数归零；前端测试与构建产物同步。
