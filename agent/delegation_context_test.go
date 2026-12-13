package agent

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Autumn-27/artex/harness/delegation"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/llmrec"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/subagent"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

func TestBackgroundDelegationRetainsContextWithoutParentLifetime(t *testing.T) {
	parent, stop := context.WithCancel(context.Background())
	parent = intercept.WithReviewContext(parent, "/parent", intercept.ReviewBackground{Source: intercept.BackgroundUserMessage, Text: "authorized test requirement"})
	d := &conversationDelegation{key: "conv-42"}
	child, cancel := d.backgroundContext(parent)
	defer cancel()
	stop()
	if child.Err() != nil {
		t.Fatalf("parent stop canceled child: %v", child.Err())
	}
	if _, ok := child.Deadline(); ok {
		t.Fatal("unexpected child wall-clock deadline")
	}
	if got := intercept.ConvIDFromContext(child); got != 42 {
		t.Fatalf("approval conv=%d", got)
	}
	if got := llmrec.TaskIDFrom(child); got != "conv-42" {
		t.Fatalf("meter task=%q", got)
	}
	if got := transcript.SessionIDFrom(child); got != "conv-42" {
		t.Fatalf("session=%q", got)
	}
	review, err := intercept.BuildReviewInput(child, "Read", json.RawMessage(`{}`))
	if err != nil || review.Background == nil || review.Background.Text != "authorized test requirement" {
		t.Fatalf("review context lost: %+v %v", review, err)
	}
	cancel()
	if child.Err() != context.Canceled {
		t.Fatal("explicit stop did not cancel child")
	}
}

func TestRestoredBackgroundContextDoesNotInventHumanBackground(t *testing.T) {
	d := &conversationDelegation{key: "conv-42"}
	child, cancel := d.backgroundContext(context.Background())
	defer cancel()
	review, err := intercept.BuildReviewInput(child, "Read", json.RawMessage(`{}`))
	if err != nil || review.Background != nil {
		t.Fatalf("invented restart background: %+v %v", review, err)
	}
	if intercept.ConvIDFromContext(child) != 42 || llmrec.TaskIDFrom(child) != "conv-42" {
		t.Fatal("restart attribution lost")
	}
}

func TestBackgroundDispatchAndRelaunchConsumeNotes(t *testing.T) {
	for _, resumed := range []bool{false, true} {
		t.Run(map[bool]string{false: "initial", true: "restored"}[resumed], func(t *testing.T) {
			started, release, done := make(chan context.Context, 1), make(chan struct{}), make(chan struct{}, 2)
			var calls atomic.Int32
			provider := captureUsageProvider{stream: func(ctx context.Context, yield func(llm.StreamEvent, error) bool) {
				if calls.Add(1) == 1 {
					started <- ctx
					select {
					case <-release:
					case <-ctx.Done():
						return
					}
				}
				if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "completed"}, nil) {
					return
				}
				yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
			}}
			d := &conversationDelegation{key: "conv-42", root: t.TempDir(), notify: func(string, string) bool { done <- struct{}{}; return true }}
			reg := delegation.New(d.outputDir())
			id := reg.Start("general", "test", "test", "", true, time.Now())
			t.Cleanup(func() { reg.KillSilent(id) })
			cfg := subagent.Config{Provider: provider, Agents: map[string]subagent.Definition{"general": {MaxTurns: 4}}}
			parent, stop := context.WithCancel(context.Background())
			defer stop()
			if resumed {
				d.relaunchBackground(reg, id, cfg, "general", "test")
			} else {
				d.startBackground(parent, reg, id, cfg, "general", "test")
			}
			var child context.Context
			select {
			case child = <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("child did not start")
			}
			if intercept.ConvIDFromContext(child) != 42 || llmrec.TaskIDFrom(child) != "conv-42" {
				t.Fatal("provider lost conversation attribution")
			}
			stop()
			if child.Err() != nil {
				t.Fatal("parent canceled background provider")
			}
			if !reg.InjectNote(id, "new requirement") {
				t.Fatal("instruction rejected")
			}
			close(release)
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Fatal("child did not finish")
			}
			if calls.Load() != 2 {
				t.Fatalf("boundary insert did not cause follow-up call: %d", calls.Load())
			}
			if left := reg.DrainNotes(id); len(left) != 0 {
				t.Fatalf("undelivered notes: %v", left)
			}
		})
	}
}

func TestBackgroundConfigurationAlwaysDrainsBoundaryNotes(t *testing.T) {
	reg := delegation.New(t.TempDir())
	id := reg.Start("general", "test", "test", "", true, time.Now())
	cfg := configureBackground(subagent.Config{}, reg, id)
	if cfg.OnEvent == nil || cfg.OnAgentID == nil || cfg.WrapContext == nil || cfg.PendingNotes == nil {
		t.Fatal("initial/restarted background taps incomplete")
	}
	if !reg.InjectNote(id, "new requirement") {
		t.Fatal("insert rejected")
	}
	notes := cfg.PendingNotes()
	if len(notes) != 1 || notes[0] != "new requirement" {
		t.Fatalf("notes=%v", notes)
	}
	if len(cfg.PendingNotes()) != 0 {
		t.Fatal("insert delivered twice")
	}
}
