package server

// HARNESS readiness probe (GET /api/harness/ready): why is nothing running?
// Global checks only (pg / llm / skills / browser MCP) — the task runtime it
// used to describe was removed in ADR-0007; conversations are the only
// execution surface left.

import (
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func (s *Server) harnessReady(w http.ResponseWriter, _ *http.Request) {
	type block struct {
		OK      bool   `json:"ok"`
		Detail  string `json:"detail,omitempty"`
		Hint    string `json:"hint,omitempty"`
		Count   int    `json:"count,omitempty"`
		Enabled bool   `json:"enabled,omitempty"`
	}
	out := map[string]any{}
	ready := true

	// database
	dbOK := false
	if s.m != nil && s.m.pg != nil {
		var one int
		dbOK = s.m.pg.QueryRow(`SELECT 1`).Scan(&one) == nil
	}
	out["pg"] = block{OK: dbOK, Detail: map[bool]string{true: "connected", false: "unreachable"}[dbOK]}
	if !dbOK {
		ready = false
	}

	// model endpoint(s)
	llm := block{}
	if dbOK {
		var total, active int
		_ = s.m.pg.QueryRow(`SELECT count(*) FROM llm_profiles`).Scan(&total)
		_ = s.m.pg.QueryRow(`SELECT count(*) FROM llm_profiles WHERE is_default`).Scan(&active)
		llm.Count = total
		llm.OK = s.llmOn
		if !llm.OK {
			llm.Hint = "在「系统 → LLM 配置」里添加一个端点并激活（或设置环境变量后重启）"
			ready = false
		}
		llm.Detail = strings.TrimSpace(strings.Join([]string{
			"profiles=" + strconv.Itoa(total),
			"active=" + strconv.Itoa(active),
			"engine=" + map[bool]string{true: "ready", false: "idle"}[s.llmOn],
		}, " "))
	}
	out["llm"] = llm

	// skills (on disk)
	sk := block{}
	if s.skillDir != "" {
		if ents, err := os.ReadDir(s.skillDir); err == nil {
			n := 0
			for _, e := range ents {
				if e.IsDir() {
					n++
				}
			}
			sk = block{OK: true, Count: n, Detail: s.skillDir + " · " + strconv.Itoa(n) + " 个技能"}
		} else {
			sk = block{OK: false, Detail: err.Error(), Hint: "技能目录不可读；不配也能跑，只是少一层领域知识"}
		}
	} else {
		sk = block{OK: false, Detail: "未配置技能目录"}
	}
	out["skills"] = sk

	// browser automation
	br := block{}
	if dbOK {
		var enabled bool
		var tools int
		_ = s.m.pg.QueryRow(`SELECT COALESCE(enabled,false) FROM mcp_servers WHERE name='browser'`).Scan(&enabled)
		// mcp_tools_cache keys on server_id (bigint), not on a "server" name column —
		// that column does not exist. The old query errored and the error was
		// discarded, so this block always reported 0 cached tools and the readiness
		// page told the operator "browser MCP 尚未连通" while the tools were in fact
		// cached and usable (same defect class as harness_browser.go, fixed there).
		if err := s.m.pg.QueryRow(`SELECT count(*) FROM mcp_tools_cache c JOIN mcp_servers s ON s.id = c.server_id WHERE s.name = 'browser'`).Scan(&tools); err != nil {
			log.Printf("[harness/ready] 统计 browser 工具缓存失败: %v", err)
		}
		br = block{OK: enabled && tools > 0, Enabled: enabled, Count: tools}
		switch {
		case !enabled:
			br.Detail = "browser MCP 已配置但未启用"
			br.Hint = "在「系统 → MCP」启用 browser（Playwright），或在设置里开启浏览器自动化"
		case tools == 0:
			br.Detail = "browser MCP 已启用但尚未连通（工具列表为空）"
			br.Hint = "确认 npx @playwright/mcp 可用；首次连接需要下载浏览器"
		default:
			br.Detail = "connected · " + strconv.Itoa(tools) + " 个工具"
		}
	}
	out["browser_mcp"] = br

	out["ready"] = ready
	out["runtime"] = "harness"
	// harness_default 已随任务侧运行时移除（ADR-0007）：不再上报。
	if !ready {
		out["hint"] = "引擎未就绪：先解决上面 ok=false 的项"
	}
	out["workspace"] = strings.TrimSpace(filepath.Join(s.m.dir, "sessions"))
	writeJSON(w, http.StatusOK, out)
}
