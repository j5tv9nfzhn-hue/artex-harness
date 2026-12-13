<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset=".github/assets/artex-mark-on-dark.png">
  <img src=".github/assets/artex-mark-on-light.png" width="104" alt="artex-harness">
</picture>

# artex-harness

**面向授权测试场景的单 agent 执行骨架**

循环 · 状态 · 留痕 · 人工干预

[![ci](https://github.com/j5tv9nfzhn-hue/artex-harness/actions/workflows/ci.yml/badge.svg)](https://github.com/j5tv9nfzhn-hue/artex-harness/actions/workflows/ci.yml)
![UI](https://img.shields.io/badge/UI-React%2019%20%C2%B7%20Vite%207-61DAFB)
![License](https://img.shields.io/badge/license-AGPL--3.0-blue)

[安装](#安装) · [Windows](#windows-powershell) · [首次使用](#首次使用) · [配置](#配置) · [开发与-ci](#开发与-ci) · [首发验收](docs/RELEASE-ACCEPTANCE.md)

</div>

artex-harness 是一个 Go 服务，提供 HTTP API、agent 引擎与内嵌控制台。对话、消息、工具调用和审批记录保存在 PostgreSQL，transcript 与会话工作区文件保存在磁盘。使用范围限于已获明确授权的系统，条款见 [DISCLAIMER.md](DISCLAIMER.md)。

> **适用性说明**：经公开靶场测试验证，本项目已可替代原双图项目（上游 ARTEX 的资产图 + 探索图任务运行时）承担**常规的、已获授权的网站渗透测试**任务；历史任务/图谱数据保留只读，不再作为运行时依赖。使用范围严格限于已获明确授权的目标。

控制台以「对话即任务」为唯一产品面：新建对话、发消息即开始一轮，模型与推理深度属于这条对话本身（不再需要先建任务）。同一对话可以连续多轮，可随时停止生成，也能重启续聊。

- 模型在「设置 → 供应商与模型」维护，推理深度/模型选择在输入框旁切换；审批规则在「设置 → 权限与审批」维护。
- 右侧可打开子代理、工作台、浏览器或系统面板；工作台提供会话文件与终端，数据落在该对话自己的会话目录。
- 顶栏可切换「对话 / 用量 / 发现 / 轨迹」：每轮开始时分配 revision 并做文件快照，轨迹与回放对对话生效；检查点快照只用于消息气泡回滚（ADR-0011），没有独立页面。
- 子代理（通用 / 只读侦察 / 验证）支持前台等待与后台运行；后台子代理完成后以通知回到对话，主线不受阻塞。子代理是独立上下文，不占父对话的上下文窗口。
- 「设置 → 存储管理」按分类显示数据目录的占用与时间线，支持批量永久删除 / 移入垃圾桶 / 复制 / 移动到指定目录，「会话日志」读取始终记录的用量账本。

历史上基于任务的 planner/worker 管线与任务侧运行时（`Engine`/`harnessLoop`/`/api/tasks*`）已在 ADR-0007 中删除；`tasks`、`explorations` 等表仅作为历史数据保留（发现仍保留 `task_id` 归属），控制台不创建、也不展示任务。

[现存截图](docs/screenshots/README.md) 属于历史版本，含已移除的界面元素，尚未重拍，不能作为当前操作说明或首发验收证据。

## 安装

### 环境要求

| 依赖 | 要求 |
|---|---|
| Go | 源码构建使用 **1.26.3+**，以 [go.mod](go.mod) 为准；安装脚本使用本机工具链，不自动下载 Go |
| Node / npm | 安装脚本与前端构建需要 **Node 20.19+ / 22.12+**（Vite 7）；建议 Node 22 LTS |
| PostgreSQL | **14+**；Docker 路径使用 `postgres:16-alpine`，应用启动时自动建表与迁移 |
| Docker | Docker 路径需要运行中的 Linux 容器 daemon、BuildKit 与 **Compose v2.20+**；支持 amd64/arm64 |
| Bash | Linux/macOS 或 Windows Git Bash；Windows 本机运行也可直接使用下面的 PowerShell 步骤 |

预编译包已经包含控制台，启动它不需要 Go、Node 或 npm。Bash、Python、MCP 与浏览器等工具能力取决于运行环境，浏览器自动化另需相应 MCP 和浏览器；这些能力不影响打开控制台。首次源码构建会下载 Go/npm 依赖；Docker 运行镜像还会安装工具与 Chromium，需要网络与足够的磁盘空间。

### Docker：从全新 clone 安装

本项目使用**本地构建的** `artex-harness:<ARTEX_TAG>` 镜像。仓库没有约定可直接拉取的公网 ARTEX 镜像，首次运行必须完成构建。宿主机需要上表中的 Go、Node/npm 与 Docker；Dockerfile 负责组装运行环境。

```bash
git clone https://github.com/j5tv9nfzhn-hue/artex-harness.git
cd artex-harness
bash install.sh docker
```

脚本依次执行：检查工具链与 Docker → 首次生成 `.env` → `npm ci` 与控制台构建 → 按 Docker 平台交叉编译 Linux 二进制到 `dist/artex-harness-linux-<arch>/` → `docker compose build artex-harness` → 启动 PostgreSQL 与应用并等待健康。成功后访问 **http://localhost:8797/app/**；8798 是流量记录代理，绑定宿主机回环地址。

本机网关接容器：模型网关跑在宿主机时，供应商 `base_url` 填 `http://host.docker.internal:<端口>`，不要填 `127.0.0.1`（在容器里那是容器自己，不是宿主机）。compose 已给应用服务配 `extra_hosts: host.docker.internal:host-gateway` 供 Linux Docker 解析该名。多对话并行调用本地推理网关时，请求会按网关的算力串行排队，这是正常等待而非连接故障——程序对本地端点不设响应头等待上限，排队较久属正常；需要放弃时用「停止生成」。

`.env` 首次生成 48 位十六进制随机数据库密码，权限在支持 POSIX 权限的系统上为 0600，密码不在终端显示。重复执行沿用 `.env` 和原有卷。不要用 `.env.example` 的 `change-me-please` 部署，脚本会拒绝该示例值。

若自行编辑密码，按 Compose `.env` 规则引用和转义；例如单引号可保留 `$`、`#`、空格等字面值。脚本不把 `.env` 当 shell 执行。Compose 将凭据分别传入 `PGUSER`、`PGPASSWORD`、`PGDATABASE`，由 pgx 读取，密码不会被拼入 URI；已有数据库卷的密码必须保持一致，改 `.env` 不会修改卷里的数据库角色密码。不要把 `.env`、完整的 `docker compose config` 输出或模型密钥贴到日志中。

```bash
docker compose ps
curl --fail http://localhost:8797/api/health
docker compose logs -f artex-harness
docker compose stop
# 再次启动（已有本地镜像）
docker compose up -d --no-build --pull never --wait --wait-timeout 120
```

安装与更新的构建步骤失败会立即退出，并指出失败阶段；构建失败时尚未替换旧容器。若启动健康检查失败，运行 `docker compose ps` 和 `docker compose logs --tail 100` 查看原因；应用尚未健康时不能视为安装成功。`/api/health` 只证明服务可用，真实模型回复另按[首发验收](docs/RELEASE-ACCEPTANCE.md)核对。

### Docker 更新

先备份数据库与 `data-harness/`，再在**同一项目目录**中更新源码、构建和启动：

```bash
git pull --ff-only             # 仅 Git 工作副本需要；快进失败先处理，不继续更新
bash update.sh docker
```

没有 `.git` 的源码包应先替换为要部署的源码，再执行更新。`update.sh` 使用当前工作副本，共用首次安装的构建链；不会尝试拉取 `artex-harness` 镜像。`ARTEX_TAG` 只是本地镜像标签，修改它不等于切换源码版本。PostgreSQL 默认复用本机已有的 `16-alpine` 镜像，需要更新该基础镜像时可单独执行 `docker compose pull postgres-harness`。

保持 Compose 项目名、`.env`、`pgdata-harness` 卷、`data-harness/` 和 `skills/` 不变。不要用 `docker compose down -v` 做普通更新，该选项会删除数据库卷。Docker 部署以源码重建为更新入口；容器内单独换二进制会在下次重建时被镜像覆盖。

### 本地源码安装（Linux / macOS / Git Bash）

先准备 PostgreSQL。已有数据库可直接使用；下面是**首次创建**本机测试用 PostgreSQL 的例子，密码通过环境传入，避免出现在命令参数里：

```bash
read -rsp 'Postgres 密码（不回显）: ' POSTGRES_PASSWORD; printf '\n'
export POSTGRES_PASSWORD
docker run -d --name artex-harness-pg -p 127.0.0.1:5433:5432 \
  -e POSTGRES_USER=artex_harness -e POSTGRES_PASSWORD -e POSTGRES_DB=artex_harness \
  -v artex-harness-local-pg:/var/lib/postgresql/data postgres:16-alpine
unset POSTGRES_PASSWORD
```

容器已存在时用 `docker start artex-harness-pg`，不要重复 `docker run`。确认数据库就绪后执行：

```bash
bash install.sh local
```

脚本询问数据库字段，密码输入不回显，以 Node `JSON.stringify` 生成 `artex-harness.json`，可正确保存引号、反斜线等字符。已有配置或 `HARNESS_PG_DSN` 会被沿用。脚本构建前端与后端，随后进入 `start.sh`（Windows 为 `start.bat`）守护启动，保持终端运行；Ctrl-C 停止。守护脚本负责进程异常重试与更新请求后的重新拉起，不会安装系统服务。

本地更新前先停止旧的守护脚本，再更新源码并执行 `bash update.sh local`。脚本检查默认 8797 端口，完成构建后自动进入同一守护入口；使用其他端口的旧实例也须自行停止。旧 `config.json` 可在确认属于本项目后复制为 `artex-harness.json`，避免与上游 ARTEX 的配置混用。

只使用仓库已提交的控制台产物时，可以纯 Go 编译并以守护脚本启动：

```bash
GOTOOLCHAIN=local go build -trimpath -o artex-harness ./cmd/artex
sh ./start.sh
```

这种方式需要先准备数据库配置。前端源码发生变化后必须重建 `server/console-app/`；安装与更新脚本始终重建前端，避免沿用旧界面。

## Windows PowerShell

源码与预编译包均在包含 `artex-harness.exe`、`start.bat`、`skills/` 的目录运行。以下命令适用于 PowerShell 5.1+；执行外部命令失败时应立即停止后续步骤。

### 源码构建

安装 Go 与 Node 后确认 PATH。当前环境若使用 `E:\Go\go1.26.11`、`E:\Git`，可临时加入：

```powershell
$env:Path = 'E:\Go\go1.26.11\bin;E:\Git\cmd;' + $env:Path
go version
node --version
npm.cmd --version

Push-Location .\web
try {
    npm.cmd ci --no-audit --no-fund
    if ($LASTEXITCODE -ne 0) { throw 'npm ci 失败' }
    npm.cmd run build
    if ($LASTEXITCODE -ne 0) { throw '控制台构建失败' }
} finally { Pop-Location }
$env:GOTOOLCHAIN = 'local'
go build -trimpath -o .\artex-harness.exe .\cmd\artex
if ($LASTEXITCODE -ne 0) { throw 'Go 构建失败' }
```

随后按「数据库配置与启动」生成配置，在一个终端运行 `.\start.bat`，再从另一个 PowerShell 终端执行 `Start-Process 'http://localhost:8797/app/'` 打开界面。若用 Git Bash 走 Docker 安装，可在仓库根目录执行 `& 'E:\Git\bin\bash.exe' ./install.sh docker`，Docker Desktop 须切到 Linux 容器模式。

### 预编译包

从本仓库 Releases 或 Actions 中选择**实际存在**且匹配本机架构的 Windows 包（`pkg-windows-amd64` / `pkg-windows-arm64` 或汇总构件 `artex-CL`）。这些是二进制归档，不是 Docker 镜像；可用 `Get-FileHash -Algorithm SHA256` 对照同次构建的 `SHA256SUMS`，签名说明见 [.github/CI.md](.github/CI.md)。

```powershell
$archive = Read-Host '下载的 Windows zip 完整路径'
Expand-Archive -LiteralPath $archive -DestinationPath .\artex-harness-release
Get-ChildItem .\artex-harness-release
# 进入解压后包含 artex-harness.exe 与 start.bat 的目录，再做下面的配置。
```

### 数据库配置与启动（源码 / 预编译通用）

先准备 PostgreSQL 数据库与账号。以下示例连接本机 5433 的 `artex_harness`，远端或本机 PostgreSQL 安装请相应调整 host、port、sslmode。**在 exe 所在目录**运行；已有配置时保留原文件。

```powershell
if (Test-Path .\artex-harness.json) { throw '已有配置，请保留或先备份；不要覆盖' }
$dbCredential = Get-Credential -UserName artex_harness -Message '输入 PostgreSQL 账号与密码'
$config = @{ database = @{
    host = '127.0.0.1'; port = 5433; user = $dbCredential.UserName
    password = $dbCredential.GetNetworkCredential().Password
    dbname = 'artex_harness'; sslmode = 'disable'
} }
$json = $config | ConvertTo-Json -Depth 5
[IO.File]::WriteAllText((Join-Path (Get-Location) 'artex-harness.json'), $json, [Text.UTF8Encoding]::new($false))
Remove-Variable dbCredential, config, json
.\start.bat
```

`ConvertTo-Json` 处理密码的 JSON 转义，UTF-8 无 BOM 写入兼容 Go 的 JSON 读取。配置文件含数据库密码，请限制本机访问且勿提交。`HARNESS_PG_DSN` 的优先级高于该文件，配置不生效时先检查是否残留旧环境变量，检查时不要打印连接串。

守护窗口保持运行，另开浏览器访问 **http://localhost:8797/app/**。本地不再通过直接双击 exe 作为正式启动入口。更新预编译包时先停止旧 `start.bat`，备份数据库和数据目录，替换二进制、启动脚本与技能文件，保留自己的配置与 `data-harness/`，再运行 `start.bat`。有多个同名端口监听或残留守护窗口时先停止旧实例。

Windows 下命令执行能力会探测 Git Bash 等 shell；可在「设置 → 运行环境」检查路径。当前环境的 Git Bash 可使用 `E:\Git\bin\bash.exe`。仅打开内嵌控制台不需要 Node；浏览器 MCP 等工具另有运行依赖。

## 首次使用

1. 打开 `/app/`，在首次设置表单设置管理密码（至少 8 位，二次确认）。用户名固定为 `ARTEX`；这不是数据库密码，也没有内置登录密码。忘记管理密码可在服务器使用仓库的 `reset-password.sh`，先阅读其提示。
2. 在「设置 → 供应商与模型」添加供应商，填写 API 格式、端点、密钥和模型。可获取模型列表，也可手动填写模型名。供应商是持久的连接容器：模型可自由增删，删除最后一个模型不会删除供应商；删除全局默认模型时会自动改选下一个。首次添加的首个模型应成为默认模型，核对列表中的「默认」标记；其他模型通过「设为默认模型」切换。获取列表成功不代表模型一定可以回复。
3. 在「系统 → 就绪」查看数据库、模型、技能与浏览器 MCP 的原因提示。模型项是配置就绪信号，真实调用需发消息核对；未启用浏览器工具时不要求浏览器 MCP 就绪。
4. 新建对话并发送一条消息即可开始；对话工作目录自动建立，工作台可查看文件与终端，顶栏可切换到对话、用量、发现与轨迹；检查点快照随消息回滚使用，没有独立入口。欢迎页会自动开一条新对话，发送后自动生成记录并按首条消息命名。
5. 在同一对话继续发消息；需要时点「停止生成」，草稿会保留。可在设置里选择是否默认展开思考过程。
6. 命中人工审批规则时，在事件流卡片点「允许」或「拒绝」，并核对工具是否实际执行、拒绝原因是否留下记录。
7. 需要并行独立工作时，让模型派发子代理；后台子代理完成后会收到通知，可在「子代理」面板查看实时进度与明细。
8. 模型在侦察、具体漏洞验证、取证与写报告时会自动加载对应内置技能（黑盒方法论与判据纪律，覆盖 Web 注入/越权/认证、代理层与竞态、云与容器、企业身份、移动 APK、CI/CD、LLM 应用）；技能由 description 触发，不需要手动点名，也可在对话里直接说"用 xx 技能"。

连续对话、停止生成、重启续聊与审批属于首发验收范围。**业主已确认 2026-12-07 构建的六条首发验收（含真实模型端到端）通过**；该记录早于 ADR-0007，任务侧步骤已不适用，ADR-0007 后的当前构建尚未重新复核。复核方法与历史记录见 [docs/RELEASE-ACCEPTANCE.md](docs/RELEASE-ACCEPTANCE.md)，不能把历史结论直接当作当前构建的端到端证据。

## 配置

监听地址和数据目录由启动参数控制；数据库与技能目录可写在 `artex-harness.json`。模板见 [config.example.json](config.example.json)，其中 `skill_dir` 是示例绝对路径，使用模板时请删除该字段或改为真实路径。

| 配置 | 默认 / 用法 |
|---|---|
| `-addr` | `:8797`，HTTP API 与 `/app/` |
| `-proxy` | `127.0.0.1:8798`，流量记录代理；传 `-proxy ""` 关闭 |
| `-data` | exe 同级 `data-harness/`，保存会话工作区、transcript、截图、证据等 |
| `-open-browser=false` | 关闭启动后自动打开浏览器 |
| `HARNESS_PG_DSN` | 优先于文件中的 `database`；可以是 URI 或 pgx/libpq 字段格式；URI 密码须 URL 编码 |
| `HARNESS_CONFIG` | 显式指定配置路径；默认寻找当前目录或 exe 同级的 `artex-harness.json`，兼容旧 `config.json` |
| `ARTEX_SKILL_DIR` | 优先于配置文件 `skill_dir`；默认 exe 同级 `skills/` |
| `ARTEX_LLM_PROVIDER/MODEL/BASE_URL/PROXY` | 无界面时引导模型配置；密钥使用对应的 `ANTHROPIC_API_KEY` / `OPENAI_API_KEY`；通常直接在设置里管理模型 |
| 运行时长预算 | **已移除**：主对话与子代理都不设墙钟预算，运行到完成；仅「停止生成」或关闭服务会取消。`agents.run_seconds` 列保留为历史，`HARNESS_SUBAGENT_TIMEOUT` / `HARNESS_RUN_BUDGET` 不再读取（ADR-0014） |
| `HARNESS_LLM_IDLE_TIMEOUT` | LLM 流式响应体的空闲上限，默认 `180s`（远端端点）；本地端点默认不限，显式设置后生效；`0`/`off` 关闭。用于把“连上了但不再吐字节”的网关挂死转成可重试的流错误 |
| `HARNESS_SHUTDOWN_DRAIN` | 默认 `30s`，退出时等待对话轮次与委派收尾；Compose 给容器 45s 停止宽限 |

源码、预编译包默认不读取 `.env`；它用于 Compose。上游的 `ARTEX_PG_DSN` 不用于本项目，请使用 `HARNESS_PG_DSN` 或本项目 JSON 配置。直接写 JSON 的密码必须正确转义，建议使用上面的生成方法。

`ARTEX_DEV_NO_AUTH=1` 会跳过后端认证，只用于受控的本机开发。开发前端的 `VITE_DEV_NO_AUTH` 不替代后端认证，`dev.sh` 默认设为 `0` 保留登录门；生产构建忽略该前端开发开关。

## 开发与 CI

控制台源码位于 `web/`（React 19 + Vite 7，base `/app/`），产物写入 `server/console-app/` 并通过 `go:embed` 嵌入。更改前端后须构建并提交产物。

```bash
(cd web && npm ci --no-audit --no-fund)
bash dev.sh
# 前端：http://localhost:3020/app/；/api 代理到 127.0.0.1:8797
# Ctrl-C 停止前后端；后端代码改动后重启 dev.sh。

(cd web && npm test && npm run build)
go vet ./...
go test ./... -count=1 -timeout=10m
```

数据库集成测试会重建 schema，**只能指向独立测试库**。必须同时设置 `HARNESS_TEST_DB` 和 `HARNESS_PG_DSN` 且库名一致；本地开发数据库不可用于这些测试。未配置数据库时部分测试会跳过，不能由此宣称集成测试通过。

```bash
# 在独立 PostgreSQL 实例中先创建 artex_ci；DSN 使用自己的测试凭据，勿贴到共享日志。
HARNESS_TEST_DB=artex_ci HARNESS_PG_DSN='<独立测试库 DSN>' \
  go test -p 1 ./db ./server ./agent -count=1 -timeout=10m
```

CI 的 `frontend` 与 `backend` 是硬门槛：前者测试、构建并检查提交产物；后者执行脚本语法、Compose 配置、`go vet`、基础后端测试及隔离 PostgreSQL 集成测试，并检查关键数据库用例实际执行。完整后端测试只在 Linux 跑一次；Windows amd64 构建复用现有 Go 缓存补最小单元测试，不在六个平台重复完整测试。`build` 与 `release` 都依赖测试成功，详见 [.github/CI.md](.github/CI.md)。CI 无需真实模型密钥，也不替代六条手工验收。

## 运维与排障

同时备份 PostgreSQL 与 `data-harness/`，并妥善保存 `.env` / `artex-harness.json`、自己的技能和密钥文件。只备份数据库无法恢复 transcript 与会话工作区文件。重启续聊必须使用同一数据库和数据目录；容器重建可能轮换未持久化的 JWT 文件，届时重新登录。

本地与预编译包通过 `start.sh` / `start.bat` 启动，守护脚本处理退出码 75 的重启请求。当前设置里有更新入口；它依赖可用的 Release 和网络，更新协议的回滚也不能代替数据备份。Docker 部署使用前述源码重建路径。源码构建默认版本可能显示为 `dev`，这不表示已安装某个发布标签。

| 症状 | 检查与处理 |
|---|---|
| Docker 提示找不到本地镜像或 `dist/...` | 运行完整 `bash install.sh docker`；直接 `compose up` 不会替你编译 Go/前端 |
| Node engine / Vite 报错 | 检查 Node 20.19+ / 22.12+，重新执行 `npm ci` |
| 数据库密码认证失败 | `.env` / JSON 与原卷的数据库角色密码是否一致；更改配置不会改库内密码 |
| 页面打不开 | `docker compose ps` / 服务日志，确认 8797 无冲突；控制台路径是 `/app/` |
| 没有模型回复 | 核对默认模型、API 格式、端点、密钥与限额；就绪提示不等于真实调用成功 |
| 登录状态读取失败 | 检查 PostgreSQL 与服务端日志；数据库错误应显示失败，不能当作尚未设置密码 |
| 对话一直等审批 | 在事件流查看待决卡片并明确允许或拒绝；匹配规则在「设置 → 权限与审批」维护 |
| 文件或历史重启后缺失 | 检查是否沿用原数据库、`-data` 目录与挂载卷 |

进程以运行账号的权限执行工具。单实例、单账户部署，不支持多个实例共享一个数据库；面向外网部署前应自行配置访问边界、TLS 与反向代理。

## 文档与来源

- [首发验收](docs/RELEASE-ACCEPTANCE.md)：六条复核方法与 2026-12-07 历史构建的业主确认结果（当前构建尚待重新复核）。
- [前端升级与范围](docs/design/FRONTEND-UPGRADE.md)：当前交互、历史验证的边界。
- [CI](.github/CI.md)：硬门槛、隔离数据库、构建和发布依赖。
- [架构](ARCHITECTURE.md)、[功能清单](docs/15-FEATURES.md)、[设计记录](docs/design/DESIGN.md)：补充资料；带阶段标记的历史说明以当前代码和首发验收记录为准。
- [截图索引](docs/screenshots/README.md)：历史图片及重拍要求。
- [贡献约定](CONTRIBUTING.md)、[来源台账](PROVENANCE.md)、[使用条款](DISCLAIMER.md)。

执行底座来自 [ARTEX](https://github.com/j5tv9nfzhn-hue/ARTEX)，沿用 **AGPL-3.0**。改编或部署为网络服务时，应按许可证开放对应源码。上游说明保留在 [README-ARTEX.md](README-ARTEX.md)，作为历史来源阅读，不作为本项目当前安装指南。

**Norma 核心已独立维护**：[j5tv9nfzhn-hue/norma](https://github.com/j5tv9nfzhn-hue/norma)，Go module 为 `github.com/j5tv9nfzhn-hue/norma`。后续核心开发、版本和修复以我方仓库为准，不再与原 Norma 同步。宿主直接使用 Norma 的模型接口与运行器，不再维护 `agentsdk` 镜像/转换层（[ADR-0017](docs/adr/0017-direct-independent-norma.md)）。Harness 保留 `third_party/norma/` 固定源码快照以支持本地构建，版本与 commit 见 [`third_party/norma.lock.json`](third_party/norma.lock.json)；更新时三者一起变更。原作者 Apache-2.0 许可与版权声明保留在快照的 `LICENSES/`、`NOTICE`，本派生版本按 AGPL-3.0 分发。决策及维护流程见 [ADR-0016](docs/adr/0016-independent-norma-upstream.md)。
