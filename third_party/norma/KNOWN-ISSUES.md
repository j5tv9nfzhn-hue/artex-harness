# 独立维护基线的验证状态

日期：2026-12-12。初始版本 `v0.1.0` 用于锁定独立维护起点，**不是全量测试已通过的声明**。

## 已验证

- 核心 `go vet ./...` 通过。
- Harness `go build ./...`、`go vet ./...` 和非数据库完整测试通过。
- 模块路径迁移后的 Go 文件仅有 imports 和来源注释变化，没有执行逻辑变化。
- Windows 本机核心全量测试中，下列 14 个包通过：`agentcore`、`compaction`、
  `coordinator`、`harness`、`hook`、`llm`、`mcp`、`memory`、`permission`、`plan`、
  `skill`、`subagent`、`tool`、`transcript`；NOA 两包另列。

## 继承的失败

Windows 本机 `go test -p 1 ./... -count=1 -timeout=10m` 的 7 项失败：

| 包 | 测试 | 观察结果 |
|---|---|---|
| `noa` | `TestAdaptiveGrowthTracksTheWindow` | 40K 与 400K 窗口得到相同 50K growth unit |
| `noa` | `TestSuppressionReleaseFitsInsideTheWindow` | 40K/64K 窗口的 suppression 解除要求过大的增长量 |
| `noaadapter` | `TestCompressFailsWhenArchiveDirIsUnwritable` | Windows 下 chmod 只读目录仍可写，测试的权限前提不成立 |
| `noaadapter` | `TestLongSessionStaysBounded` | 40K 窗口末十轮峰值 33,058 tokens，超过测试的 75% 目标 |
| `noaadapter` | `TestLongSessionWithPartiallyCompliantModel` | view 峰值 54,983 tokens，超过 40K 窗口 |
| `noaadapter` | `TestOverflowLearningIsWiredIn` | 200K 配置没有采用 provider 报告的 128K 窗口 |
| `noaadapter` | `TestTierTwoIsUnreachableOnSmallWindows` | tier 2 已实际触发，旧限制测试仍把该行为判为失败 |

从迁移前备份恢复了原模块身份、原始 Go 文件及依赖清单，重新执行上述 7 项：
**全部复现同样失败**。因此它们不是此次路径迁移引入的回归；其中包含实现问题、
已过时断言与平台差异，需在后续独立核心开发中分别处理。

没有删除测试、添加无条件 Skip、放宽断言或设置 continue-on-error。核心 CI 保持完整检查，
NOA 问题未修复前，包含这些失败的平台检查会如实显示失败。Linux/Windows 的远端 CI
状态以实际运行结果为准，本文件不提前声称远端通过。

数据库集成测试本次未执行（当前源码包没有可用的隔离数据库配置），基础测试中
需要数据库的用例跳过；这不算数据库集成通过。没有调用真实模型或启动服务。
