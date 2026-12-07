package agent

import (
	"bytes"
	"encoding/json"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/tool"
	"github.com/Autumn-27/norma/transcript"
)

func resumeFork(t *testing.T, dir, sessionID string) []agentsdk.Message {
	t.Helper()
	s := agentcore.NewSession(agentcore.Options{Transcript: transcript.NewStore(filepath.Join(dir, "transcripts")), SessionID: sessionID, Tools: []tool.CoreTool{}, DisableBackgroundTasks: true})
	defer s.Close()
	if err := s.Resume(sessionID); err != nil {
		t.Fatal(err)
	}
	return normabackend.FromNormaMessages(s.Messages())
}

func TestForkChatTranscriptResumesIndependentToolHistory(t *testing.T) {
	dir := t.TempDir()
	store := transcript.NewStore(filepath.Join(dir, "transcripts"))
	writer := store.NewWriter("conv-1", "")
	writer.RecordMessage(normabackend.ToNormaMessage(agentsdk.UserText("remember fact: jade-482")), normabackend.ToNormaUsage(agentsdk.Usage{}))
	writer.RecordMessage(normabackend.ToNormaMessage(agentsdk.Message{Role: agentsdk.RoleAssistant, Content: []agentsdk.ContentBlock{{Type: agentsdk.BlockToolUse, ID: "call-1", Name: "Read", Input: json.RawMessage(`{"path":"note.txt"}`)}}}), normabackend.ToNormaUsage(agentsdk.Usage{}))
	writer.RecordMessage(normabackend.ToNormaMessage(agentsdk.Message{Role: agentsdk.RoleUser, Content: []agentsdk.ContentBlock{agentsdk.ToolResultText("call-1", "full multiline\nresult", false)}}), normabackend.ToNormaUsage(agentsdk.Usage{}))
	writer.RecordMessage(normabackend.ToNormaMessage(agentsdk.Message{Role: agentsdk.RoleAssistant, Content: []agentsdk.ContentBlock{agentsdk.TextBlock("remembered")}}), normabackend.ToNormaUsage(agentsdk.Usage{InputTokens: 9}))
	if err := writer.Err(); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(store.MainPath("conv-1"))
	cleanup, err := ForkChatTranscript(dir, "conv-1", "conv-2", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(resumeFork(t, dir, "conv-1"), resumeFork(t, dir, "conv-2")) {
		t.Fatal("fork did not restore the full model/tool context")
	}
	source, _ := store.Load(store.MainPath("conv-1"))
	fork, _ := store.Load(store.MainPath("conv-2"))
	for i, rec := range fork {
		if rec.SessionID != "conv-2" || rec.UUID == source[i].UUID || (i > 0 && rec.ParentUUID != fork[i-1].UUID) {
			t.Fatalf("fork identity/chain is not independent: %+v", rec)
		}
	}
	store.ResumeWriter("conv-2", transcript.LastUUID(fork)).RecordMessage(normabackend.ToNormaMessage(agentsdk.UserText("fork-only follow-up")), normabackend.ToNormaUsage(agentsdk.Usage{}))
	after, _ := os.ReadFile(store.MainPath("conv-1"))
	if !bytes.Equal(before, after) {
		t.Fatal("fork or follow-up mutated source")
	}
	if _, err := os.Stat(filepath.Join(dir, "sessions")); !os.IsNotExist(err) {
		t.Fatal("fork must not create/copy workspace or execute tools")
	}
	cleanup()
	cleanup()
	if _, err := os.Stat(store.MainPath("conv-2")); !os.IsNotExist(err) {
		t.Fatal("rollback cleanup left fork transcript")
	}
}

func TestForkChatTranscriptPreservesCompactedContext(t *testing.T) {
	dir := t.TempDir()
	store := transcript.NewStore(filepath.Join(dir, "transcripts"))
	w := store.NewWriter("conv-1", "")
	w.RecordMessage(normabackend.ToNormaMessage(agentsdk.UserText("old raw history")), normabackend.ToNormaUsage(agentsdk.Usage{}))
	w.RecordBoundary(normabackend.ToNormaBoundaryMeta(agentsdk.BoundaryMeta{Trigger: "auto"}))
	w.RecordMessage(normabackend.ToNormaMessage(agentsdk.BoundaryMessage(agentsdk.BoundaryMeta{Trigger: "auto"})), normabackend.ToNormaUsage(agentsdk.Usage{}))
	w.RecordMessage(normabackend.ToNormaMessage(agentsdk.UserText("summary: fact jade-482")), normabackend.ToNormaUsage(agentsdk.Usage{}))
	w.RecordMessage(normabackend.ToNormaMessage(agentsdk.UserText("recent tail")), normabackend.ToNormaUsage(agentsdk.Usage{}))
	if err := w.Err(); err != nil {
		t.Fatal(err)
	}
	if _, err := ForkChatTranscript(dir, "conv-1", "conv-2", nil); err != nil {
		t.Fatal(err)
	}
	view := agentsdk.MessagesForAPI(resumeFork(t, dir, "conv-2"))
	if len(view) != 2 || view[0].Text() != "summary: fact jade-482" || view[1].Text() != "recent tail" {
		t.Fatalf("compaction context changed: %+v", view)
	}
}

func TestForkChatTranscriptMissingDiskRestoresDatabaseBodies(t *testing.T) {
	dir := t.TempDir()
	history := []db.Activity{
		{Kind: "user", Summary: "truncated", Detail: "complete\nuser fact jade-482"},
		{Kind: "tool_use", Tool: "Read", ToolUseID: "t1", Detail: `{"path":"note.txt"}`},
		{Kind: "tool_result", ToolUseID: "t1", Summary: "truncated result", Detail: "complete\nresult fact amber-139"},
		{Kind: "text", Detail: "complete\nassistant answer"},
		{Kind: "result", Summary: "final index", Detail: "complete final assistant answer"},
	}
	if _, err := ForkChatTranscript(dir, "conv-1", "conv-2", history); err != nil {
		t.Fatal(err)
	}
	messages := resumeFork(t, dir, "conv-2")
	if len(messages) != 5 || messages[0].Role != agentsdk.RoleUser {
		t.Fatalf("DB context missing: %+v", messages)
	}
	for i, a := range history {
		if !strings.Contains(messages[i].Text(), a.Detail) || len(messages[i].ToolUses()) != 0 {
			t.Fatalf("DB context truncated or executable at %d: %+v", i, messages[i])
		}
	}
}

func TestForkChatTranscriptRejectsUnsafeOrCorruptSource(t *testing.T) {
	t.Run("path traversal", func(t *testing.T) {
		for _, id := range []string{"../conv-1", "conv-../1", "conv-0", "conv-01", "conv--1", "conv-1/../../outside"} {
			if _, err := ForkChatTranscript(t.TempDir(), id, "conv-2", nil); err == nil {
				t.Fatalf("accepted unsafe session %q", id)
			}
		}
	})
	t.Run("corrupt source and existing target", func(t *testing.T) {
		dir := t.TempDir()
		logs := filepath.Join(dir, "transcripts")
		if err := os.Mkdir(logs, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logs, "conv-1.jsonl"), []byte("{broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ForkChatTranscript(dir, "conv-1", "conv-2", nil); err == nil {
			t.Fatal("accepted corrupt transcript")
		}
		if _, err := os.Stat(filepath.Join(logs, "conv-2.jsonl")); !os.IsNotExist(err) {
			t.Fatal("failed fork left a target file")
		}
		if err := os.WriteFile(filepath.Join(logs, "conv-2.jsonl"), []byte("keep-me"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := ForkChatTranscript(dir, "conv-3", "conv-2", nil); err == nil {
			t.Fatal("overwrote an existing transcript")
		}
		body, _ := os.ReadFile(filepath.Join(logs, "conv-2.jsonl"))
		if string(body) != "keep-me" {
			t.Fatal("existing target mutated")
		}
	})
	t.Run("symlink", func(t *testing.T) {
		dir := t.TempDir()
		logs := filepath.Join(dir, "transcripts")
		if err := os.Mkdir(logs, 0o700); err != nil {
			t.Fatal(err)
		}
		outside := filepath.Join(t.TempDir(), "private.jsonl")
		if err := os.WriteFile(outside, []byte("{}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(logs, "conv-1.jsonl")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if _, err := ForkChatTranscript(dir, "conv-1", "conv-2", nil); err == nil {
			t.Fatal("followed symlink")
		}
	})
}
