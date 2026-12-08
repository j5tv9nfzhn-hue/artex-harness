package server

// Todo list read endpoints: the model's live plan (TodoWrite store, keyed by
// transcript session) for the composer's progress strip. Read-only — the
// list is written exclusively by the model through TodoWrite; this surface
// never fabricates or mutates it. After a restart the in-memory store is
// empty, so the handler rehydrates from the last TodoWrite call recorded
// in the transcript (the durable record) and seeds the store.

import (
	"fmt"
	"net/http"

	"github.com/Autumn-27/artex/agent"
)

func (s *Server) writeTodoList(w http.ResponseWriter, sessionID string) {
	items := agent.TodoListForSession(sessionID)
	if len(items) == 0 {
		if fromTx := agent.TodoListFromTranscript(s.subagentStore(), sessionID); len(fromTx) > 0 {
			agent.SeedTodoList(sessionID, fromTx)
			items = fromTx
		}
	}
	if items == nil {
		items = []agent.TodoItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"todos": items})
}

func (s *Server) conversationTodos(w http.ResponseWriter, r *http.Request) {
	_, c, ok := s.convByID(w, r)
	if !ok {
		return
	}
	s.writeTodoList(w, s.convBusyKey(c.ID))
}

func (s *Server) taskTodos(w http.ResponseWriter, r *http.Request) {
	t, ok := s.m.Task(r.PathValue("id"))
	if !ok {
		writeErr(w, http.StatusNotFound, "task not found")
		return
	}
	s.writeTodoList(w, fmt.Sprintf("exp%d-harness", t.ExpID))
}
