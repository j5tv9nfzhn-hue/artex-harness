package llmrec

import "testing"

func TestParseConversationSessionFallback(t *testing.T) {
	for _, tc := range []struct{ session, id, worker string }{
		{"conv-42", "conv-42", "mainagent"},
		{"conv-42/subagents/agent-a", "conv-42", "subagent"},
		{"conv-42-agent-a", "conv-42", "subagent"},
		{"conv-0", "", ""}, {"conv-", "", ""}, {"conv-42oops", "", ""}, {"conv--1", "", ""},
	} {
		t.Run(tc.session, func(t *testing.T) {
			id, worker := parseSession(tc.session)
			if id != tc.id || worker != tc.worker {
				t.Fatalf("got (%q,%q) want (%q,%q)", id, worker, tc.id, tc.worker)
			}
		})
	}
}
