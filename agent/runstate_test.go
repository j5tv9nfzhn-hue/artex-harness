package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

func testTools() map[string]actool.CoreTool {
	m := map[string]actool.CoreTool{}
	for _, t := range actool.DefaultTools() {
		m[t.Name()] = t
	}
	return m
}

// InterruptSafe is the server's gate for an explicit interrupt: it must say
// "unsafe" the moment a side-effecting tool runs, and go back to safe when the
// tool finishes. Killing a Bash/Write silently is the failure this prevents.
func TestInterruptSafeBlocksOnSideEffectingTools(t *testing.T) {
	c := NewChatAgent(nil, "m", t.TempDir(), nil, 0)
	tools := testTools()
	const sid = "conv-1"

	c.beginSessionRun(sid)
	if safe, unsafe := c.InterruptSafe(sid); !safe {
		t.Fatalf("idle session must be safe, unsafe=%v", unsafe)
	}

	c.noteToolActivity(sid, db.Activity{Kind: "tool_use", Tool: "Read", ToolUseID: "t1", Detail: fileInput(t, "a.txt")}, tools)
	if safe, unsafe := c.InterruptSafe(sid); !safe {
		t.Fatalf("a running Read is read-only and must stay interruptible, unsafe=%v", unsafe)
	}

	c.noteToolActivity(sid, db.Activity{Kind: "tool_use", Tool: "Bash", ToolUseID: "t2", Detail: `{"command":"nmap -sV x"}`}, tools)
	safe, unsafe := c.InterruptSafe(sid)
	if safe {
		t.Fatal("a running Bash must block an immediate interrupt")
	}
	if len(unsafe) != 1 || unsafe[0] != "Bash" {
		t.Fatalf("unsafe=%v want [Bash]", unsafe)
	}

	c.noteToolActivity(sid, db.Activity{Kind: "tool_result", Tool: "Bash", ToolUseID: "t2"}, tools)
	if safe, _ := c.InterruptSafe(sid); !safe {
		t.Fatal("after the Bash result the session is interruptible again")
	}

	// A new run must not inherit the previous turn's active set.
	c.noteToolActivity(sid, db.Activity{Kind: "tool_use", Tool: "Write", ToolUseID: "t3", Detail: fileInput(t, "b.txt")}, tools)
	c.beginSessionRun(sid)
	if safe, _ := c.InterruptSafe(sid); !safe {
		t.Fatal("beginSessionRun must clear stale active tools")
	}
}

// fileInput builds a tool_use Detail the way the model would send it. Hand-built
// JSON breaks on Windows paths (backslashes are escapes), so marshal instead.
func fileInput(t *testing.T, path string) string {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"file_path": path})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// The working set must pick up files from Read/Write/Edit, dedupe by move-to-end,
// and re-inject their CURRENT contents (not what was read) after a compaction.
func TestWorkingSetReinjectsRecentFilesAndTodos(t *testing.T) {
	root := t.TempDir()
	sess := filepath.Join(root, "sessions", "conv-7")
	if err := os.MkdirAll(filepath.Join(sess, "recon"), 0o755); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(sess, "recon", "surface.md")
	if err := os.WriteFile(note, []byte("target: example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(root, "secret.txt")
	if err := os.WriteFile(outside, []byte("do-not-leak"), 0o644); err != nil {
		t.Fatal(err)
	}

	c := NewChatAgent(nil, "m", root, nil, 0)
	tools := testTools()
	const sid = "conv-7"
	c.beginSessionRun(sid)
	SeedTodoList(sid, []TodoItem{{Content: "验证 SSRF", Status: "in_progress"}})

	c.noteToolActivity(sid, db.Activity{Kind: "tool_use", Tool: "Read", ToolUseID: "r1", Detail: fileInput(t, note)}, tools)
	c.noteToolActivity(sid, db.Activity{Kind: "tool_use", Tool: "Read", ToolUseID: "r2", Detail: fileInput(t, outside)}, tools)

	msgs := c.workingSetMessages(sid, sess)
	if len(msgs) != 1 {
		t.Fatalf("want one working-set message, got %d", len(msgs))
	}
	body := msgs[0].Text()
	if !strings.Contains(body, "recon/surface.md") || !strings.Contains(body, "example.com") {
		t.Fatalf("recent session file missing from working set:\n%s", body)
	}
	if !strings.Contains(body, "验证 SSRF") {
		t.Fatalf("todo plan missing from working set:\n%s", body)
	}
	if strings.Contains(body, "do-not-leak") {
		t.Fatal("a file outside the session workspace must never be re-injected")
	}

	// Same path read twice appears once (move-to-end dedupe).
	c.noteToolActivity(sid, db.Activity{Kind: "tool_use", Tool: "Read", ToolUseID: "r3", Detail: fileInput(t, note)}, tools)
	if n := strings.Count(c.workingSetMessages(sid, sess)[0].Text(), "recon/surface.md"); n != 1 {
		t.Fatalf("path appears %d times, want 1", n)
	}
}

// An empty session must not pay for an empty working-set note.
func TestWorkingSetEmptyIsNil(t *testing.T) {
	c := NewChatAgent(nil, "m", t.TempDir(), nil, 0)
	if msgs := c.workingSetMessages("conv-none", t.TempDir()); msgs != nil {
		t.Fatalf("empty session must produce no message, got %q", msgs[0].Text())
	}
}

// A failing IsReadOnly must fail closed: unknown tool → not interrupt-safe.
func TestInterruptSafeUnknownToolFailsClosed(t *testing.T) {
	c := NewChatAgent(nil, "m", t.TempDir(), nil, 0)
	const sid = "conv-9"
	c.beginSessionRun(sid)
	c.noteToolActivity(sid, db.Activity{Kind: "tool_use", Tool: "mcp__unknown__tool", ToolUseID: "x1", Detail: `{}`}, testTools())
	if safe, _ := c.InterruptSafe(sid); safe {
		t.Fatal("an unknown tool must not be treated as cancel-safe")
	}
}
