// Command artex-harness runs the artex-harness backend: a PostgreSQL-backed
// agent engine, the HTTP API, and the embedded React console.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/config"
	"github.com/Autumn-27/artex/selfupdate"
	"github.com/Autumn-27/artex/server"
)

// version is the build version, injected at release time via
// -ldflags "-X main.version=<tag>". Defaults to "dev" for local builds.
var version = "dev"

const banner = `
artex-harness
`

// printBanner writes the startup banner + version/runtime info to stdout.
func printBanner(addr string) {
	fmt.Print(banner)
	fmt.Println("  AI 自主渗透测试系统")
	fmt.Printf("  版本 %s  ·  %s/%s  ·  %s  ·  监听 %s\n\n",
		version, runtime.GOOS, runtime.GOARCH, runtime.Version(), addr)
}

// main only maps run's result onto the process exit code. The exit code is part
// of the update protocol — the supervising start script reads it to decide
// whether to relaunch us (see selfupdate.ExitRestart) — so the body has to live
// in a function that can *return* rather than os.Exit past its own defers.
func main() {
	os.Exit(run())
}

func run() int {
	var (
		addr        = flag.String("addr", ":8797", "HTTP listen address")
		dataDir     = flag.String("data", filepath.Join(config.BaseDir(), "data-harness"), "data directory (default: data-harness/ next to the executable)")
		proxy       = flag.String("proxy", "127.0.0.1:8798", "traffic recording proxy address (empty to disable)")
		openBrowser = flag.Bool("open-browser", true, "open the web console in the default browser after startup (skipped without a graphical session)")
	)
	flag.Parse()

	// hand the build version to the server package so GET /api/health can report it
	// to the frontend top bar.
	server.BuildVersion = version

	printBanner(*addr)

	// capture backend logs into the in-memory sink (still to stderr) so the /logs
	// page can show a live log stream. Do this first, to catch startup logs too.
	server.StartLogCapture()

	// Self-update bootstrap: swap in a staged binary, or count a post-swap boot
	// attempt and roll back if the new build keeps dying. Must run before we open
	// the stores or bind a port — this may end with "exit and let the start script
	// relaunch me", and there is no point paying for either first.
	action, upState := selfupdate.Bootstrap()
	server.SetBootUpdateState(upState)
	if action == selfupdate.Restart {
		return selfupdate.ExitRestart
	}

	// surface which config file the binary reads (absolute, so `go run`'s relative
	// "artex-harness.json" — resolved against the CWD — is unambiguous).
	cfgPath := config.Path()
	if abs, e := filepath.Abs(cfgPath); e == nil {
		cfgPath = abs
	}
	if _, e := os.Stat(cfgPath); e == nil {
		log.Printf("[config] 配置文件: %s", cfgPath)
	} else {
		log.Printf("[config] 配置文件: %s (不存在 — 将仅尝试环境变量 HARNESS_PG_DSN)", cfgPath)
	}
	// Fail fast on a broken config file. Continuing with an empty Config made the
	// symptom "database not configured", hiding the actual JSON syntax error.
	if _, err := config.LoadStrict(); err != nil {
		log.Fatalf("[config] 配置不可用: %v", err)
	}

	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	// 取消要由我们自己决定时机：收到信号后先给在跑的轮次一个收尾窗口，再 cancel。
	// 直接 cancel 会把说到一半的回复连同它的活动写一起打断（日志里就是
	// "sql: database is closed"，用户看到的就是"说了几个字就停了"）。
	ctx, shutdown := context.WithCancelCause(context.Background())
	defer shutdown(agent.AbortShutdown)

	mgr, err := server.NewManager(*dataDir, *proxy)
	if err != nil {
		log.Fatalf("open stores: %v", err)
	}
	defer mgr.Close()

	// Surviving this long means a freshly swapped-in build actually works, so drop
	// the upgrade marker and stop counting attempts. Until it fires, every boot
	// increments the count and a build that keeps dying gets rolled back.
	settle := time.AfterFunc(selfupdate.SettleDelay, selfupdate.Settle)
	defer settle.Stop()

	skillDir := config.SkillDir()
	if abs, err := filepath.Abs(skillDir); err == nil {
		skillDir = abs
	}
	log.Printf("[config] skill 目录: %s", skillDir)
	srv := server.New(ctx, mgr, skillDir, *dataDir, config.BaseDir())
	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("artex-harness %s backend listening on %s (data=%s, workers=%d)", version, *addr, *dataDir, mgr.Workers())
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("serve: %v", err)
		}
	}()

	// 控制台就绪后在默认浏览器里打开它（有图形会话时；无头/容器里静默跳过）。
	maybeOpenBrowser(*addr, *openBrowser)

	// Two ways out: a signal (normal stop → exit 0, the start script stops looping)
	// or a staged update / rollback (→ exit 75, the script relaunches us and the
	// bootstrap above installs the new build).
	code := 0
	select {
	case <-sigCtx.Done():
		// 收尾：等待 task 轮次、conversation 轮次和委派全部结束（有上限），再取消。
		// 窗口内完成的轮次会把正文和活动写都落库，重启不再截断任何一句话。
		if !srv.DrainAgents(drainTimeout()) {
			log.Println("[shutdown] 收尾窗口已到，仍在运行的轮次将被取消")
		}
	case <-server.RestartRequested():
		code = selfupdate.ExitRestart
		srv.DrainAgents(drainTimeout())
	}
	// Server-derived contexts cover task/conversation turns; detached delegations
	// need their own cancel path or they can outlive the process's graceful stop.
	shutdown(agent.AbortShutdown)
	if n := server.CancelAllDelegations(); n > 0 {
		log.Printf("[shutdown] 已取消 %d 个仍在运行的委派", n)
	}

	log.Println("shutting down...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	return code
}

// drainTimeout is how long shutdown waits for in-flight agent turns.
// HARNESS_SHUTDOWN_DRAIN (seconds) overrides; 0 disables waiting entirely.
func drainTimeout() time.Duration {
	if v := strings.TrimSpace(os.Getenv("HARNESS_SHUTDOWN_DRAIN")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 {
			return time.Duration(n) * time.Second
		}
	}
	return 30 * time.Second
}

// shutdownContext deliberately does not derive from signalCtx. If it did, the
// parent's plain context.Canceled could win the race before AbortShutdown was
// attached to the child, losing the diagnostic cause in every running Agent.
func shutdownContext(signalCtx context.Context) (context.Context, context.CancelCauseFunc) {
	ctx, shutdown := context.WithCancelCause(context.Background())
	go func() {
		select {
		case <-signalCtx.Done():
			shutdown(agent.AbortShutdown)
		case <-ctx.Done():
		}
	}()
	return ctx, shutdown
}
