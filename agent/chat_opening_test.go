package agent

import (
	"context"
	"iter"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/db"
	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

type toolCaptureProvider struct{ toolNames []string }

func (p *toolCaptureProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.toolNames = p.toolNames[:0]
	for _, t := range req.Tools {
		p.toolNames = append(p.toolNames, t.Name)
	}
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "ok"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
	}
}

func (p *toolCaptureProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func hasAgentTool(names []string) bool {
	for _, n := range names {
		if n == "Agent" {
			return true
		}
	}
	return false
}

// The opening-dispatch decision gates the Agent tool itself: deny/off removes
// it from the tool list (enforcement by absence), allow/absent keeps it.
func TestChatStreamOpeningGateControlsAgentTool(t *testing.T) {
	dir := t.TempDir()
	prov := &toolCaptureProvider{}
	ca := NewChatAgent(prov, "m", dir, transcript.NewStore(filepath.Join(dir, "tx")), 0)
	ca.SetDelegationNotifier(func(string, string) bool { return true })
	emit := func(db.Activity) {}

	run := func(ctx context.Context) []string {
		prov.toolNames = nil
		_, err := ca.ChatStream(ctx, "pentest", "conv-opening-test", "hello", 1, false, emit, nil)
		if err != nil {
			t.Fatalf("ChatStream: %v", err)
		}
		return prov.toolNames
	}

	if names := run(context.Background()); !hasAgentTool(names) {
		t.Fatalf("no-flag turn must offer Agent tool, got %v", names)
	}
	if names := run(WithSubagentOpening(context.Background(), true)); !hasAgentTool(names) {
		t.Fatalf("allow turn must offer Agent tool, got %v", names)
	}
	if names := run(WithSubagentOpening(context.Background(), false)); hasAgentTool(names) {
		t.Fatalf("deny turn must NOT offer Agent tool, got %v", names)
	}
}
