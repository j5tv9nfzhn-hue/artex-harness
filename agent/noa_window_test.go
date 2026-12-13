package agent

import (
	"testing"

	"github.com/j5tv9nfzhn-hue/norma/agentcore"
	"github.com/j5tv9nfzhn-hue/norma/compaction"
	"github.com/j5tv9nfzhn-hue/norma/noaadapter"
)

func TestNoaUsesResolvedCompactionWindow(t *testing.T) {
	for _, window := range []int{40000, 128000, 400000} {
		opts := agentcore.Options{Compaction: &compaction.Config{ContextWindow: window}}
		if got := noaContextWindow(&opts); got != window {
			t.Fatalf("resolved window=%d want %d", got, window)
		}
		enableNoa(&opts, func() bool { return true }, t.TempDir(), "conv-42", func(w string) { t.Log(w) })
		if opts.Compactor == nil || opts.Compaction != nil {
			t.Fatal("NOA not wired exclusively")
		}
		if _, ok := opts.Compactor.(*noaadapter.Compactor); !ok {
			t.Fatal("unexpected context manager")
		}
	}
}

func TestNoaOffPreservesBuiltInCompaction(t *testing.T) {
	original := &compaction.Config{ContextWindow: 40000}
	opts := agentcore.Options{Compaction: original}
	enableNoa(&opts, func() bool { return false }, t.TempDir(), "conv-42", nil)
	if opts.Compaction != original || opts.Compactor != nil || len(opts.Tools) != 0 {
		t.Fatal("disabled NOA changed runner")
	}
}
