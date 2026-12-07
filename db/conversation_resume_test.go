package db

import (
	"fmt"
	"testing"
	"time"
)

// ADR-0006 restart continuation detection: a conversation whose latest user
// activity has no result step after it is "unanswered" (the process died
// mid-turn). HasSteps distinguishes never-started (re-send original text)
// from crashed-mid-flight (send continuation).
func TestUnansweredConversationsDetection(t *testing.T) {
	d, err := Open(testDSN(t))
	if err != nil {
		t.Skipf("postgres unavailable (%v) — skipping", err)
	}
	defer d.Close()

	suffix := time.Now().UnixNano()
	mk := func(name string) *Conversation {
		c, err := d.CreateConversation("mainagent", fmt.Sprintf("%s-%d", name, suffix), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = d.DeleteConversation(c.ID) })
		return c
	}
	appendAct := func(convID int64, a Activity) int64 {
		id, err := d.AppendConvActivity(convID, a)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	find := func(list []UnansweredTurn, convID int64) *UnansweredTurn {
		for i := range list {
			if list[i].ConversationID == convID {
				return &list[i]
			}
		}
		return nil
	}

	// Answered: user + result → not listed.
	answered := mk("answered")
	appendAct(answered.ID, Activity{Worker: "mainagent", Kind: "user", Summary: "q1"})
	appendAct(answered.ID, Activity{Worker: "mainagent", Kind: "result", Summary: "a1"})

	// Never started: user only.
	neverStarted := mk("never-started")
	neverUserID := appendAct(neverStarted.ID, Activity{Worker: "mainagent", Kind: "user", Summary: "q2"})

	// Crashed mid-flight: user + agent steps, no result.
	midFlight := mk("mid-flight")
	appendAct(midFlight.ID, Activity{Worker: "mainagent", Kind: "user", Summary: "q3"})
	appendAct(midFlight.ID, Activity{Worker: "mainagent", Kind: "tool_use", Tool: "Bash", Summary: "ls"})

	// Restart-note only after user still counts as never-started.
	noteOnly := mk("note-only")
	appendAct(noteOnly.ID, Activity{Worker: "mainagent", Kind: "user", Summary: "q4"})
	appendAct(noteOnly.ID, Activity{Worker: "system", Kind: "text", Summary: "（服务重启：已自动继续）"})

	// Archived unanswered must be excluded.
	archived := mk("archived")
	appendAct(archived.ID, Activity{Worker: "mainagent", Kind: "user", Summary: "q5"})
	arch := true
	if _, err := d.UpdateConversation(archived.ID, ConversationPatch{Archived: &arch}); err != nil {
		t.Fatal(err)
	}

	list, err := d.UnansweredConversations()
	if err != nil {
		t.Fatal(err)
	}
	if got := find(list, answered.ID); got != nil {
		t.Fatalf("answered conversation listed: %+v", got)
	}
	got := find(list, neverStarted.ID)
	if got == nil || got.HasSteps || got.UserActivityID != neverUserID {
		t.Fatalf("never-started = %+v, want HasSteps=false user=%d", got, neverUserID)
	}
	if got := find(list, midFlight.ID); got == nil || !got.HasSteps {
		t.Fatalf("mid-flight = %+v, want HasSteps=true", got)
	}
	if got := find(list, noteOnly.ID); got == nil || got.HasSteps {
		t.Fatalf("restart-note-only = %+v, want HasSteps=false", got)
	}
	if got := find(list, archived.ID); got != nil {
		t.Fatalf("archived conversation listed: %+v", got)
	}
}
