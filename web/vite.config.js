import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// 轻量前端：只依赖 React + Vite，构建产物交给 Go 侧 go:embed 托管。
// 数据来自 /api/conversations（轮询 since 游标）与 /api/* 管理接口。
export default defineConfig({
  plugins: [react()],
  base: "/app/",
  build: { outDir: "../server/console-app", emptyOutDir: true },
  server: {
    port: 3020,
    proxy: { "/api": "http://127.0.0.1:8797" },
    // 开发服务常被强杀（Ctrl-C 之外还有脚本/任务终止），Chrome 的磁盘缓存条目
    // 会偶发损坏并报 ERR_CACHE_READ_FAILURE，随后懒加载模块 Failed to fetch、
    // 整个 tab 被 ErrorBoundary 接住。no-store 让浏览器每次都拿服务器的新内容，
    // 不读本地缓存体；dev 只有本机、开销可忽略。生产走 go:embed 不受影响。
    headers: { "Cache-Control": "no-store" },
  },
});
