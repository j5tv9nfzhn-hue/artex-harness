package server

import (
	"strings"
	"testing"
)

// takeConvNotes must drain exactly once: the SDK loop polls the queue at every
// tool-turn boundary, so a block returned twice would be injected twice.
func TestTakeConvNotesDrainsOnce(t *testing.T) {
	s := &Server{convNotes: map[int64][]convNotice{}}
	s.convNotes[7] = []convNotice{{Text: "<task-notification>a</task-notification>", ActivityID: 71}, {Text: "<task-notification>b</task-notification>", ActivityID: 72}}

	first := s.takeConvNotes(7)
	if len(first) != 2 {
		t.Fatalf("first drain len = %d, want 2", len(first))
	}
	if again := s.takeConvNotes(7); len(again) != 0 {
		t.Fatalf("second drain should be empty, got %v", again)
	}
}

// convPendingNotes maps the session id back to the queue and wraps the blocks in
// the same 「继续推进」 preamble the next-turn path uses, so the model treats them
// as work to fold in rather than a report to acknowledge.
func TestConvPendingNotesWrapsAndParsesSession(t *testing.T) {
	s := &Server{convNotes: map[int64][]convNotice{}}
	s.convNotes[12] = []convNotice{{Text: "<task-notification>child done</task-notification>", ActivityID: 121}}

	blocks := s.convPendingNotes("conv-12")
	if len(blocks) != 1 {
		t.Fatalf("got %d blocks, want 1", len(blocks))
	}
	if !strings.HasPrefix(blocks[0], convWakePreamble) {
		t.Fatalf("block missing wake preamble: %q", blocks[0])
	}
	if !strings.Contains(blocks[0], "child done") {
		t.Fatalf("block missing the notification body: %q", blocks[0])
	}
	// Drained: a second poll for the same turn sees nothing.
	if again := s.convPendingNotes("conv-12"); len(again) != 0 {
		t.Fatalf("second poll should be empty, got %v", again)
	}
}

func TestConvPendingNotesIgnoresNonConversationSessions(t *testing.T) {
	s := &Server{convNotes: map[int64][]convNotice{1: {{Text: "x"}}}}
	for _, sid := range []string{"", "task-1", "conv-", "conv-abc", "exp3-worker"} {
		if got := s.convPendingNotes(sid); got != nil {
			t.Fatalf("session %q should yield nil, got %v", sid, got)
		}
	}
	// The queue must be untouched by non-matching lookups.
	if len(s.convNotes[1]) != 1 {
		t.Fatal("non-conversation lookup must not drain another key")
	}
}

// clearConversationNotes drops queued blocks when a conversation is deleted, so
// a later id reuse cannot deliver a stale notification.
func TestClearConversationNotes(t *testing.T) {
	s := &Server{convNotes: map[int64][]convNotice{3: {{Text: "x"}}, 4: {{Text: "y"}}}}
	s.clearConversationNotes(3)
	if _, ok := s.convNotes[3]; ok {
		t.Fatal("key 3 should be cleared")
	}
	if len(s.convNotes[4]) != 1 {
		t.Fatal("key 4 should be untouched")
	}
}
