package agent

// Per-session live run state for the operator's mid-turn controls.
//
// Two facts are tracked while a turn runs, keyed by the conversation session:
//
//   - activeTools: the tool calls currently executing and whether each is
//     read-only. An explicit "interrupt" must only cancel the turn when every
//     running tool is read-only; otherwise the server degrades it to a boundary
//     steer so a side-effecting tool (Bash / Write / Edit / Agent / MCP) is
//     never killed silently. This is the same rule Claude Code uses
//     (interruptBehavior: 'cancel' only for explicitly cancel-safe tools).
//   - recentFiles: absolute paths touched by Read/Write/Edit/MultiEdit, bounded
//     and move-to-end deduped. After a real compaction the host re-injects
//     their current contents (see workingset.go), because a prose summary
//     cannot preserve the exact source the model was working from.
//
// One ChatAgent serves many conversations, so everything is per-session. The
// state is in-memory and intentionally cleared with the run: it is a control
// surface, not durable history.

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/Autumn-27/artex/db"
	actool "github.com/j5tv9nfzhn-hue/norma/tool"
)

type activeTool struct {
	name       string
	cancelSafe bool
}

type convRunState struct {
	activeTools map[string]activeTool // tool_use id -> running call
	recentFiles []string              // absolute paths, most recent last
}

// maxRecentFiles bounds the working-set ledger; the reinjection caps further.
const maxRecentFiles = 20

// workingSetTools are the tools whose file_path argument feeds the post-compact
// working set. Bash is deliberately excluded: its arguments are not files.
var workingSetTools = map[string]bool{
	"Read": true, "Write": true, "Edit": true, "MultiEdit": true,
}

func (c *ChatAgent) runStateFor(sessionID string) *convRunState {
	if c.runState == nil {
		c.runState = map[string]*convRunState{}
	}
	st := c.runState[sessionID]
	if st == nil {
		st = &convRunState{activeTools: map[string]activeTool{}}
		c.runState[sessionID] = st
	}
	return st
}

func (c *ChatAgent) beginSessionRun(sessionID string) {
	c.runStateMu.Lock()
	defer c.runStateMu.Unlock()
	c.runStateFor(sessionID).activeTools = map[string]activeTool{}
}

func (c *ChatAgent) endSessionRun(sessionID string) {
	c.beginSessionRun(sessionID)
}

// noteToolActivity updates the live active-tool set and recent-file ledger. It
// is called for every captured activity before it is emitted; only tool_use /
// tool_result change anything.
func (c *ChatAgent) noteToolActivity(sessionID string, a db.Activity, tools map[string]actool.CoreTool) {
	if sessionID == "" || a.ToolUseID == "" {
		return
	}
	c.runStateMu.Lock()
	defer c.runStateMu.Unlock()
	st := c.runStateFor(sessionID)
	switch a.Kind {
	case "tool_use":
		safe := false
		if t := tools[a.Tool]; t != nil {
			safe = toolReadOnlySafe(t, json.RawMessage(a.Detail))
		}
		st.activeTools[a.ToolUseID] = activeTool{name: a.Tool, cancelSafe: safe}
		if workingSetTools[a.Tool] {
			if p := filePathFromInput(a.Detail); p != "" {
				st.noteFile(p)
			}
		}
	case "tool_result":
		delete(st.activeTools, a.ToolUseID)
	}
}

func (st *convRunState) noteFile(path string) {
	kept := st.recentFiles[:0]
	for _, p := range st.recentFiles {
		if p != path {
			kept = append(kept, p)
		}
	}
	kept = append(kept, path)
	if len(kept) > maxRecentFiles {
		kept = kept[len(kept)-maxRecentFiles:]
	}
	st.recentFiles = kept
}

func filePathFromInput(detail string) string {
	var in struct {
		FilePath string `json:"file_path"`
	}
	if json.Unmarshal([]byte(detail), &in) != nil {
		return ""
	}
	return strings.TrimSpace(in.FilePath)
}

// toolReadOnlySafe treats a tool as cancel-safe only when its own declaration
// says it is read-only. A panicking classifier is fail-closed (not safe).
func toolReadOnlySafe(t actool.CoreTool, in json.RawMessage) (safe bool) {
	defer func() {
		if recover() != nil {
			safe = false
		}
	}()
	return t.IsReadOnly(in)
}

// InterruptSafe reports whether every currently executing tool can be cancelled
// without side effects. The returned names are the non-safe running tools, for
// the operator-facing downgrade reason.
func (c *ChatAgent) InterruptSafe(sessionID string) (bool, []string) {
	c.runStateMu.Lock()
	defer c.runStateMu.Unlock()
	st := c.runState[sessionID]
	if st == nil || len(st.activeTools) == 0 {
		return true, nil
	}
	var unsafe []string
	for _, t := range st.activeTools {
		if !t.cancelSafe {
			unsafe = append(unsafe, t.name)
		}
	}
	sort.Strings(unsafe)
	return len(unsafe) == 0, unsafe
}

func (c *ChatAgent) recentFilePaths(sessionID string) []string {
	c.runStateMu.Lock()
	defer c.runStateMu.Unlock()
	if st := c.runState[sessionID]; st != nil {
		return append([]string(nil), st.recentFiles...)
	}
	return nil
}
