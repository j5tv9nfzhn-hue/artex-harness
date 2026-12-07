package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/permission"
	"github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

// A provider fixture exercises both Prompt modes and captures what the model
// actually receives, including the tool blocks restored from disk.
type harnessContextProvider struct {
	replies  []agentsdk.Message
	requests []agentsdk.CompletionRequest
}

func (p *harnessContextProvider) Complete(_ context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	index := len(p.requests)
	req.Messages = append([]agentsdk.Message(nil), req.Messages...)
	p.requests = append(p.requests, req)
	if index >= len(p.replies) {
		return agentsdk.Message{}, "", agentsdk.Usage{}, fmt.Errorf("unexpected provider call %d", index+1)
	}
	message := p.replies[index]
	stop := "end_turn"
	if len(message.ToolUses()) > 0 {
		stop = "tool_use"
	}
	return message, stop, agentsdk.Usage{InputTokens: 10, OutputTokens: 5}, nil
}

func (p *harnessContextProvider) Stream(ctx context.Context, req agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	return func(yield func(agentsdk.StreamEvent, error) bool) {
		message, stop, usage, err := p.Complete(ctx, req)
		if err != nil {
			yield(agentsdk.StreamEvent{}, err)
			return
		}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStart, Usage: agentsdk.Usage{InputTokens: usage.InputTokens}}, nil) {
			return
		}
		for _, block := range message.Content {
			if block.Type == agentsdk.BlockToolUse {
				if !yield(agentsdk.StreamEvent{Type: agentsdk.SEToolUseStart, ToolID: block.ID, ToolName: block.Name}, nil) {
					return
				}
				if !yield(agentsdk.StreamEvent{Type: agentsdk.SEToolInputJSON, Text: string(block.Input)}, nil) {
					return
				}
			} else if !yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: block.Text}, nil) {
				return
			}
		}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageDelta, StopReason: stop, Usage: agentsdk.Usage{OutputTokens: usage.OutputTokens}}, nil) {
			return
		}
		yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStop}, nil)
	}
}

func harnessContextToolCall(id, name, input string) agentsdk.Message {
	return agentsdk.Message{Role: agentsdk.RoleAssistant, Content: []agentsdk.ContentBlock{{
		Type: agentsdk.BlockToolUse, ID: id, Name: name, Input: json.RawMessage(input),
	}}}
}

func harnessContextReply(text string) agentsdk.Message {
	return agentsdk.Message{Role: agentsdk.RoleAssistant, Content: []agentsdk.ContentBlock{agentsdk.TextBlock(text)}}
}

func TestHarnessResumesPriorTurnAndToolMessages(t *testing.T) {
	for _, streaming := range []bool{false, true} {
		t.Run(fmt.Sprintf("streaming=%t", streaming), func(t *testing.T) {
			store := transcript.NewStore(filepath.Join(t.TempDir(), "transcripts"))
			const sessionID = "exp17-harness"
			if _, err := os.Stat(store.MainPath(sessionID)); !os.IsNotExist(err) {
				t.Fatalf("first turn should have no transcript: %v", err)
			}
			toolBody := "fixture first line\n" + strings.Repeat("完整工具结果", 80) + "\ntool-tail-482"
			firstReply := "first answer\n" + strings.Repeat("完整回答", 120) + "\nanswer-tail-139"
			provider := &harnessContextProvider{replies: []agentsdk.Message{
				harnessContextToolCall("call-fixture", "FixtureRead", `{"key":"jade-482"}`),
				harnessContextReply(firstReply),
				harnessContextReply("second answer"),
			}}
			executions := 0
			fixture := tool.Build(tool.Spec{
				Name: "FixtureRead", Description: "Read a controlled fixture",
				Schema: map[string]any{"type": "object", "properties": map[string]any{"key": map[string]any{"type": "string"}}},
				Run: func(context.Context, json.RawMessage, *tool.ToolContext) (tool.Result, error) {
					executions++
					return tool.Text(toolBody), nil
				},
			})
			opts := agentcore.Options{
				Provider: normabackend.ToNormaProvider(provider), Transcript: store, SessionID: sessionID,
				Tools: []tool.CoreTool{fixture}, PermissionMode: permission.ModeBypass,
				NonStreaming: !streaming, MaxTurns: 4, DisableBackgroundTasks: true,
			}
			var activities []db.Activity
			emit := func(a db.Activity) { activities = append(activities, a) }
			if text, _, err := captureHarnessRun(t.Context(), opts, "first user fact jade-482", nil, emit); err != nil || text != firstReply {
				t.Fatalf("first turn: text=%q error=%v", text, err)
			}
			firstRecords, err := store.Load(store.MainPath(sessionID))
			if err != nil || len(firstRecords) == 0 {
				t.Fatalf("first transcript missing: records=%d error=%v", len(firstRecords), err)
			}
			if text, _, err := captureHarnessRun(t.Context(), opts, "second user follow-up", nil, emit); err != nil || text != "second answer" {
				t.Fatalf("second turn: text=%q error=%v", text, err)
			}
			if len(provider.requests) != 3 || executions != 1 {
				t.Fatalf("provider calls=%d tool executions=%d, want 3 and 1", len(provider.requests), executions)
			}
			messages := provider.requests[2].Messages
			var evidence []string
			for _, message := range messages {
				for _, block := range message.Content {
					switch {
					case message.Role == agentsdk.RoleUser && block.Type == agentsdk.BlockText && strings.Contains(block.Text, "first user fact jade-482"):
						evidence = append(evidence, "first user")
					case message.Role == agentsdk.RoleAssistant && block.Type == agentsdk.BlockToolUse && block.ID == "call-fixture" && block.Name == "FixtureRead" && string(block.Input) == `{"key":"jade-482"}`:
						evidence = append(evidence, "tool call")
					case message.Role == agentsdk.RoleUser && block.Type == agentsdk.BlockToolResult && block.ToolUseID == "call-fixture" && blocksText(block.Content) == toolBody && !block.IsError:
						evidence = append(evidence, "tool result")
					case message.Role == agentsdk.RoleAssistant && block.Type == agentsdk.BlockText && block.Text == firstReply:
						evidence = append(evidence, "first answer")
					case message.Role == agentsdk.RoleUser && block.Type == agentsdk.BlockText && strings.Contains(block.Text, "second user follow-up"):
						evidence = append(evidence, "second user")
					}
				}
			}
			if got := strings.Join(evidence, ","); got != "first user,tool call,tool result,first answer,second user" {
				t.Fatalf("second request lost or reordered history: %s\n%+v", got, messages)
			}
			records, err := store.Load(store.MainPath(sessionID))
			if err != nil {
				t.Fatal(err)
			}
			if records[len(firstRecords)].ParentUUID != transcript.LastUUID(firstRecords) {
				t.Fatal("second turn did not continue the original transcript chain")
			}
			var callID, resultID string
			for _, a := range activities {
				if a.Kind == "tool_use" {
					callID = a.ToolUseID
				}
				if a.Kind == "tool_result" {
					resultID = a.ToolUseID
					if a.Detail != toolBody || a.Summary == toolBody {
						t.Fatal("capture did not preserve full tool output separately from its summary")
					}
				}
			}
			if callID != "call-fixture" || resultID != callID {
				t.Fatalf("captured tools are not paired: call=%q result=%q", callID, resultID)
			}
		})
	}
}

func TestHarnessRestoresSkillUnlockBeforeCallingDeferredTool(t *testing.T) {
	const deferredName = "fixture_secret"
	store := transcript.NewStore(t.TempDir())
	provider := &harnessContextProvider{replies: []agentsdk.Message{
		harnessContextToolCall("skill-1", "Skill", `{"name":"fixture-skill"}`),
		harnessContextReply("skill loaded"),
		harnessContextToolCall("execute-2", tool.ExecuteExtraToolName, `{"tool_name":"fixture_secret","params":{}}`),
		harnessContextReply("follow-up completed"),
	}}
	executions := 0
	makeOptions := func() (agentcore.Options, func(string)) {
		unlock := tool.NewUnlockSet()
		unlockSkill := func(name string) {
			if name == "fixture-skill" {
				unlock.Add(deferredName)
			}
		}
		skill := tool.Build(tool.Spec{
			Name: "Skill", Description: "Load a controlled skill",
			Schema: map[string]any{"type": "object", "properties": map[string]any{"name": map[string]any{"type": "string"}}},
			Run: func(context.Context, json.RawMessage, *tool.ToolContext) (tool.Result, error) {
				unlockSkill("fixture-skill")
				return tool.Text("fixture skill instructions"), nil
			},
		})
		secret := tool.Build(tool.Spec{
			Name: deferredName, Description: "A skill-gated fixture",
			Schema: map[string]any{"type": "object", "properties": map[string]any{}},
			Run: func(context.Context, json.RawMessage, *tool.ToolContext) (tool.Result, error) {
				executions++
				return tool.Text("unlocked fixture output"), nil
			},
		})
		return agentcore.Options{
			Provider: normabackend.ToNormaProvider(provider), Transcript: store, SessionID: "exp19-harness",
			Tools: []tool.CoreTool{skill, secret}, DeferredTools: []string{deferredName}, UnlockSet: unlock,
			PermissionMode: permission.ModeBypass, NonStreaming: true, MaxTurns: 4, DisableBackgroundTasks: true,
		}, unlockSkill
	}
	first, firstUnlock := makeOptions()
	if _, _, err := captureHarnessRun(t.Context(), first, "load fixture skill", firstUnlock, nil); err != nil {
		t.Fatal(err)
	}
	second, secondUnlock := makeOptions()
	if second.UnlockSet.Has(deferredName) {
		t.Fatal("fresh session fixture should begin locked")
	}
	var activities []db.Activity
	if _, _, err := captureHarnessRun(t.Context(), second, "use the prior skill", secondUnlock, func(a db.Activity) { activities = append(activities, a) }); err != nil {
		t.Fatal(err)
	}
	if executions != 1 {
		t.Fatalf("restored skill did not make the deferred tool callable: executions=%d activities=%+v", executions, activities)
	}
	for _, a := range activities {
		if a.Kind == "tool_result" && a.ToolUseID == "execute-2" {
			if a.IsError || !strings.Contains(a.Detail, "unlocked fixture output") {
				t.Fatalf("deferred tool failed after resume: %+v", a)
			}
			return
		}
	}
	t.Fatal("missing deferred tool result")
}

func TestHarnessResumeFailureDoesNotCallProviderOrAppend(t *testing.T) {
	for _, kind := range []string{"corrupt JSONL", "unreadable transcript"} {
		t.Run(kind, func(t *testing.T) {
			store := transcript.NewStore(t.TempDir())
			const sessionID = "exp23-harness"
			path := store.MainPath(sessionID)
			var before []byte
			if kind == "corrupt JSONL" {
				writer := store.NewWriter(sessionID, "")
				writer.RecordMessage(normabackend.ToNormaMessage(agentsdk.UserText("preserve existing history")), normabackend.ToNormaUsage(agentsdk.Usage{}))
				if err := writer.Err(); err != nil {
					t.Fatal(err)
				}
				valid, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				before = append(valid, []byte("{broken\n")...)
				if err := os.WriteFile(path, before, 0o600); err != nil {
					t.Fatal(err)
				}
			} else if err := os.Mkdir(path, 0o700); err != nil {
				t.Fatal(err)
			}
			provider := &harnessContextProvider{replies: []agentsdk.Message{harnessContextReply("must not run")}}
			var activities []db.Activity
			_, _, err := captureHarnessRun(t.Context(), agentcore.Options{
				Provider: normabackend.ToNormaProvider(provider), Transcript: store, SessionID: sessionID,
				Tools: []tool.CoreTool{}, NonStreaming: true, MaxTurns: 1, DisableBackgroundTasks: true,
			}, "new prompt", nil, func(a db.Activity) { activities = append(activities, a) })
			if err == nil || !strings.Contains(err.Error(), sessionID) {
				t.Fatalf("resume failure was not surfaced with session identity: %v", err)
			}
			if len(activities) != 1 || activities[0].Kind != "result" || !activities[0].IsError {
				t.Fatalf("failed resume did not emit a visible error result: %+v", activities)
			}
			if len(provider.requests) != 0 {
				t.Fatal("provider called despite failed resume")
			}
			if before != nil {
				after, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(before, after) {
					t.Fatalf("failed resume modified transcript: %v", err)
				}
			}
		})
	}
}

func TestHarnessInputHandoffFailureDoesNotCallProviderOrAppend(t *testing.T) {
	store := transcript.NewStore(t.TempDir())
	const sessionID = "exp29-harness"
	writer := store.NewWriter(sessionID, "")
	writer.RecordMessage(normabackend.ToNormaMessage(agentsdk.UserText("existing durable history")), normabackend.ToNormaUsage(agentsdk.Usage{}))
	if err := writer.Err(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(store.MainPath(sessionID))
	if err != nil {
		t.Fatal(err)
	}
	provider := &harnessContextProvider{}
	var activities []db.Activity
	handoffs := 0
	_, _, err = captureHarnessRun(t.Context(), agentcore.Options{
		Provider: normabackend.ToNormaProvider(provider), Transcript: store, SessionID: sessionID,
		Tools: []tool.CoreTool{}, NonStreaming: true, MaxTurns: 1, DisableBackgroundTasks: true,
	}, "input whose handoff cannot commit", nil, func(a db.Activity) {
		activities = append(activities, a)
	}, func() error {
		handoffs++
		return fmt.Errorf("fixture durable handoff failed")
	})
	if err == nil || handoffs != 1 || len(provider.requests) != 0 {
		t.Fatalf("failed handoff reached provider or lost error: handoffs=%d calls=%d err=%v", handoffs, len(provider.requests), err)
	}
	if len(activities) != 1 || activities[0].Kind != "result" || !activities[0].IsError {
		t.Fatalf("failed handoff did not emit an error result: %+v", activities)
	}
	after, err := os.ReadFile(store.MainPath(sessionID))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatalf("failed handoff changed transcript: %v", err)
	}
}
