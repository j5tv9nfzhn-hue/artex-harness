// Modified for the independent artex-harness Norma core (2026-12-12).
// Original Norma portions: Apache-2.0; derived distribution: AGPL-3.0. See NOTICE.

package subagent

import (
	"context"
	"iter"
	"strings"
	"testing"

	"github.com/j5tv9nfzhn-hue/norma/llm"
	"github.com/j5tv9nfzhn-hue/norma/permission"
	"github.com/j5tv9nfzhn-hue/norma/tool"
)

// fakeProvider always answers with a fixed line of text and ends the turn.
type fakeProvider struct{ reply string }

func (f fakeProvider) Stream(_ context.Context, _ llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: f.reply}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func (f fakeProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range f.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func TestSubagentDispatch(t *testing.T) {
	agentTool := NewTool(Config{
		Provider:    fakeProvider{reply: "subagent answer"},
		ParentTools: tool.NewRegistry(tool.DefaultTools()...),
		Agents: map[string]Definition{
			"researcher": {Description: "researches", Prompt: []string{"You research."}, PermissionMode: permission.ModeBypass},
		},
	})
	res, err := agentTool.Call(context.Background(), []byte(`{"agent_type":"researcher","prompt":"find x"}`), &tool.ToolContext{})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !strings.Contains(res.Flatten(), "subagent answer") {
		t.Fatalf("subagent result: %q", res.Flatten())
	}
}

func TestUnknownAgentType(t *testing.T) {
	agentTool := NewTool(Config{Provider: fakeProvider{}, Agents: map[string]Definition{}})
	res, _ := agentTool.Call(context.Background(), []byte(`{"agent_type":"nope","prompt":"x"}`), &tool.ToolContext{})
	if !res.IsError {
		t.Fatal("expected error for unknown agent_type")
	}
}

func TestRecursionDepthGuard(t *testing.T) {
	agentTool := NewTool(Config{
		Provider: fakeProvider{reply: "x"},
		MaxDepth: 2,
		Agents:   map[string]Definition{"a": {Prompt: []string{"p"}, PermissionMode: permission.ModeBypass}},
	})
	// Simulate being already at max depth.
	ctx := context.WithValue(context.Background(), depthKey, 2)
	res, _ := agentTool.Call(ctx, []byte(`{"agent_type":"a","prompt":"x"}`), &tool.ToolContext{})
	if !res.IsError || !strings.Contains(res.Flatten(), "recursion depth") {
		t.Fatalf("expected depth guard, got %q", res.Flatten())
	}
}

// noteProvider records every user message the child sends to the model, so the
// test can prove a host-owned PendingNotes block reached the child's context.
type noteProvider struct {
	calls    int
	userText strings.Builder
}

func (p *noteProvider) Stream(_ context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	p.calls++
	for _, m := range req.Messages {
		if m.Role != llm.RoleUser {
			continue
		}
		for _, b := range m.Content {
			if b.Type == llm.BlockText {
				p.userText.WriteString(b.Text + "\n")
			}
		}
	}
	return func(yield func(llm.StreamEvent, error) bool) {
		yield(llm.StreamEvent{Type: llm.SETextDelta, Text: "answer"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageDelta, StopReason: "end_turn"}, nil)
		yield(llm.StreamEvent{Type: llm.SEMessageStop}, nil)
	}
}

func (p *noteProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	acc := llm.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return llm.Message{}, "", llm.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

// The child must take another turn with the inserted instruction: the host's
// PendingNotes is passed through Config into harness.QueryInput, which polls it
// before ending a natural (no-tool) turn.
func TestPendingNotesReachChild(t *testing.T) {
	prov := &noteProvider{}
	queued := []string{"用户插队：先停掉扫描，改为只测 /login"}
	agentTool := NewTool(Config{
		Provider:    prov,
		ParentTools: tool.NewRegistry(tool.DefaultTools()...),
		Agents: map[string]Definition{
			"a": {Prompt: []string{"p"}, PermissionMode: permission.ModeBypass},
		},
		PendingNotes: func() []string {
			out := queued
			queued = nil
			return out
		},
	})
	res, err := agentTool.Call(context.Background(), []byte(`{"agent_type":"a","prompt":"scan"}`), &tool.ToolContext{})
	if err != nil || res.IsError {
		t.Fatalf("call err=%v res=%q", err, res.Flatten())
	}
	if prov.calls < 2 {
		t.Fatalf("child turns=%d; the note must force another turn", prov.calls)
	}
	if !strings.Contains(prov.userText.String(), "只测 /login") {
		t.Fatalf("inserted note missing from child context: %q", prov.userText.String())
	}
}
