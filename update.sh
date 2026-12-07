#!/usr/bin/env bash
# 更新当前工作副本：与首次安装共用构建逻辑，不从公网拉取 ARTEX 镜像。
set -euo pipefail
cd "$(cd "$(dirname "$0")" && pwd)"
source ./install.sh

update_docker(){
  require_build_tools
  ensure_docker
  [ -f .env ] || die "未找到 .env，请先运行 bash install.sh docker"
  validate_docker_env
  # 先完成前端、Linux 二进制与本地镜像，成功后才替换应用容器。
  build_docker
  start_docker
}

update_local(){
  require_build_tools
  check_local_stopped
  if [ -z "${HARNESS_PG_DSN:-}" ] && [ ! -f "${HARNESS_CONFIG:-artex-harness.json}" ]; then
    die "未找到数据库配置，请先运行 bash install.sh local；旧 config.json 请按 README 迁移"
  fi
  build_local
  start_local
}

info "从当前工作副本更新；Git clone 请先 git pull --ff-only，源码压缩包请先替换源码"
echo "  1) Docker：重建本地镜像并等待服务健康"
echo "  2) 本地：重建二进制并进入 start.sh/start.bat 守护启动"
case "${1:-$(ask '选择' 1)}" in
  1|docker) update_docker ;;
  2|local) update_local ;;
  *) die "用法：bash update.sh [docker|local]" ;;
esac
