package server

// 轻量控制台（web/ 构建产物）的托管入口。
//
// 产物用 go:embed 打进二进制，部署仍然是一个文件，不需要 node/bun。
// 上游的两套前端（/console/、/legacy/）已下线，旧书签由 server.Handler 302 到 /app/。
import (
	"embed"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed all:console-app
var consoleAppFS embed.FS

// consoleAppHandler serves the built SPA under /app/.
//
// 前端是 SPA：任何非静态资源路径都回落到 index.html，刷新子路由才不会 404。
func (s *Server) consoleAppHandler() http.Handler {
	root, err := fs.Sub(consoleAppFS, "console-app")
	if err != nil {
		panic(err)
	}
	fileServer := http.FileServer(http.FS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/app")
		if p == "" || p == "/" {
			p = "/"
		}
		if strings.Contains(p, "..") {
			http.NotFound(w, r)
			return
		}
		// 浏览器即使页面没有 <link rel="icon"> 也会自行请求 /favicon.ico（页面在
		// /app/ 时是 /app/favicon.ico），根路径的 /favicon.ico 也由本 handler 接住。
		// 控制台只有 artex-mark.png，没有 .ico；直接回这张图，避免每次打开页面都
		// 在 devtools 里留下一条 404。
		if p == "/favicon.ico" {
			b, err := fs.ReadFile(root, "artex-mark.png")
			if err != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			_, _ = w.Write(b)
			return
		}
		// 入口 HTML 绝不能被缓存：它指向带哈希的资源名，一旦被缓存住，
		// 升级后就永远加载旧的 JS（实测：改了设置页结构，服务端已是新版，
		// 浏览器仍渲染旧 tab）。带哈希的静态资源反之要长缓存。
		if p == "/" || !strings.Contains(p, ".") {
			w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
			w.Header().Set("Pragma", "no-cache")
			w.Header().Set("Expires", "0")
			b, rerr := fs.ReadFile(root, "index.html")
			if rerr != nil {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write(b)
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		r2 := r.Clone(r.Context())
		r2.URL.Path = p
		fileServer.ServeHTTP(w, r2)
	})
}
