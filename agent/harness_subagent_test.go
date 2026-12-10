package agent

import (
	"context"
	"testing"
	"time"
)

// TestSubagentContextSurvivesParentCancel is the regression test for the bug fixed in
// docs/08 §1: a delegation running when the parent turn was aborted used to die with
// "subagent failed: context canceled". The child context must not inherit the
// parent's cancellation.
func TestSubagentContextSurvivesParentCancel(t *testing.T) {
	parent, parentCancel := context.WithCancel(context.Background())
	sub, subCancel := subagentContext(parent)
	defer subCancel()

	if sub.Err() != nil {
		t.Fatalf("fresh child must not be canceled: %v", sub.Err())
	}
	parentCancel() // simulate an operator stop / shutdown aborting the parent turn

	// Give the cancellation a chance to propagate (it must not).
	select {
	case <-sub.Done():
		t.Fatalf("child context was canceled by the parent: %v", sub.Err())
	case <-time.After(50 * time.Millisecond):
	}
	if sub.Err() != nil {
		t.Fatalf("parent cancellation leaked into the child: %v", sub.Err())
	}

	// And it is still usable: a value survives, and only our own cancel ends it.
	if err := sub.Err(); err != nil {
		t.Fatalf("unexpected early termination: %v", err)
	}
	subCancel()
	if sub.Err() == nil {
		t.Fatal("child must stop when its own CancelFunc is called")
	}
}

// TestSubagentContextHasNoWallClock: the old 10-minute ceiling silently killed
// long children with no result. A subagent must carry NO deadline at all — the
// model observes its own progress and decides when it is done; only an explicit
// stop or process shutdown cancels it.
func TestSubagentContextHasNoWallClock(t *testing.T) {
	sub, cancel := subagentContext(context.Background())
	defer cancel()
	if dl, ok := sub.Deadline(); ok {
		t.Fatalf("subagent must be unbounded, got deadline %s", time.Until(dl))
	}
}

// TestShouldStartSubagent: an already-canceled turn must not START new delegated work
// (the detached context is for runs already in flight, not for new ones).
func TestShouldStartSubagent(t *testing.T) {
	if !shouldStartSubagent(context.Background()) {
		t.Fatal("a live context must be allowed to start")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if shouldStartSubagent(canceled) {
		t.Fatal("a canceled turn must not start new subagents")
	}
	// Also for deadline-expired parents (e.g. a caller with its own timeout).
	expired, c2 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer c2()
	if shouldStartSubagent(expired) {
		t.Fatal("an expired turn must not start new subagents")
	}
}
