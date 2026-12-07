#!/usr/bin/env bash
# 首装与更新共用本地构建路径；不依赖已发布的 ARTEX 镜像。
set -euo pipefail
cd "$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

info(){ printf '\033[36m[*]\033[0m %s\n' "$*"; }
ok(){   printf '\033[32m[+]\033[0m %s\n' "$*"; }
warn(){ printf '\033[33m[!]\033[0m %s\n' "$*" >&2; }
die(){  printf '\033[31m[x]\033[0m %s\n' "$*" >&2; exit 1; }
ask(){
  local prompt="$1" default="${2:-}" answer
  read -rp "$prompt${default:+ [$default]}: " answer || die "输入已结束，请重新运行脚本"
  printf '%s\n' "${answer:-$default}"
}
secret(){
  local answer
  IFS= read -rsp "$1: " answer || die "输入已结束，请重新运行脚本"
  printf '\n' >&2
  printf '%s' "$answer"
}

require_build_tools(){
  command -v node >/dev/null 2>&1 && command -v npm >/dev/null 2>&1 \
    || die "源码安装需要 Node 20.19+ / 22.12+ 与 npm；预编译包启动见 README"
  node -e '
    const [major, minor] = process.versions.node.split(".").map(Number);
    if (!((major === 20 && minor >= 19) || (major === 22 && minor >= 12) || major > 22)) {
      console.error("需要 Node 20.19+ / 22.12+（Vite 7）"); process.exit(1);
    }
  ' || die "Node 版本不满足构建要求"
  command -v go >/dev/null 2>&1 || die "源码安装需要 Go >= go.mod 中的版本（当前 1.26.3）"
  local go_version
  go_version="$(GOTOOLCHAIN=local go env GOVERSION)" || die "无法读取本机 Go 版本"
  ARTEX_INSTALL_GO_VERSION="$go_version" node <<'JS'
const fs = require("node:fs");
const minimum = fs.readFileSync("go.mod", "utf8").match(/^go\s+(\d+\.\d+(?:\.\d+)?)\s*$/m)?.[1];
const installed = (process.env.ARTEX_INSTALL_GO_VERSION || "").match(/^go(\d+\.\d+(?:\.\d+)?)$/)?.[1];
const cmp = (a, b) => {
  const x = a.split(".").map(Number), y = b.split(".").map(Number);
  for (let i = 0; i < 3; i++) if ((x[i] || 0) !== (y[i] || 0)) return (x[i] || 0) - (y[i] || 0);
  return 0;
};
if (!minimum || !installed || cmp(installed, minimum) < 0) {
  console.error(`请安装 Go >= ${minimum || "go.mod 的要求"}；脚本不自动下载 Go 工具链`);
  process.exit(1);
}
JS
}

ensure_docker(){
  command -v docker >/dev/null 2>&1 && docker compose version >/dev/null 2>&1 \
    || die "请先安装 Docker 与 Compose v2.20+（Windows/macOS 可用 Docker Desktop）"
  docker info >/dev/null 2>&1 || die "Docker 未运行或当前用户无权连接 Docker daemon"
  local version
  version="$(docker compose version --short)"
  ARTEX_COMPOSE_VERSION="$version" node -e '
    const v = (process.env.ARTEX_COMPOSE_VERSION || "").match(/^v?(\d+)\.(\d+)/);
    if (!v || +v[1] < 2 || (+v[1] === 2 && +v[2] < 20)) {
      console.error("需要 Docker Compose v2.20+，以使用启动健康等待"); process.exit(1);
    }
  ' || die "请升级 Docker Compose"
}

prepare_docker_env(){
  if [ -f .env ]; then
    info "沿用 .env；已有数据库的密码必须与卷中原密码一致"
  else
    # 自动生成纯十六进制密码，不打印默认值，不将密钥插入 sed 或 shell 命令。
    node <<'JS'
const fs = require("node:fs"), crypto = require("node:crypto");
fs.writeFileSync(".env", [
  "# 本地构建镜像；模型在控制台内配置。请勿提交此文件。",
  "ARTEX_TAG=latest", "POSTGRES_USER=artex_harness",
  `POSTGRES_PASSWORD=${crypto.randomBytes(24).toString("hex")}`,
  "POSTGRES_DB=artex_harness", "",
].join("\n"), { mode: 0o600, flag: "wx" });
JS
    ok "已生成 .env（随机数据库密码已保存，不在终端显示）"
  fi
  validate_docker_env
}

validate_docker_env(){
  # Compose 自己解析 .env；JSON 只通过管道传给 Node，不能将完整 config 打进日志。
  docker compose config --format json 2>/dev/null | node -e '
    let input = ""; process.stdin.setEncoding("utf8");
    process.stdin.on("data", chunk => input += chunk);
    process.stdin.on("end", () => {
      try {
        const services = JSON.parse(input).services;
        const pg = services["postgres-harness"].environment;
        const app = services["artex-harness"].environment;
        if (!pg.POSTGRES_PASSWORD || ["change-me-please", "yourpass"].includes(pg.POSTGRES_PASSWORD))
          throw new Error();
        if (pg.POSTGRES_PASSWORD !== app.PGPASSWORD || pg.POSTGRES_USER !== app.PGUSER || pg.POSTGRES_DB !== app.PGDATABASE)
          throw new Error();
      } catch {
        console.error("Compose 数据库配置无效：请检查 .env，替换示例密码，并保持两服务凭据一致（值已隐藏）");
        process.exitCode = 1;
      }
    });
  ' || die "配置检查失败，尚未构建或重建容器"
}

build_console(){
  info "安装前端锁定依赖并构建控制台 → server/console-app"
  (cd web && npm ci --no-audit --no-fund && npm run build) \
    || die "控制台构建失败，请检查上方 npm/Vite 错误；现有服务尚未替换"
}

build_docker(){
  local platform
  platform="${DOCKER_DEFAULT_PLATFORM:-$(docker info --format '{{.OSType}}/{{.Architecture}}')}"
  case "$platform" in
    linux/x86_64) platform=linux/amd64 ;;
    linux/aarch64) platform=linux/arm64 ;;
  esac
  case "$platform" in
    linux/amd64|linux/arm64) ;;
    *) die "Docker 需要 Linux amd64/arm64 容器模式；请检查 daemon 或 DOCKER_DEFAULT_PLATFORM" ;;
  esac
  export DOCKER_DEFAULT_PLATFORM="$platform"
  local output="dist/artex-harness-${platform//\//-}/artex-harness"
  build_console
  mkdir -p "$(dirname "$output")"
  info "在宿主机交叉编译 $platform → $output"
  CGO_ENABLED=0 GOOS=linux GOARCH="${platform#*/}" GOTOOLCHAIN=local \
    go build -trimpath -o "$output" ./cmd/artex \
    || die "Linux 二进制构建失败；现有容器尚未替换"
  info "构建本地 artex-harness 镜像（Dockerfile 只组装运行环境）"
  docker compose build artex-harness || die "本地镜像构建失败；请检查上方 Docker 构建错误"
}

start_docker(){
  # 首次获取 PostgreSQL；更新默认复用已有 16-alpine 镜像与数据卷。
  if ! docker image inspect postgres:16-alpine >/dev/null 2>&1; then
    docker compose pull postgres-harness || die "无法获取 postgres:16-alpine，请检查 Docker 网络"
  fi
  docker compose up -d --no-build --pull never --wait --wait-timeout 120 \
    || die "服务未在 120 秒内健康就绪；运行 docker compose ps 和 docker compose logs --tail 100 检查"
  ok "服务健康就绪 → http://localhost:8797/app/"
  info "日志：docker compose logs -f artex-harness；停止：docker compose stop"
}

install_docker(){
  require_build_tools
  ensure_docker
  prepare_docker_env
  build_docker
  start_docker
}

check_local_stopped(){
  node <<'JS'
const net = require("node:net");
const server = net.createServer();
server.once("error", () => {
  console.error("本地 8797 端口不可用：请先停止旧 start.sh/start.bat（或占用端口的服务），再运行安装/更新");
  process.exitCode = 1;
});
server.listen({ host: "127.0.0.1", port: 8797, exclusive: true }, () => server.close());
JS
}

prepare_local_config(){
  if [ -n "${HARNESS_PG_DSN:-}" ]; then
    info "沿用环境变量 HARNESS_PG_DSN（连接串不显示）"
    return
  fi
  local path="${HARNESS_CONFIG:-artex-harness.json}"
  if [ -f "$path" ]; then
    info "沿用已有数据库配置"
    return
  fi
  if [ -n "${HARNESS_CONFIG:-}" ]; then
    die "HARNESS_CONFIG 指定的配置文件不存在，请先创建该文件"
  fi
  [ ! -f config.json ] || die "发现旧 config.json，请先按 README 迁移到 artex-harness.json；不会覆盖旧配置"
  info "请连接已准备好的 PostgreSQL（安装方式见 README）"
  local db_host db_port db_user db_pass db_name db_ssl
  db_host="$(ask '数据库地址' 127.0.0.1)"
  db_port="$(ask '端口' 5433)"
  db_user="$(ask '账号' artex_harness)"
  db_pass="$(secret '数据库密码（不回显）')"
  db_name="$(ask '数据库名' artex_harness)"
  db_ssl="$(ask 'sslmode (disable/require/verify-full)' disable)"
  ARTEX_DB_HOST="$db_host" ARTEX_DB_PORT="$db_port" ARTEX_DB_USER="$db_user" \
  ARTEX_DB_PASSWORD="$db_pass" ARTEX_DB_NAME="$db_name" ARTEX_DB_SSL="$db_ssl" node <<'JS'
const fs = require("node:fs"), e = process.env;
const port = Number(e.ARTEX_DB_PORT);
if (!Number.isInteger(port) || port < 1 || port > 65535) {
  console.error("数据库端口必须是 1–65535 的整数"); process.exit(1);
}
const config = { database: {
  host: e.ARTEX_DB_HOST, port, user: e.ARTEX_DB_USER,
  password: e.ARTEX_DB_PASSWORD, dbname: e.ARTEX_DB_NAME, sslmode: e.ARTEX_DB_SSL,
} };
fs.writeFileSync("artex-harness.json", JSON.stringify(config, null, 2) + "\n", { mode: 0o600, flag: "wx" });
JS
  ok "已生成 artex-harness.json（JSON 转义已处理；密码不显示）"
}

build_local(){
  local goos binary=artex-harness
  goos="$(GOTOOLCHAIN=local go env GOOS)"
  [ "$goos" != windows ] || binary=artex-harness.exe
  build_console
  mkdir -p dist/local
  CGO_ENABLED=0 GOTOOLCHAIN=local go build -trimpath -o "dist/local/$binary" ./cmd/artex \
    || die "本地二进制构建失败；现有可执行文件尚未替换"
  mv -f "dist/local/$binary" "$binary" || die "无法替换二进制，请停止旧进程后重试"
  ok "编译完成 → $binary"
}

start_local(){
  info "守护式启动 → http://localhost:8797/app/（当前终端保持运行，Ctrl-C 停止）"
  case "$(GOTOOLCHAIN=local go env GOOS)" in
    windows) MSYS2_ARG_CONV_EXCL='*' exec cmd.exe /d /c start.bat ;;
    *) exec sh ./start.sh ;;
  esac
}

install_local(){
  require_build_tools
  check_local_stopped
  prepare_local_config
  build_local
  start_local
}

# update.sh 可以安全 source 本文件，共用工具链、配置、构建与守护启动逻辑。
if [[ "${BASH_SOURCE[0]}" == "$0" ]]; then
  echo "artex-harness 安装（宿主机需 Go / Node / npm）"
  echo "  1) Docker：本地构建镜像 + PostgreSQL"
  echo "  2) 本地：编译 + start.sh/start.bat（需已有 PostgreSQL）"
  case "${1:-$(ask '选择' 1)}" in
    1|docker) install_docker ;;
    2|local) install_local ;;
    *) die "用法：bash install.sh [docker|local]" ;;
  esac
fi
