# ADR-0017 · 直接依赖自维护 Norma，移除宿主 SDK 镜像

- 日期：2026-12-12
- 状态：已接受（业主要求）
- 关联：[0016 独立 Norma](0016-independent-norma-upstream.md) · [0006 SDK 接缝](0006-stop-dual-track-restart-resume-sdk-seam.md)

## 背景

ADR-0006 为未来替换第三方引擎建立了宿主 `agentsdk` 消息/Provider 镜像与
`normabackend` 双向适配。ADR-0016 已将 Norma 确认为我方独立维护的执行核心。
现在两套同构类型与转换只增加维护和字段丢失风险，不再有替换外部内核的收益。

## 决定

1. 宿主直接使用 `github.com/j5tv9nfzhn-hue/norma/llm` 的消息、请求、Provider、
   配置、流事件、Accumulator 和压缩边界函数；Session、工具、transcript 也继续使用
   同一个 Norma 核心。删除整个 `agentsdk/`，不以 type alias 保留旧接缝。
2. 不改变供应商协议：Anthropic、OpenAI Chat Completions、OpenAI Responses 仍由
   Norma 实现。操作者选择模型；不新增默认供应商、故障转移、预算或视觉载荷。
3. 拒答判定属于产品语义，迁到 `harness/refusal`；保持保守文本判据，不触发换模型。
4. 保留现有 transcript/JSON 字段与工具参数、thinking signature、usage 语义；以宿主
   契约测试覆盖持久化兼容与并行工具流。独立核心版本/来源/快照哈希测试迁到 `agent`。
5. ADR-0006 的去双轨、恢复与连接规范仍有效；只取代其第4节“SDK 抽象层”。

## 核心修改与本地交付边界

业主本次只授权本机修改，不授权提交、推送或发布。NOA 修复在独立 Norma 工作树
进行；已发布 v0.1.0 与 Harness 的正式 `third_party/norma/` / 锁文件不改写。
用临时 modfile 的本地 replace 验证修复核心与宿主组合，不将工作树内容宣称为发布版本。
未来获授权后，应先发布核心补丁，再一起更新宿主 require、源码快照与锁文件。
因此“本地核心测试通过”和“正式嵌入快照全绿”必须分别报告。

## 验证要求

- 宿主类型/序列化/Provider 契约、委派初次启动与恢复、回放/评测及前端交互回归。
- 根与核心分开 vet/test，临时本地核心组合再测；不通过无条件 Skip 或放宽越窗断言隐瞒失败。
- DB 集成仅在明确隔离库执行；真实模型、真实外部目标与真实用户验收未执行时如实保留待验。
