package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/j5tv9nfzhn-hue/norma/agentcore"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/tool"
)

func TestCaptureRunKeepsFullFinalAnswerOnlyInResult(t *testing.T) {
	want := "answer first line\n" + strings.Repeat("完整回答", 150) + "\nfinal-tail-482"
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(llm.StreamEvent, error) bool) {
		for _, event := range []llm.StreamEvent{
			{Type: llm.SEMessageStart, Usage: llm.Usage{InputTokens: 11}},
			{Type: llm.SETextDelta, Text: want[:18]},
			{Type: llm.SETextDelta, Text: want[18:]},
			{Type: llm.SEMessageDelta, StopReason: "end_turn", Usage: llm.Usage{OutputTokens: 7}},
			{Type: llm.SEMessageStop},
		} {
			if !yield(event, nil) {
				return
			}
		}
	}}
	var activities []db.Activity
	text, _, err := captureRun(t.Context(), agentcore.Options{
		Provider: provider, Tools: []tool.CoreTool{}, MaxTurns: 1, DisableBackgroundTasks: true,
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
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(llm.StreamEvent, error) bool) {
		if !yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "partial answer\npartial tail"}, nil) {
			return
		}
		yield(llm.StreamEvent{}, wantErr)
	}}
	var activities []db.Activity
	_, _, err := captureRun(t.Context(), agentcore.Options{
		Provider: provider, Tools: []tool.CoreTool{}, MaxTurns: 1, DisableBackgroundTasks: true,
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
