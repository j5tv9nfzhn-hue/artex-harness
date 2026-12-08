package agent

import (
	"context"
	"iter"
	"path/filepath"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/transcript"
)

type toolCaptureProvider struct{ toolNames []string }

func (p *toolCaptureProvider) Stream(_ context.Context, req agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	p.toolNames = p.toolNames[:0]
	for _, t := range req.Tools {
		p.toolNames = append(p.toolNames, t.Name)
	}
	return func(yield func(agentsdk.StreamEvent, error) bool) {
		yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: "ok"}, nil)
		yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageDelta, StopReason: "end_turn"}, nil)
	}
}

func (p *toolCaptureProvider) Complete(ctx context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	acc := agentsdk.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return agentsdk.Message{}, "", agentsdk.Usage{}, err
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
		_, err := ca.ChatStream(ctx, "pentest", "conv-opening-test", "hello", 1, 0, false, emit, nil)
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
