package server

import (
	"testing"
	"time"

	"github.com/Autumn-27/artex/harness/delegation"
)

// Running children must die with their conversation row: after deletion or
// archive no harness endpoint can list or stop them, so they would keep running
// as invisible orphans. Finished delegations keep their terminal state.
func TestCancelConversationDelegationsKillsOnlyRunning(t *testing.T) {
	s := &Server{m: &Manager{dir: t.TempDir()}}
	reg := s.conversationDelegationRegistry(990001)

	live := reg.Start("general", "live prompt", "", t.TempDir(), true, time.Now())
	reg.AttachCancel(live, func() {})
	finished := reg.Start("general", "done prompt", "", t.TempDir(), true, time.Now())
	reg.Finish(finished, delegation.StatusDone, "ok", "")

	s.cancelConversationDelegations(990001)

	if rec, ok := reg.Get(live); !ok || rec.Status != delegation.StatusKilled {
		t.Fatalf("running delegation should be killed, got status=%q ok=%v", rec.Status, ok)
	}
	if rec, ok := reg.Get(finished); !ok || rec.Status != delegation.StatusDone {
		t.Fatalf("finished delegation must keep its terminal state, got status=%q ok=%v", rec.Status, ok)
	}
}

// A conversation without a delegation journal must not error or create noise.
func TestCancelConversationDelegationsEmptyRegistry(t *testing.T) {
	s := &Server{m: &Manager{dir: t.TempDir()}}
	s.cancelConversationDelegations(990002) // must not panic
}
