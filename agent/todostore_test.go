package agent

import (
	"testing"

	nllm "github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

func TestTodoStoreForPersistsAcrossRuns(t *testing.T) {
	a := TodoStoreFor("conv-todo-test")
	b := TodoStoreFor("conv-todo-test")
	if a != b {
		t.Fatal("same session must share one store across runs")
	}
	if TodoStoreFor("conv-other") == a {
		t.Fatal("different sessions must not share a store")
	}
	SeedTodoList("conv-todo-test", []TodoItem{
		{Content: "step one", Status: "in_progress"},
		{Content: "step two", Status: "pending"},
	})
	items := TodoListForSession("conv-todo-test")
	if len(items) != 2 || items[0].Status != "in_progress" {
		t.Fatalf("items = %+v", items)
	}
	if got := TodoListForSession("conv-never-seen"); got != nil {
		t.Fatalf("unknown session = %+v, want nil", got)
	}
}

func TestTodoListFromTranscriptRehydratesLastWrite(t *testing.T) {
	tx := transcript.NewStore(t.TempDir())
	w := tx.NewWriter("conv-todo-tx", "")
	// Earlier write superseded by the later one — only the last counts.
	w.RecordMessage(nllm.Message{Role: nllm.RoleAssistant, Content: []nllm.ContentBlock{{
		Type: nllm.BlockToolUse, ID: "c1", Name: "TodoWrite",
		Input: []byte(`{"todos":[{"content":"old","status":"pending"}]}`),
	}}}, nllm.Usage{})
	w.RecordMessage(nllm.Message{Role: nllm.RoleAssistant, Content: []nllm.ContentBlock{{
		Type: nllm.BlockToolUse, ID: "c2", Name: "TodoWrite",
		Input: []byte(`{"todos":[{"content":"done step","status":"completed"},{"content":"next","status":"in_progress"}]}`),
	}}}, nllm.Usage{})
	if err := w.Err(); err != nil {
		t.Fatal(err)
	}
	items := TodoListFromTranscript(tx, "conv-todo-tx")
	if len(items) != 2 || items[0].Content != "done step" || items[1].Status != "in_progress" {
		t.Fatalf("rehydrated = %+v", items)
	}
	if got := TodoListFromTranscript(tx, "conv-missing"); got != nil {
		t.Fatalf("missing transcript = %+v, want nil", got)
	}
}
