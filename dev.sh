#!/usr/bin/env bash
# 开发模式：Go API(:8797) + 流量代理(:8798) + Vite(:3020/app/)。
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"
source ./install.sh
require_build_tools
check_local_stopped
[ -f web/node_modules/vite/bin/vite.js ] || die "请先运行：cd web && npm ci --no-audit --no-fund"

# 直接运行编译产物与 Vite，清理时能准确终止两个服务，避免 go run/npm 的中间进程。
binary=artex-harness
[ "$(GOTOOLCHAIN=local go env GOOS)" != windows ] || binary=artex-harness.exe
mkdir -p dist/dev
GOTOOLCHAIN=local go build -o "dist/dev/$binary" ./cmd/artex
export HARNESS_CONFIG="${HARNESS_CONFIG:-$PWD/artex-harness.json}"
export ARTEX_SKILL_DIR="${ARTEX_SKILL_DIR:-$PWD/skills}"
# 默认保留登录门；显式设置 VITE_DEV_NO_AUTH / ARTEX_DEV_NO_AUTH 才跳过认证。
export VITE_DEV_NO_AUTH="${VITE_DEV_NO_AUTH:-0}"

backend_pid=0
frontend_pid=0
cleanup(){
  trap - EXIT INT TERM
  [ "$backend_pid" -eq 0 ] || kill -TERM "$backend_pid" 2>/dev/null || true
  [ "$frontend_pid" -eq 0 ] || kill -TERM "$frontend_pid" 2>/dev/null || true
  [ "$backend_pid" -eq 0 ] || wait "$backend_pid" 2>/dev/null || true
  [ "$frontend_pid" -eq 0 ] || wait "$frontend_pid" 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 130' INT
trap 'exit 143' TERM

"./dist/dev/$binary" -addr 127.0.0.1:8797 -proxy 127.0.0.1:8798 -data "$PWD/data-harness" -open-browser=false &
backend_pid=$!
# --force: 每次启动重新预构建依赖并刷新模块 URL 的缓存指纹。开发服务被强杀后
# 浏览器缓存条目可能损坏（ERR_CACHE_READ_FAILURE 导致懒加载模块 Failed to fetch），
# 指纹变化会强制浏览器重新拉取；代价只是启动时一次预构建。
(cd web && exec node node_modules/vite/bin/vite.js --force --host 127.0.0.1 --port 3020 --strictPort) &
frontend_pid=$!
info "启动中：前端 http://localhost:3020/app/；API http://127.0.0.1:8797；代理 127.0.0.1:8798（Ctrl-C 退出）"

# 兼容 macOS 自带 Bash 3.2；任一服务退出就收掉另一服务。
while kill -0 "$backend_pid" 2>/dev/null && kill -0 "$frontend_pid" 2>/dev/null; do sleep 1; done
if ! kill -0 "$backend_pid" 2>/dev/null; then wait "$backend_pid"; else wait "$frontend_pid"; fi
die "开发服务已退出，请查看上方错误"
