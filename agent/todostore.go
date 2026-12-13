package agent

// Per-session todo stores: the plan the model maintains via TodoWrite must
// survive across runs of the same conversation/task (previously every run
// got a fresh store, so the list reset each turn and could not be shown as
// durable progress). One *actool.TodoStore per transcript session id,
// shared by every run of that session; the UI reads a snapshot via
// TodoListForSession. Stores are in-memory — after a restart the registry
// starts empty and TodoListFromTranscript rehydrates from the last
// TodoWrite call recorded in the transcript (the durable record).

import (
	"context"
	"encoding/json"
	sync "sync"

	actool "github.com/j5tv9nfzhn-hue/norma/tool"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

// TodoItem is the wire shape of one todo entry (mirrors actool.Todo).
type TodoItem struct {
	Content string `json:"content"`
	Status  string `json:"status"` // pending | in_progress | completed
}

var todoStores sync.Map // sessionID string -> *actool.TodoStore

// TodoStoreFor returns the session's persistent todo store, creating it on
// first use. Same session across runs/turns => same store.
func TodoStoreFor(sessionID string) *actool.TodoStore {
	if sessionID == "" {
		return actool.NewTodoStore()
	}
	if v, ok := todoStores.Load(sessionID); ok {
		return v.(*actool.TodoStore)
	}
	s := actool.NewTodoStore()
	actual, _ := todoStores.LoadOrStore(sessionID, s)
	return actual.(*actool.TodoStore)
}

// TodoListForSession snapshots the session's current todos (nil when the
// session has no store yet or the list is empty).
func TodoListForSession(sessionID string) []TodoItem {
	v, ok := todoStores.Load(sessionID)
	if !ok {
		return nil
	}
	return FromActoolTodos(v.(*actool.TodoStore).List())
}

// SeedTodoList replaces a session's todo list by invoking its own TodoWrite
// tool (the store's set is unexported, but the tool is the public write
// path). Used for transcript rehydration after a restart.
func SeedTodoList(sessionID string, items []TodoItem) {
	if len(items) == 0 {
		return
	}
	payload, err := json.Marshal(map[string]any{"todos": items})
	if err != nil {
		return
	}
	_, _ = TodoStoreFor(sessionID).Tool().Call(context.Background(), payload, nil)
}

// FromActoolTodos converts norma todo values to the wire shape.
func FromActoolTodos(in []actool.Todo) []TodoItem {
	if len(in) == 0 {
		return nil
	}
	out := make([]TodoItem, len(in))
	for i, t := range in {
		out[i] = TodoItem{Content: t.Content, Status: string(t.Status)}
	}
	return out
}

// TodoListFromTranscript returns the most recent TodoWrite payload recorded
// in the session transcript, or nil when there is none. This is the restart
// rehydration source: the transcript is the durable record of every tool
// call, TodoWrite included.
func TodoListFromTranscript(tx *transcript.Store, sessionID string) []TodoItem {
	if tx == nil || sessionID == "" {
		return nil
	}
	recs, err := tx.Load(tx.MainPath(sessionID))
	if err != nil {
		return nil
	}
	msgs, _ := transcript.Messages(recs)
	for i := len(msgs) - 1; i >= 0; i-- {
		for _, b := range msgs[i].ToolUses() {
			if b.Name != "TodoWrite" {
				continue
			}
			var in struct {
				Todos []TodoItem `json:"todos"`
			}
			if err := json.Unmarshal(b.Input, &in); err == nil && len(in.Todos) > 0 {
				return in.Todos
			}
		}
	}
	return nil
}
