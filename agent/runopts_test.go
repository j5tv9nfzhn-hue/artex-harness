package agent

import (
	"testing"

	"github.com/j5tv9nfzhn-hue/norma/compaction"
)

func TestTuneHarnessCompactionUses80PercentAndKeepsEnvOverride(t *testing.T) {
	t.Setenv("HARNESS_COMPACT_AUTO_RATIO", "")
	t.Setenv("HARNESS_COMPACT_MICRO_RATIO", "")
	c := &compaction.Config{ContextWindow: 100000}
	TuneHarnessCompaction(c)
	if c.AutoRatio != 0.8 || c.MicroRatio != 0.5 {
		t.Fatalf("harness ratios = %v/%v, want 0.8/0.5", c.AutoRatio, c.MicroRatio)
	}

	// compactionConfig already applied the env value; the harness tune must not
	// overwrite an explicit operator override.
	t.Setenv("HARNESS_COMPACT_AUTO_RATIO", "0.9")
	env := &compaction.Config{ContextWindow: 100000, AutoRatio: 0.9}
	TuneHarnessCompaction(env)
	if env.AutoRatio != 0.9 {
		t.Fatalf("env auto override changed: %v", env.AutoRatio)
	}
	if env.MicroRatio != 0.5 {
		t.Fatalf("micro default = %v, want 0.5", env.MicroRatio)
	}

	TuneHarnessCompaction(nil) // must not panic
}
