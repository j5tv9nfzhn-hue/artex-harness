package agent

import (
	"context"
	"errors"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
	"github.com/Autumn-27/norma/tool"
)

func TestCaptureRunKeepsFullFinalAnswerOnlyInResult(t *testing.T) {
	want := "answer first line\n" + strings.Repeat("完整回答", 150) + "\nfinal-tail-482"
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(agentsdk.StreamEvent, error) bool) {
		for _, event := range []agentsdk.StreamEvent{
			{Type: agentsdk.SEMessageStart, Usage: agentsdk.Usage{InputTokens: 11}},
			{Type: agentsdk.SETextDelta, Text: want[:18]},
			{Type: agentsdk.SETextDelta, Text: want[18:]},
			{Type: agentsdk.SEMessageDelta, StopReason: "end_turn", Usage: agentsdk.Usage{OutputTokens: 7}},
			{Type: agentsdk.SEMessageStop},
		} {
			if !yield(event, nil) {
				return
			}
		}
	}}
	var activities []db.Activity
	text, _, err := captureRun(t.Context(), agentcore.Options{
		Provider: normabackend.ToNormaProvider(provider), Tools: []tool.CoreTool{}, MaxTurns: 1, DisableBackgroundTasks: true,
	}, "test final answer", func(a db.Activity) { activities = append(activities, a) })
	if err != nil || text != want {
		t.Fatalf("final answer text=%q error=%v", text, err)
	}
	results := 0
	for _, a := range activities {
		switch a.Kind {
		case "text":
			t.Fatalf("final answer duplicated as a text activity: %+v", a)
		case "result":
			results++
			if a.Detail != want || a.Summary != "answer first line" || a.IsError {
				t.Fatalf("result lost the full final answer: %+v", a)
			}
		}
	}
	if results != 1 {
		t.Fatalf("result count=%d, want 1", results)
	}
	assertCapturedResultUsage(t, activities, 11, 7, 0, 0)
}

func TestCaptureRunPreservesPartialTextAndProviderError(t *testing.T) {
	wantErr := errors.New("fixture provider failure\nfull error detail")
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(agentsdk.StreamEvent, error) bool) {
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: "partial answer\npartial tail"}, nil) {
			return
		}
		yield(agentsdk.StreamEvent{}, wantErr)
	}}
	var activities []db.Activity
	_, _, err := captureRun(t.Context(), agentcore.Options{
		Provider: normabackend.ToNormaProvider(provider), Tools: []tool.CoreTool{}, MaxTurns: 1, DisableBackgroundTasks: true,
	}, "test provider error", func(a db.Activity) { activities = append(activities, a) })
	if !errors.Is(err, wantErr) {
		t.Fatalf("error=%v, want fixture provider failure", err)
	}
	texts, results := 0, 0
	for _, a := range activities {
		switch a.Kind {
		case "text":
			texts++
			if a.Detail != "partial answer\npartial tail" {
				t.Fatalf("partial text was truncated: %+v", a)
			}
		case "result":
			results++
			if !a.IsError || !strings.Contains(a.Detail, wantErr.Error()) {
				t.Fatalf("terminal error lost its body or error marker: %+v", a)
			}
		}
	}
	if texts != 1 || results != 1 {
		t.Fatalf("text count=%d result count=%d, want one each", texts, results)
	}
}
