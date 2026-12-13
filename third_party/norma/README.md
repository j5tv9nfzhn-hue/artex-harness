# Norma — Harness 独立核心

面向 artex-harness 持续演进的 Go Agent Harness 核心。

- **唯一维护仓库**：<https://github.com/j5tv9nfzhn-hue/norma>
- **Go module**：`github.com/j5tv9nfzhn-hue/norma`
- **工具链**：Go 1.26.3+
- **独立版本起点**：`v0.1.0`
- **维护策略**：独立开发、独立测试、独立发布；不与原 Norma 仓库同步。

## 来源与边界

2026-12-12 从 artex-harness 的 `third_party/norma/` 本地补丁快照独立建库，
完整保留已经使用的运行循环、Windows 工具执行、压缩、transcript 和子代理改动。
不是从原仓库重新拉取代码，也不是原版本 `v0.4.3` 的原样镜像。
`BASELINE.sha256` 记录迁移前 210 个输入文件的哈希；原始 Norma Git commit 无法从该源码包确认。

原作者与历史来源仅用于溯源，见 [NOTICE](NOTICE)。后续功能和修复以本独立仓库为准，
不建立原作者远端，不设置 fork 同步、定时合并或其他原版同步流程。

这是执行 SDK，不包含 Harness 的 HTTP 服务、数据库、React 控制台或业务提示词。
宿主继续负责工具授权、业务范围、运行取消和部署隔离。

## 主要包

| 包 | 职责 |
|---|---|
| `agentcore` | Session、Prompt、Resume、单次 Run 和宿主选项 |
| `harness` | 流式模型—工具循环、并发调度、插队与终止 |
| `llm` | 消息模型、Provider，以及 Anthropic/OpenAI 协议适配 |
| `tool` | 文件、shell、搜索、Todo、后台命令及 deferred 工具 |
| `permission` / `hook` | 权限决策和生命周期 hook |
| `compaction` / `noa` / `noaadapter` | 上下文管理及可选 NOA 压缩实现 |
| `subagent` / `coordinator` | 子代理执行和协调原语 |
| `transcript` | JSONL 转录与恢复 |
| `mcp` / `skill` | MCP 工具及技能加载 |
| `memory` / `plan` | 记忆和计划模式原语 |

Provider 保持协议中立，模块路径迁移不会改变模型选择或调用行为。

## 使用与验证

```bash
go get github.com/j5tv9nfzhn-hue/norma@v0.1.0

go vet ./...
go test ./... -count=1 -timeout=10m
```

本快照只提供库和测试，没有旧 README 中的 `cmd/agentcore` 或 `examples/` 目录。

**基线状态**：核心 vet 通过；NOA/NOA adapter 的 7 项测试失败已在迁移前快照复现，
尚未修复，不能宣称全量通过。明细见 [KNOWN-ISSUES.md](KNOWN-ISSUES.md)。

## 与 artex-harness 的关系

Harness 使用本仓库的固定版本；`third_party/norma/` 是该版本的源码快照，
通过根 `go.mod` 的 `replace` 参与本地及离线构建。Harness 的
`third_party/norma.lock.json` 记录版本与 commit；该文件属于宿主，不放进本核心模块。

修改执行核心时，先在本独立仓库测试并发布新版本，再显式更新 Harness 的版本、
源码快照与锁定记录。禁止修改已经发布的 tag。不要仅更新 `require` 而遗漏本地快照。

## 许可证

本派生快照按 **GNU AGPL-3.0** 分发，见 [LICENSE](LICENSE)。原 Norma 部分的
**Apache-2.0** 许可和 `Copyright 2026 Autumn-27` 保留在
[LICENSES/Apache-2.0.txt](LICENSES/Apache-2.0.txt)。这不移除原作者的权利，
也不把已有 Harness 改动重新授权为 Apache-2.0。来源及修改说明见 [NOTICE](NOTICE)。
