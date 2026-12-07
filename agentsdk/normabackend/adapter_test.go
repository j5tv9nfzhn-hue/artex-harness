package normabackend

import (
	"context"
	"encoding/json"
	"iter"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
)

// The seam exists so a future SDK swap touches only this package: round-trip
// conversion must be lossless for every field the host relies on (thinking
// signature replay, tool_use ids/names/inputs, nested tool_result content).
func TestMessageRoundTripLossless(t *testing.T) {
	orig := agentsdk.Message{Role: agentsdk.RoleAssistant, Content: []agentsdk.ContentBlock{
		{Type: agentsdk.BlockThinking, Thinking: "ponder", Signature: "sig-1"},
		agentsdk.TextBlock("answer"),
		{Type: agentsdk.BlockToolUse, ID: "call-1", Name: "Bash", Input: json.RawMessage(`{"command":"ls"}`)},
	}}
	back := FromNormaMessage(ToNormaMessage(orig))
	if len(back.Content) != 3 {
		t.Fatalf("blocks = %d, want 3", len(back.Content))
	}
	if back.Content[0].Signature != "sig-1" || back.Content[0].Thinking != "ponder" {
		t.Fatalf("thinking block degraded: %+v", back.Content[0])
	}
	if back.Content[2].ID != "call-1" || back.Content[2].Name != "Bash" || string(back.Content[2].Input) != `{"command":"ls"}` {
		t.Fatalf("tool_use block degraded: %+v", back.Content[2])
	}
	tr := agentsdk.Message{Role: agentsdk.RoleUser, Content: []agentsdk.ContentBlock{
		agentsdk.ToolResultText("call-1", "file1\nfile2", true),
	}}
	backTr := FromNormaMessage(ToNormaMessage(tr))
	blk := backTr.Content[0]
	if blk.ToolUseID != "call-1" || !blk.IsError || len(blk.Content) != 1 || blk.Content[0].Text != "file1\nfile2" {
		t.Fatalf("tool_result degraded: %+v", blk)
	}
}

type echoProvider struct{}

func (echoProvider) Stream(context.Context, agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	return func(yield func(agentsdk.StreamEvent, error) bool) {}
}

func (echoProvider) Complete(_ context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	return agentsdk.Message{Role: agentsdk.RoleAssistant, Content: []agentsdk.ContentBlock{
		agentsdk.TextBlock(req.Messages[0].Text()),
	}}, "end_turn", agentsdk.Usage{InputTokens: 3, OutputTokens: 4}, nil
}

func TestToNormaProviderServesNormaCallers(t *testing.T) {
	// NOTE: Stream is unused here; Complete exercises the conversion both ways.
	p := ToNormaProvider(echoProvider{})
	m, stop, u, err := p.Complete(context.Background(), ToNormaRequest(agentsdk.CompletionRequest{
		Messages: []agentsdk.Message{agentsdk.UserText("ping")},
	}))
	if err != nil || stop != "end_turn" || u.OutputTokens != 4 {
		t.Fatalf("complete = %q %v stop=%q usage=%+v", m.Text(), err, stop, u)
	}
	if m.Text() != "ping" {
		t.Fatalf("echo degraded: %q", m.Text())
	}
	// WrapNormaProvider is the inverse direction (norma -> agentsdk).
	back := WrapNormaProvider(p)
	m2, _, _, err := back.Complete(context.Background(), agentsdk.CompletionRequest{
		Messages: []agentsdk.Message{agentsdk.UserText("pong")},
	})
	if err != nil || m2.Text() != "pong" {
		t.Fatalf("wrapped complete = %q %v", m2.Text(), err)
	}
}
