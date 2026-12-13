package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/j5tv9nfzhn-hue/norma/agentcore"
	"github.com/j5tv9nfzhn-hue/norma/harness"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/tool"
)

// The console paints the answer from onDelta while the model is still talking.
// The preview must (a) reach the caller while the turn is open, (b) be cleared
// once the durable record exists, and (c) NOT create extra transcript rows —
// otherwise the finished message would render twice.
func TestCaptureStreamPreviewsTextAndDoesNotDuplicate(t *testing.T) {
	var mu sync.Mutex
	var previews []string
	var activities []db.Activity

	want := strings.Repeat("渐进回答", 40)
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Type: llm.SEMessageStart}, nil)
		for _, part := range []string{want[:12], want[12:36], want[36:]} {
			yield(llm.StreamEvent{Type: llm.SETextDelta, Text: part}, nil)
			// Long enough for the 120ms preview ticker to fire at least once.
			time.Sleep(previewInterval * 2)
		}
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}}

	text, _, err := captureRunStream(t.Context(), agentcore.Options{
		Provider: provider, Tools: []tool.CoreTool{}, MaxTurns: 1, DisableBackgroundTasks: true,
	}, "stream please", func(a db.Activity) {
		mu.Lock()
		activities = append(activities, a)
		mu.Unlock()
	}, func(kind, partial string) {
		if kind != "text" {
			return
		}
		mu.Lock()
		previews = append(previews, partial)
		mu.Unlock()
	})
	if err != nil || text != want {
		t.Fatalf("text=%q err=%v", text, err)
	}

	mu.Lock()
	defer mu.Unlock()

	var sawPartial, sawClear bool
	for _, p := range previews {
		if p != "" && strings.HasPrefix(want, p) {
			sawPartial = true
		}
		if p == "" {
			sawClear = true
		}
	}
	if !sawPartial {
		t.Fatalf("no partial preview delivered while streaming: %q", previews)
	}
	if !sawClear {
		t.Fatalf("preview was never cleared after the record was written: %q", previews)
	}

	// Exactly one durable copy: the result row, no text row.
	for _, a := range activities {
		if a.Kind == "text" {
			t.Fatalf("preview leaked into a transcript row: %+v", a)
		}
	}
}

func TestCapturePreviewStableIdentityAndDurableHandoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	seen := make(chan StreamPreview, 16)
	waitPreview := func(kind, text string) bool {
		for {
			select {
			case p := <-seen:
				if p.Kind == kind && p.Text == text {
					return true
				}
			case <-ctx.Done():
				t.Errorf("no preview for %s %q", kind, text)
				return false
			}
		}
	}
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(llm.StreamEvent, error) bool) {
		for _, ev := range []llm.StreamEvent{
			{Type: llm.SEMessageStart},
			{Type: llm.SEThinkingDelta, Text: "reason"},
			{Type: llm.SEThinkingDelta, Text: " tail"},
			{Type: llm.SETextDelta, Text: "answer"},
			{Type: llm.SEMessageDelta, StopReason: "end_turn"},
			{Type: llm.SEMessageStop},
		} {
			if !yield(ev, nil) {
				return
			}
			switch {
			case ev.Type == llm.SEThinkingDelta && ev.Text == "reason":
				if !waitPreview("thinking", "reason") {
					return
				}
			case ev.Type == llm.SEThinkingDelta:
				if !waitPreview("thinking", "reason tail") {
					return
				}
			case ev.Type == llm.SETextDelta:
				if !waitPreview("text", "answer") {
					return
				}
			}
		}
	}}
	var mu sync.Mutex
	var previews []StreamPreview
	var activities []db.Activity
	durable := map[string]bool{}
	_, _, err := captureRunPreview(ctx, agentcore.Options{
		Provider: provider, Tools: []tool.CoreTool{}, MaxTurns: 1, DisableBackgroundTasks: true,
	}, "identity fixture", func(a db.Activity) {
		mu.Lock()
		defer mu.Unlock()
		activities = append(activities, a)
		var meta struct{ ItemID, Status, Reason string }
		var fields map[string]string
		if json.Unmarshal(a.Metadata, &fields) != nil || fields["item_id"] == "" {
			return
		}
		meta.ItemID, meta.Status, meta.Reason = fields["item_id"], fields["status"], fields["reason"]
		// This callback represents the synchronous durable write: the previous
		// preview must still be visible until it has returned.
		if len(previews) == 0 || previews[len(previews)-1].ItemID != meta.ItemID || previews[len(previews)-1].Text == "" {
			t.Errorf("preview disappeared before persistence: activity=%+v previews=%+v", a, previews)
		}
		if meta.Status != "completed" || meta.Reason == "" {
			t.Errorf("missing terminal metadata: %s", a.Metadata)
		}
		durable[meta.ItemID] = true
	}, func(p StreamPreview) {
		mu.Lock()
		if n := len(previews); n > 0 && p.Version <= previews[n-1].Version {
			t.Errorf("non-monotonic callback version: %+v after %+v", p, previews[n-1])
		}
		if p.ItemID == "" || p.StartedAt.IsZero() {
			t.Errorf("unidentified preview: %+v", p)
		}
		if p.Text == "" && !durable[p.ItemID] {
			t.Errorf("clear ran before durable emit: %+v", p)
		}
		previews = append(previews, p)
		mu.Unlock()
		select {
		case seen <- p:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	idsByKind := map[string]string{}
	for _, p := range previews {
		if prior := idsByKind[p.Kind]; prior != "" && prior != p.ItemID {
			t.Fatalf("contiguous %s changed identity: %s -> %s", p.Kind, prior, p.ItemID)
		}
		idsByKind[p.Kind] = p.ItemID
	}
	if len(idsByKind) != 2 || idsByKind["text"] == idsByKind["thinking"] {
		t.Fatalf("text/thinking did not get distinct identities: %+v", idsByKind)
	}
	if len(durable) != 2 || len(previews) == 0 || previews[len(previews)-1].Text != "" {
		t.Fatalf("durable handoff incomplete: durable=%v previews=%+v", durable, previews)
	}
	for _, a := range activities {
		if a.Kind == "text" {
			t.Fatalf("final text must remain only in result: %+v", a)
		}
	}
}

func TestStreamItemBufferRejectsLateTickerAndSeparatesItems(t *testing.T) {
	var got []StreamPreview
	b := &streamItemBuffer{onPreview: func(p StreamPreview) { got = append(got, p) }}
	b.add("text", "first")
	first := b.snapshot()
	b.publish(first)
	late := b.snapshot() // ticker took a snapshot but has not delivered it yet
	clear := b.detach()
	clear.Text = ""
	b.publish(clear)
	b.publish(late)         // scheduled AFTER flush/clear; must not resurrect the item
	b.add("text", "second") // a new contiguous fragment, even for the same kind
	next := b.snapshot()
	b.publish(next)
	b.publish(first)
	if len(got) != 3 || got[1].Text != "" || got[2].Text != "second" {
		t.Fatalf("late ticker revived retired text: %+v", got)
	}
	if first.ItemID == "" || next.ItemID == "" || first.ItemID == next.ItemID || next.Version <= clear.Version {
		t.Fatalf("item/version identity reused: first=%+v clear=%+v next=%+v", first, clear, next)
	}
}

func TestStreamItemBufferSerializesInflightTickerAndClear(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	var got []StreamPreview
	b := &streamItemBuffer{onPreview: func(p StreamPreview) {
		if p.Text != "" {
			close(entered)
			<-release
		}
		got = append(got, p)
	}}
	b.add("text", "partial")
	snapshot := b.snapshot()
	previewDone := make(chan struct{})
	go func() { b.publish(snapshot); close(previewDone) }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("ticker callback did not start")
	}
	clear := b.detach()
	clear.Text = ""
	clearDone := make(chan struct{})
	go func() { b.publish(clear); close(clearDone) }()
	// A currently running callback cannot be preempted, but clear must follow it
	// and callbacks taken before detach must never run after that clear.
	once.Do(func() { close(release) })
	select {
	case <-clearDone:
	case <-time.After(3 * time.Second):
		t.Fatal("clear did not wait for the inflight ticker callback")
	}
	<-previewDone
	b.publish(snapshot)
	if len(got) != 2 || got[0].Text != "partial" || got[1].Text != "" || got[1].Version <= got[0].Version {
		t.Fatalf("inflight ticker/clear reordered: %+v", got)
	}
}

func TestStreamTerminalMetadataStatus(t *testing.T) {
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name        string
		ctx         context.Context
		reason      harness.TerminalReason
		err         error
		status, why string
	}{
		{"completed", t.Context(), harness.ReasonCompleted, nil, "completed", string(harness.ReasonCompleted)},
		{"settled", t.Context(), harness.ReasonMaxTurns, nil, "completed", string(harness.ReasonMaxTurns)},
		{"failed", t.Context(), harness.ReasonModelError, errors.New("fixture"), "failed", string(harness.ReasonModelError)},
		{"stream error", t.Context(), "", errors.New("fixture"), "failed", "stream_error"},
		{"cancelled", cancelled, "", context.Canceled, "cancelled", "context_cancelled"},
		{"aborted", t.Context(), harness.ReasonAbortedStreaming, nil, "cancelled", string(harness.ReasonAbortedStreaming)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, why := streamTerminalStatus(tc.ctx, tc.reason, tc.err)
			if status != tc.status || why != tc.why {
				t.Fatalf("status=%q reason=%q", status, why)
			}
		})
	}
}
