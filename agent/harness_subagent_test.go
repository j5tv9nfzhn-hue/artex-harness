package agent

import (
	"context"
	"testing"
	"time"
)

// TestSubagentContextSurvivesParentCancel is the regression test for the bug fixed in
// docs/08 §1: a delegation running when the parent's turn budget is exhausted used to
// die with "subagent failed: context canceled". The child context must no longer
// inherit the parent's cancellation.
func TestSubagentContextSurvivesParentCancel(t *testing.T) {
	parent, parentCancel := context.WithCancel(context.Background())
	sub, subCancel := subagentContext(parent)
	defer subCancel()

	if sub.Err() != nil {
		t.Fatalf("fresh child must not be canceled: %v", sub.Err())
	}
	parentCancel() // simulate the parent's turn budget aborting in-flight tools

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

// TestSubagentContextUnboundedByDefault: the old 10-minute wall clock silently
// killed long children with no result. By default the child must carry NO
// deadline — the model observes its own progress and decides when it is done.
func TestSubagentContextUnboundedByDefault(t *testing.T) {
	t.Setenv(subagentTimeoutEnv, "")
	sub, cancel := subagentContext(context.Background())
	defer cancel()
	if dl, ok := sub.Deadline(); ok {
		t.Fatalf("subagent must be unbounded by default, got deadline %s", time.Until(dl))
	}
}

// TestSubagentContextOptionalDeadline: an operator-set ceiling is still honoured.
func TestSubagentContextOptionalDeadline(t *testing.T) {
	t.Setenv(subagentTimeoutEnv, "30m")
	sub, cancel := subagentContext(context.Background())
	defer cancel()
	dl, ok := sub.Deadline()
	if !ok {
		t.Fatal("an explicit timeout must produce a deadline")
	}
	if remaining := time.Until(dl); remaining <= 29*time.Minute || remaining > 30*time.Minute+time.Second {
		t.Fatalf("deadline out of range: %s", remaining)
	}
}

func TestSubagentTimeoutResolution(t *testing.T) {
	cases := map[string]time.Duration{
		"":      0, // unbounded by default
		"0":     0, // explicit off
		"off":   0,
		"none":  0,
		"90s":   90 * time.Second,
		"10m":   10 * time.Minute,
		"120":   120 * time.Second,
		"nope":  defaultSubagentTimeout, // malformed → safe fallback, never silent-off
		"-5":    defaultSubagentTimeout,
	}
	for raw, want := range cases {
		t.Setenv(subagentTimeoutEnv, raw)
		if got := subagentTimeout(); got != want {
			t.Errorf("subagentTimeout(%q) = %s, want %s", raw, got, want)
		}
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
	// Also for deadline-expired parents.
	expired, c2 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer c2()
	if shouldStartSubagent(expired) {
		t.Fatal("an expired turn must not start new subagents")
	}
}

// TestSubagentTimeoutBoundsRun: when the operator explicitly sets a ceiling,
// the detached child still terminates on it (the default is unbounded).
func TestSubagentTimeoutBoundsRun(t *testing.T) {
	t.Setenv(subagentTimeoutEnv, "30s")
	sub, cancel := subagentContext(context.Background())
	defer cancel()
	dl, ok := sub.Deadline()
	if !ok {
		t.Fatal("missing deadline")
	}
	if d := time.Until(dl); d > 31*time.Second || d <= 0 {
		t.Fatalf("env override not honoured: %s", d)
	}
}
