package agent

// Post-compaction working-set reinjection.
//
// The summary prompt preserves decisions and facts, but not the verbatim
// contents of files the model is actively using. On a long pentest turn a
// compaction can therefore forget the recon report it just read and re-discover
// the same ground. After every REAL compaction the host appends one bounded
// user message with:
//   - the current TodoWrite plan (the model's own working plan), and
//   - the current contents of up to 5 recently read/written session files.
//
// Everything is capped (5 files / 6KB each / 24KB total) and restricted to the
// conversation's session directory; nothing outside it is ever echoed.

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/j5tv9nfzhn-hue/norma/llm"
)

const (
	workingSetFiles    = 5
	workingSetFileSize = 6 << 10
	workingSetTotal    = 24 << 10
)

// workingSetMessages is installed as compaction.Config.PostCompact. sessionDir
// is <data>/sessions/<sessionID>, the same directory the agent's tools write to.
func (c *ChatAgent) workingSetMessages(sessionID, sessionDir string) []llm.Message {
	if sessionID == "" || sessionDir == "" {
		return nil
	}
	todos := TodoListForSession(sessionID)
	var b strings.Builder
	b.WriteString("【压缩后工作集（主机自动回填）】\n")
	b.WriteString("较早的对话已被摘要。下面是当前计划与最近读写过的文件原文；继续工作时以 Read/Bash 读取到的最新内容为准。\n")

	if len(todos) > 0 {
		b.WriteString("\n当前待办计划：\n")
		for _, t := range todos {
			fmt.Fprintf(&b, "- [%s] %s\n", t.Status, t.Content)
		}
	}

	paths := c.recentFilePaths(sessionID)
	seen := map[string]bool{}
	total := 0
	var files strings.Builder
	for i := len(paths) - 1; i >= 0 && len(seen) < workingSetFiles; i-- {
		rel, abs, ok := sessionRelativePath(sessionDir, paths[i])
		if !ok || seen[rel] {
			continue
		}
		info, err := os.Stat(abs)
		if err != nil || info.IsDir() || info.Size() == 0 {
			continue
		}
		data, truncated := readBounded(abs, workingSetFileSize)
		if len(data) == 0 || !utf8.Valid(data) {
			continue
		}
		if total+len(data) > workingSetTotal {
			break
		}
		total += len(data)
		seen[rel] = true
		fmt.Fprintf(&files, "\n=== file: %s ===\n%s", rel, data)
		if truncated {
			files.WriteString("\n…（已截断；完整内容用 Read 重新读取）")
		}
		if !strings.HasSuffix(string(data), "\n") {
			files.WriteString("\n")
		}
	}
	if files.Len() > 0 {
		b.WriteString("\n最近读写的文件（原文快照）：\n")
		b.WriteString(files.String())
	}

	// Nothing worth re-injecting: do not pay the token cost of an empty note.
	if files.Len() == 0 && len(todos) == 0 {
		return nil
	}
	return []llm.Message{llm.UserText(strings.TrimSpace(b.String()))}
}

// readBounded reads at most limit bytes from path; the second return reports
// whether the file was longer than the limit (so the note can be truncated
// without reading a huge file into memory).
func readBounded(path string, limit int) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	buf := make([]byte, limit+1)
	n, _ := io.ReadFull(f, buf)
	truncated := n > limit
	if truncated {
		n = limit
	}
	return buf[:n], truncated
}

// sessionRelativePath resolves p (absolute or relative to root) and rejects
// anything that escapes the session workspace. Returns the slash-normalized
// relative path (for display) and the absolute path (for reading).
func sessionRelativePath(root, p string) (rel, abs string, ok bool) {
	abs = p
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	abs = filepath.Clean(abs)
	rel, err := filepath.Rel(filepath.Clean(root), abs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", "", false
	}
	return filepath.ToSlash(rel), abs, true
}
