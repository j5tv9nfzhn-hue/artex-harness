// Modified for the independent artex-harness Norma core (2026-12-12).
// Original Norma portions: Apache-2.0; derived distribution: AGPL-3.0. See NOTICE.

package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/permission"
	"github.com/j5tv9nfzhn-hue/norma/tool"
)

// A pending background-task completion is drained into the conversation and the
// loop takes one extra turn so the model can react to it.
func TestTaskNotificationInjected(t *testing.T) {
	mgr, err := tool.NewManager("harness-notify-test")
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer mgr.Cleanup()

	task, err := mgr.Spawn(tool.SpawnSpec{Command: "echo hi"})
	if err != nil {
		t.Fatalf("Spawn: %v", err)
	}
	mgr.Background(task.ID)

	// Wait until the task finishes and its notification is queued.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if info, ok := mgr.Get(task.ID); ok && info.Status.Terminal() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("task did not finish")
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Model: first turn produces no tools (loop should inject the notification and
	// continue); second turn completes.
	m := &scriptedModel{turns: [][]llm.StreamEvent{
		textTurn("first"),
		textTurn("done"),
	}}
	in := QueryInput{
		Messages:       []llm.Message{llm.UserText("go")},
		Tools:          tool.NewRegistry(tool.NewBash()),
		PermissionMode: permission.ModeBypass,
		WorkingDir:     t.TempDir(),
		Tasks:          mgr,
	}
	term := drain(t, in, QueryDeps{CallModel: m.call})

	if term.Reason != ReasonCompleted || term.Text != "done" {
		t.Fatalf("terminal=%+v", term)
	}
	if m.calls != 2 {
		t.Fatalf("expected the loop to take an extra turn for the notification, calls=%d", m.calls)
	}
	var found bool
	for _, msg := range term.Messages {
		if strings.Contains(msg.Text(), "<task-notification>") && strings.Contains(msg.Text(), task.OutputPath) {
			found = true
		}
	}
	if !found {
		t.Fatal("no task-notification injected into the conversation")
	}
}

// A host-owned queue (PendingNotes) is polled at the tool-turn boundary, so a
// completion that lands while the turn is still running is injected immediately
// and the loop takes another turn — this is what lets a parent that is still
// working react to a finished conversation subagent without waiting for its own
// turn to end.
func TestPendingNotesInjectedMidTurn(t *testing.T) {
	var polls int
	// First poll (after turn 1's tool) returns the block once; later polls are
	// empty, proving drain-once semantics.
	pending := func() []string {
		polls++
		if polls == 1 {
			return []string{"<task-notification><summary>child done</summary></task-notification>"}
		}
		return nil
	}
	// Turn 1: a tool call (so we reach the tool-turn boundary). Turn 2: the model
	// sees the injected note and finishes.
	m := &scriptedModel{turns: [][]llm.StreamEvent{
		toolTurn("t1", "noop", `{}`),
		textTurn("done"),
	}}
	noop := tool.Build(tool.Spec{
		Name: "noop", Schema: map[string]any{"type": "object"},
		Run: func(context.Context, json.RawMessage, *tool.ToolContext) (tool.Result, error) {
			return tool.Text("ok"), nil
		},
	})
	in := QueryInput{
		Messages:       []llm.Message{llm.UserText("go")},
		Tools:          tool.NewRegistry(noop),
		PermissionMode: permission.ModeBypass,
		WorkingDir:     t.TempDir(),
		PendingNotes:   pending,
	}
	term := drain(t, in, QueryDeps{CallModel: m.call})

	if term.Reason != ReasonCompleted || term.Text != "done" {
		t.Fatalf("terminal=%+v", term)
	}
	if m.calls != 2 {
		t.Fatalf("expected an extra turn for the injected note, calls=%d", m.calls)
	}
	var found bool
	for _, msg := range term.Messages {
		if strings.Contains(msg.Text(), "child done") {
			found = true
		}
	}
	if !found {
		t.Fatal("PendingNotes block was not injected into the conversation")
	}
	if polls < 2 {
		t.Fatalf("expected the queue to be polled at each tool-turn boundary, polls=%d", polls)
	}
}
