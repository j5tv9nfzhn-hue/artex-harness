package agent

import (
	"strings"
	"testing"

	"github.com/Autumn-27/artex/harness/delegation"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

func TestResumedDelegationPromptCarriesOriginalAndNote(t *testing.T) {
	rec := delegation.Record{ID: "d7", AgentType: "recon", Prompt: "扫描目标入口", AgentID: "agent-x"}
	got := resumedDelegationPrompt(rec, nil)
	if !strings.Contains(got, "扫描目标入口") {
		t.Fatalf("original prompt lost: %q", got)
	}
	if !strings.Contains(got, "自动重新派发") {
		t.Fatalf("resume note missing: %q", got)
	}
}

func TestSidechainTailReadsPreviousAttempt(t *testing.T) {
	dir := t.TempDir()
	tx := transcript.NewStore(dir)
	w := tx.NewWriter("exp1-harness", "agent-x")
	w.RecordMessage(llm.UserText("scan the entry"), llm.Usage{})
	w.RecordMessage(llm.Message{Role: llm.RoleAssistant, Content: []llm.ContentBlock{llm.TextBlock("found /login endpoint")}}, llm.Usage{})
	if err := w.Err(); err != nil {
		t.Fatal(err)
	}
	tail := sidechainTail(tx, "agent-x")
	if !strings.Contains(tail, "found /login endpoint") {
		t.Fatalf("tail = %q, want previous attempt text", tail)
	}
	// Unknown agent / nil store degrade to empty (prompt simply lacks the tail).
	if tail := sidechainTail(tx, "agent-missing"); tail != "" {
		t.Fatalf("missing sidechain = %q, want empty", tail)
	}
	if tail := sidechainTail(nil, "agent-x"); tail != "" {
		t.Fatalf("nil store tail = %q, want empty", tail)
	}
}
