package server

// Conversation workspace API: the conversation is the task, so the workbench,
// search and context meter attach to the conversation's own session directory
// (<data>/sessions/conv-<id>) instead of a task store.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

const convFileLimit = 2000

func (s *Server) conversationWorkspace(id int64) string {
	return filepath.Join(s.m.dir, "sessions", "conv-"+strconv.FormatInt(id, 10))
}

// conversationForPath resolves the conversation and renders the workspace root.
func (s *Server) conversationForPath(w http.ResponseWriter, r *http.Request) (*db.Conversation, string, bool) {
	id, ok := pathInt(r, "id")
	if !ok {
		writeErr(w, http.StatusBadRequest, "bad conversation id")
		return nil, "", false
	}
	c, err := s.m.pg.GetConversation(id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return nil, "", false
	}
	if c == nil {
		writeErr(w, http.StatusNotFound, "conversation not found")
		return nil, "", false
	}
	root := s.conversationWorkspace(id)
	if err := os.MkdirAll(root, 0o755); err != nil {
		writeErr(w, http.StatusInternalServerError, "工作区不可用: "+err.Error())
		return nil, "", false
	}
	return c, root, true
}

type convFileNode struct {
	Path   string `json:"path"`
	Dir    bool   `json:"dir"`
	Size   int64  `json:"size,omitempty"`
	Change string `json:"change,omitempty"`
}

func (s *Server) conversationFiles(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	files := make([]convFileNode, 0, 64)
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || len(files) >= convFileLimit {
			return nil
		}
		if d.IsDir() {
			if path == root {
				return nil
			}
			if d.Name() == ".git" || d.Name() == "node_modules" {
				return filepath.SkipDir
			}
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return nil
		}
		n := convFileNode{Path: filepath.ToSlash(rel), Dir: d.IsDir()}
		if !d.IsDir() {
			if info, ierr := d.Info(); ierr == nil {
				n.Size = info.Size()
			}
		}
		files = append(files, n)
		return nil
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"files": files, "baseline": false,
		"note": "对话使用自己的会话目录；没有任务基线，因此不标变更。",
	})
}

func (s *Server) conversationFileRead(w http.ResponseWriter, r *http.Request) {
	_, root, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	rel := strings.TrimSpace(r.URL.Query().Get("path"))
	if rel == "" {
		writeErr(w, http.StatusBadRequest, "path is required")
		return
	}
	abs, ok := safeJoin(root, rel)
	if !ok {
		writeErr(w, http.StatusBadRequest, "非法路径")
		return
	}
	fi, err := os.Stat(abs)
	if err != nil {
		writeErr(w, http.StatusNotFound, "文件不存在")
		return
	}
	if fi.IsDir() {
		writeErr(w, http.StatusBadRequest, "是目录，不能作为文件读取")
		return
	}
	if fi.Size() > maxDiffFileBytes {
		writeJSON(w, http.StatusOK, map[string]any{"path": rel, "size": fi.Size(), "too_large": true, "note": "超过 1 MiB，控制台不内联预览。"})
		return
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	if bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
		writeJSON(w, http.StatusOK, map[string]any{"path": rel, "size": fi.Size(), "binary": true, "note": "二进制文件，控制台不内联预览。"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": rel, "size": fi.Size(), "content": string(data)})
}

func (s *Server) conversationExec(w http.ResponseWriter, r *http.Request) {
	c, root, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	var req struct {
		Command string `json:"command"`
		Inject  bool   `json:"inject"`
		Timeout int    `json:"timeout_seconds"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad json: "+err.Error())
		return
	}
	cmdline := strings.TrimSpace(req.Command)
	if cmdline == "" {
		writeErr(w, http.StatusBadRequest, "命令不能为空")
		return
	}
	if len([]rune(cmdline)) > maxExecCommandRunes {
		writeErr(w, http.StatusBadRequest, "命令过长")
		return
	}
	timeout := defaultExecTimeout
	if req.Timeout > 0 && req.Timeout <= 300 {
		timeout = time.Duration(req.Timeout) * time.Second
	}
	pg := s.m.pg
	_, _ = pg.AppendConvActivity(c.ID, db.Activity{Worker: "human", Kind: "tool_use", Tool: "Bash", Summary: "人工执行: " + firstLine(cmdline, 200)})
	start := time.Now()
	out, exitCode, err := runShellCommand(r.Context(), root, cmdline, timeout)
	dur := time.Since(start)
	summary := truncateSummary(strings.TrimSpace(out), 400)
	if summary == "" {
		summary = "(无输出)"
	}
	_, _ = pg.AppendConvActivity(c.ID, db.Activity{Worker: "human", Kind: "tool_result", Tool: "Bash",
		Summary: summary, Detail: string(out), IsError: err != nil || exitCode != 0})
	injected := false
	if req.Inject && err == nil && exitCode == 0 {
		msg := fmt.Sprintf("人工执行（接管一步）\n$ %s\n用时 %s\n输出：\n%s", cmdline, dur.Round(time.Millisecond), clip4LLM(string(out)))
		if s.reserveConversation(c.ID) {
			src := convTurnSource{Origin: "human", Reason: "terminal_injection", ReviewText: msg}
			activityID, appendErr := pg.AppendConvActivity(c.ID, db.Activity{Worker: c.AgentKey, Kind: "user", Summary: firstLine(msg, 200), Detail: msg, Metadata: src.metadata()})
			if appendErr != nil {
				log.Printf("[conv %d] 记录终端回注失败: %v", c.ID, appendErr)
			}
			src.SourceActivityIDs = []int64{activityID}
			_ = pg.TouchConversation(c.ID)
			s.runConversation(c, msg, s.convBusyKey(c.ID), src)
			injected = true
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"command": cmdline, "output": string(out), "exit_code": exitCode,
		"duration_ms": dur.Milliseconds(), "injected": injected, "is_error": err != nil || exitCode != 0,
	})
}

func (s *Server) conversationSearch(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		writeJSON(w, http.StatusOK, map[string]any{"results": []any{}})
		return
	}
	limit := atoiDefault(r.URL.Query().Get("limit"), 50)
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	hits, err := s.m.pg.SearchConvActivities(c.ID, q, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": hits})
}

// conversationBudget reports measured context use and output rate. Token counts
// come from real usage rows; the window is the effective profile's configured
// context size (the same one compaction uses).
func (s *Server) conversationBudget(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	// Resolve the window exactly like the runner does: explicit pin/agent binding
	// first, then the globally active profile. Using the bare default here made a
	// 1M/non-200K profile still report 200K.
	window := 0
	if eff := s.effectiveProfileForAgent(c.AgentKey, c.LLMProfileID); eff != nil {
		if cfg, ok := s.loadProfileConfig(*eff); ok {
			window = cfg.CompactionWindow()
		}
	}
	if window <= 0 {
		// Fall through to the globally active profile exactly like the runner
		// (resolveChatAgent): an unloadable pin must not silently shrink the
		// meter to the 200K default underneath a 1M model.
		if active, err := s.m.pg.ActiveProfile(); err == nil && active != nil {
			if cfg, ok := s.loadProfileConfig(active.ID); ok {
				window = cfg.CompactionWindow()
			}
		}
	}
	if window <= 0 {
		window = agent.Config{}.CompactionWindow()
	}
	u, has, err := s.m.pg.LatestConvUsage(c.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	// Usage counters are cumulative for a run: report the latest model turn,
	// not the run total, or a long turn reads as an overflowing context.
	input, output := u.InputTokens, u.OutputTokens
	if u.PrevSameRun && u.InputTokens >= u.PrevInput {
		input = u.InputTokens - u.PrevInput
	}
	if u.PrevSameRun && u.OutputTokens >= u.PrevOutput {
		output = u.OutputTokens - u.PrevOutput
	}
	pct := 0.0
	tps := 0.0
	if has && window > 0 {
		pct = float64(input) / float64(window) * 100
		if pct > 100 {
			pct = 100
		}
		// Gap sample: pct/input describe the previous run's last turn (last
		// known context size) — never present its stale delta rate as live.
		if !u.Gap && u.PrevAt.Valid && u.OutputTokens >= u.PrevOutput {
			if secs := u.LastAt.Sub(u.PrevAt.Time).Seconds(); secs > 0.2 {
				tps = float64(u.OutputTokens-u.PrevOutput) / secs
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window": window, "last_input": input, "last_output": output,
		"pct": pct, "tps": tps, "measured": has, "gap": u.Gap,
	})
}

// gitBashPick opens the native Windows file dialog on the server's desktop and
// returns the chosen executable. The request blocks while the dialog is open.
func (s *Server) gitBashPick(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "windows" {
		writeErr(w, http.StatusBadRequest, "仅 Windows 支持弹出资源管理器")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	// No owner form: an unshown owner can yield a zero window handle in a hidden
	// console and ShowDialog then never appears.
	const script = `Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.OpenFileDialog
$d.Title = '选择 shell 执行器'
$d.Filter = '可执行文件 (*.exe)|*.exe|所有文件 (*.*)|*.*'
$d.CheckFileExists = $true
$d.RestoreDirectory = $true
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.FileName) }`
	out, err := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-STA", "-Command", script).Output()
	if ctx.Err() == context.DeadlineExceeded {
		writeErr(w, http.StatusGatewayTimeout, "等待选择超时")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法打开文件选择框: "+err.Error())
		return
	}
	path := strings.TrimSpace(string(out))
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "cancelled": path == ""})
}
