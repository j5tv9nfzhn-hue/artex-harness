# syntax=docker/dockerfile:1
#
# 运行镜像（不在镜像里编译）：只装常用工具，放入**预编译好的 Linux 单二进制**。
# install.sh/update.sh 在宿主机用 Go（以 go.mod 为准）与 Node 20.19+/22.12+
# 构建控制台，再交叉编译 Linux 二进制；镜像里不安装 Go/Vite 构建工具链。
# 默认入口：bash install.sh docker（后续更新：bash update.sh docker）。
# 手动构建示例（Linux amd64；arm64 请同时替换两个目标架构）：
#   bash build.sh --target linux/amd64
#   docker build --platform linux/amd64 -t artex-harness:latest .
# TARGETARCH 由 BuildKit 按 --platform 自动提供，必须与宿主机预编译产物匹配。
FROM python:3.12-slim-bookworm
ARG TARGETARCH
# 常用工具：ripgrep / curl / vim，加一批 recon 常备件（按需增删）。
# Node 从 NodeSource 装 20.x：bookworm 自带的 apt nodejs 是 18，Playwright 要求 >=20。
RUN apt-get update && apt-get install -y --no-install-recommends \
      ca-certificates ripgrep curl wget vim git jq unzip \
      dnsutils iputils-ping netcat-openbsd inetutils-telnet whois nmap \
    && curl -fsSL https://deb.nodesource.com/setup_20.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*
# 预装 Playwright MCP 与 CLI（全局），运行时不再 npx 联网下载。
# @playwright/mcp：browser MCP 直接 `npx @playwright/mcp`（已全局装好，无需 -y/@latest）。
# @playwright/cli：提供 playwright-cli，装完顺带 --help 验证可执行。
# 再装 playwright（提供浏览器管理），装完用 --with-deps 预置 chromium 及其系统依赖，
# 这样容器内 MCP/CLI 首次启动即可用，不再联网下载浏览器。
RUN npm install -g @playwright/mcp@latest @playwright/cli@latest playwright@latest \
    && playwright-cli --help \
    && playwright install --with-deps chromium \
    && rm -rf /var/lib/apt/lists/*
WORKDIR /app
# 预编译好的对应架构二进制（build.sh 的输出布局：dist/artex-harness-linux-<arch>/artex-harness）
COPY dist/artex-harness-linux-${TARGETARCH}/artex-harness /app/artex-harness
# 守护启动脚本：进程退出后按退出码决定是否重新拉起，页面一键更新靠它完成换装。
# 它同时负责把 SIGTERM 转发给 artex —— docker stop 只把信号发给 PID 1，
# 不转发的话 artex 收不到、做不了优雅关闭，10 秒后被 SIGKILL 硬杀。
COPY start.sh /app/start.sh
# Windows checkout 可能把脚本转为 CRLF，容器入口必须保持 LF。
RUN sed -i 's/\r$//' /app/start.sh && chmod +x /app/artex-harness /app/start.sh
COPY skills/ /app/skills/
# data-harness/ 持久化点
VOLUME ["/app/data-harness"]
EXPOSE 8797 8798
ENTRYPOINT ["/app/start.sh"]
CMD ["-addr", ":8797", "-proxy", ":8798"]
