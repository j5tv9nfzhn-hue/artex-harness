package delegation

import (
	"testing"
	"time"
)

// The per-task subagent cap: TryStart must reject work beyond the limit while
// letting the model wait for running children, and finish a slot back up.
func TestTryStartEnforcesMaxParallel(t *testing.T) {
	r := New(t.TempDir())
	start := time.Now()
	if _, err := r.TryStart("general", "a", "", t.TempDir(), true, start, 2); err != nil {
		t.Fatalf("first start: %v", err)
	}
	if _, err := r.TryStart("general", "b", "", t.TempDir(), true, start, 2); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if _, err := r.TryStart("general", "c", "", t.TempDir(), true, start, 2); err == nil {
		t.Fatal("third start must hit the cap")
	} else if _, ok := err.(*MaxParallelError); !ok {
		t.Fatalf("error type = %T, want *MaxParallelError", err)
	}
	r.Finish("d1", StatusDone, "ok", "")
	if _, err := r.TryStart("general", "c", "", t.TempDir(), true, start, 2); err != nil {
		t.Fatalf("start after a slot freed: %v", err)
	}

	// 0 = unlimited.
	u := New(t.TempDir())
	for i := 0; i < 5; i++ {
		if _, err := u.TryStart("general", "x", "", t.TempDir(), true, start, 0); err != nil {
			t.Fatalf("unlimited start %d: %v", i, err)
		}
	}
}
