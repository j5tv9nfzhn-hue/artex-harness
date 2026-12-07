package agent

import (
	"context"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/tool"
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
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(agentsdk.StreamEvent, error) bool) {
		yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStart}, nil)
		for _, part := range []string{want[:12], want[12:36], want[36:]} {
			yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: part}, nil)
			// Long enough for the 120ms preview ticker to fire at least once.
			time.Sleep(previewInterval * 2)
		}
		yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageDelta, StopReason: "end_turn"}, nil)
		yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStop}, nil)
	}}

	text, _, err := captureRunStream(t.Context(), agentcore.Options{
		Provider: normabackend.ToNormaProvider(provider), Tools: []tool.CoreTool{}, MaxTurns: 1, DisableBackgroundTasks: true,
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
