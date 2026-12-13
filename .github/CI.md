# CI 构建、测试与发布

主流水线为 [workflows/ci.yml](workflows/ci.yml)：`gate → plan → frontend + backend → build → finalize → release`。`frontend`、`backend` 与构建矩阵里的测试均为硬门槛，没有 `continue-on-error`；`build` 必须等待前后端检查成功，`release` 还直接依赖 `frontend`、`backend`、`finalize`。发布仅在显式指定 tag 时执行。

本文说明已配置的检查，**不代表本次改动已在 GitHub Actions 运行通过**。真实模型和浏览器的首发验收另见 [RELEASE-ACCEPTANCE.md](../docs/RELEASE-ACCEPTANCE.md)。

## 检查与成本

| job / 步骤 | 检查范围与失败结果 |
|---|---|
| `gate` | 校验触发参数、平台、版本、发布标签与签名模式；错误即停止 |
| `plan` | 校验 Linux/macOS/Windows × amd64/arm64 六包清单、工具链目标、包名；生成矩阵与 `ACTION/plan.json` |
| `frontend` | Node 22；`npm ci`、`npm test`、`npm run build`；检查 `server/console-app/` 与提交产物一致 |
| `backend` | 单个 Ubuntu job：Bash/sh 语法、Compose 配置、宿主 `go vet ./...` 与无需数据库的 `go test ./...`；另在 `third_party/norma` 跑独立核心 vet/全量测试，再运行专用 PG16 集成测试 |
| `build` | 复用跨 workflow Go 缓存，按平台编译、打包 zip、检查归档；Linux amd64 校验实际包内二进制 `-h` |
| Windows amd64 的 `build` | 在同一 runner 和缓存中额外执行 `go test ./config ./guard ./harness/... -count=1 -timeout=2m`，覆盖配置、守卫与 HARNESS 基础行为 |
| `finalize` | 汇总选中平台归档，校验内容，生成 `SHA256SUMS`、`manifest.json` 与可选签名并回验 |
| `release` | 仅显式 tag 且前置任务全通过时，用 `gh release create --verify-tag` 发布归档与清单 |

完整后端测试在 Linux 执行一次；数据库相关包补跑一次真实 PostgreSQL 测试。Windows 只在 amd64 构建中补基础单测，不在六个目标上重复完整后端测试或重新构建前端。选择单独的 Windows arm64 构建时该 amd64 单测步骤不会执行；全平台首发包含它。Windows arm64 的二进制由原生 Windows runner 交叉编译，不代表 ARM 机器运行验收。

darwin 目标也在 Ubuntu runner 上交叉编译：`build.sh` 固定 `CGO_ENABLED=0`，产物是纯 Go 静态二进制，不需要 macOS 原生工具链。这样 macOS runner 容量紧张或排队时不会阻塞发布，同时减少一类 runner 开销。

### 隔离 PostgreSQL 门槛

`backend` 的 PostgreSQL service 使用 `postgres:16-alpine`，独立临时数据库与用户均为 `artex_ci`，宿主机端口动态分配。该实例不挂载生产数据卷，job 结束即销毁。密码是只用于 CI 的公开测试字符串，包含引号、反斜线、空格、`$`、`@` 等字符，用于验证 pgx 的分字段环境凭据。

集成步骤设置 `HARNESS_TEST_DB=artex_ci`，DSN 显式保留 `dbname=artex_ci` 供现有破坏性测试守卫核对；凭据通过 `PGUSER`、`PGPASSWORD`、`PGDATABASE` 提供，与 Compose 部署采用相同机制。先通过容器内 `psql` 核对数据库，再执行：

```bash
go test -json -p 1 ./db ./server ./agent -count=1 -timeout=10m
```

`-p 1` 将三个包串行运行，避免重建 schema 互相干扰。测试 JSON 临时输出保存在 `$RUNNER_TEMP/postgres-tests.jsonl`。命令失败直接阻断；成功后还检查以下用例产生 `pass` 事件，防止数据库不可用、库名守卫或 `t.Skip` 导致整个集成门槛被误判通过：

- `db.TestOpenSeed`：建表与种子数据，重复打开幂等性。
- `server.TestFindingWorkflowReporterBindsBeforeWritingReport`：发现流量绑定与报告写入全链路（ADR-0007 后任务网关已删，此门槛改挂发现工作流）。
- `server.TestConversationListRunningState`：对话运行状态。
- `agent.TestCaptureApprovalLifecycle`：假 provider 的审批、执行与结果留痕。

用例改名需同步此检查；其他因特定平台或外部能力跳过的用例仍应单独查看。基础 `go test ./...` 不提供数据库或真实模型密钥；它的成功不能代替集成检查。CI 也不依赖真实模型供应商，不能把假 provider 的结果记为外部模型验收通过。

## 触发与产物

自动触发：push `main`、push `v*` tag、指向 `main` 的 PR。手动触发接受：

**跳过 CL 编译**：提交信息包含 `[skip build]` 且本次不是发布（无 tag）时，`gate` 置 `build=false`，跳过交叉编译与汇总（`build`/`finalize`）；`frontend`（测试+产物一致性）与 `backend`（vet + 测试 + 隔离 PG）仍照常执行，因此不会绕过质量门槛。发布（显式 tag）永远不跳过。只改文档时可在提交信息加 `[skip build]`。

| 输入 | 用途 |
|---|---|
| `platform` | `all` 或 `linux/amd64`、`linux/arm64`、`darwin/amd64`、`darwin/arm64`、`windows/amd64`、`windows/arm64` |
| `tag` | 留空为普通 CL 构建；非空需为已在远端存在的 `vX.Y.Z[-suffix]` |
| `ref` | 要构建的分支或提交，留空使用触发 ref |

```bash
# 只构建一个平台，不发布
gh workflow run ci.yml -f platform=linux/amd64 -f tag= -f ref=
# 首发应全平台；tag 必须先推送并与目标版本对应
gh workflow run ci.yml -f platform=all -f tag=v1.2.3 -f ref=v1.2.3
```

PR 不发布。CL 版本为 `0.0.0-cl.<run_number>-<sha7>`。单平台过滤只影响构建矩阵，`plan` 仍检查六包清单，前后端门槛仍执行。辅助入口为 `.github/scripts/dispatch.sh`。

| 位置 | 内容 |
|---|---|
| `ACTION/` | `artex-<version>-<os>-<arch>.zip`、`SHA256SUMS`、`manifest.json`、`plan.json` 与可选 `SHA256SUMS.sig` |
| Actions `pkg-<os>-<arch>` | 单平台 zip，保留 7 天 |
| Actions `artex-CL` | 汇总构件，保留 14 天 |
| GitHub Release | 仅成功的显式 tag 构建发布附件；不发布 Docker 镜像 |

Windows 归档含 `artex-harness.exe` 与 `start.bat`；其他平台含 `artex-harness` 与 `start.sh`。所有归档还带技能、配置示例与 README。首装配置和启动见根目录 [README](../README.md)。

```bash
gh run download <run-id> -n artex-CL -D ACTION
(cd ACTION && sha256sum -c SHA256SUMS)
```

`secrets.ARTEX_SIGNING_KEY` 缺省时仅有 SHA256 校验，`manifest.json` 明确记录 `signing=none`。配置 PEM 私钥时 finalize 生成并回验签名；公钥验证命令：

```bash
openssl dgst -sha256 -verify pub.pem -signature SHA256SUMS.sig SHA256SUMS
```

## 缓存

[cache-warm.yml](workflows/cache-warm.yml) 按平台预热 Go 缓存。`backend` 和矩阵 `build` 都使用相同规则恢复 `GOMODCACHE` / `GOCACHE`：`<OS>-<arch>-artex-go-<go.sum hash>-w<ISO 周>`，按 hash 前缀、平台前缀回退。未精确命中时，仅 main 的非 PR 任务写回；PR 只恢复。Linux 后端门槛完成后，后续 Linux 构建可复用缓存，不为测试额外创建六套 runner。

`actions/setup-go` 的内置缓存关闭，避免同一 job 中两套 Go 缓存；前端使用 `actions/setup-node` 的 npm 缓存，key 由 `web/package-lock.json` 管理。缓存加速下载和编译，不跳过本次测试或产物一致性检查。
