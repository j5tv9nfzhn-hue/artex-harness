package agent

import (
	"context"
	"encoding/json"
	"iter"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/harness"
	actool "github.com/Autumn-27/norma/tool"
)

// 路由段必须覆盖每个现存技能（路由表与 skills/ 目录互校；增删技能不更新路由
// 时这里先红，而不是运行时悄悄路由到空）。
func TestSkillRoutingCoversRegistry(t *testing.T) {
	entries, err := filepath.Glob("../skills/*/SKILL.md")
	if err != nil || len(entries) == 0 {
		t.Fatalf("glob skills: %v (%d)", err, len(entries))
	}
	spec := skillRoutingSpec(SkillRuntime{})
	for _, e := range entries {
		name := filepath.Base(filepath.Dir(e))
		if !strings.Contains(spec, "`"+name+"`") {
			t.Fatalf("routing spec does not mention skill %q", name)
		}
	}
}

func TestSkillRoutingCapabilityLines(t *testing.T) {
	off := skillRoutingSpec(SkillRuntime{})
	if !strings.Contains(off, "流量捕获 关") || !strings.Contains(off, "浏览器工具 不可用") {
		t.Fatalf("off spec missing unavailable wording:\n%s", off)
	}
	on := skillRoutingSpec(SkillRuntime{Traffic: true, Browser: true})
	if !strings.Contains(on, "流量捕获 开") || !strings.Contains(on, "浏览器工具 可用") {
		t.Fatalf("on spec missing available wording:\n%s", on)
	}
}

// fake routing provider records the system prompt of the first stream call.
type routingProvider struct {
	mu     sync.Mutex
	system []string
}

func (p *routingProvider) Stream(_ context.Context, req agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	p.mu.Lock()
	p.system = append([]string(nil), req.System...)
	p.mu.Unlock()
	return func(yield func(agentsdk.StreamEvent, error) bool) {
		for _, ev := range []agentsdk.StreamEvent{
			{Type: agentsdk.SEMessageStart},
			{Type: agentsdk.SETextDelta, Text: "ok"},
			{Type: agentsdk.SEMessageDelta, StopReason: "end_turn"},
			{Type: agentsdk.SEMessageStop},
		} {
			if !yield(ev, nil) {
				return
			}
		}
	}
}

func (p *routingProvider) Complete(ctx context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	acc := agentsdk.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return agentsdk.Message{}, "", agentsdk.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func fakeSkillTool() actool.CoreTool {
	return actool.Build(actool.Spec{
		Name:   "Skill",
		Schema: map[string]any{"type": "object", "properties": map[string]any{}},
		Run: func(context.Context, json.RawMessage, *actool.ToolContext) (actool.Result, error) {
			return actool.Text("loaded"), nil
		},
	})
}

func runOnceWithSystem(t *testing.T, caps func() (bool, bool)) []string {
	t.Helper()
	prov := &routingProvider{}
	ca := NewChatAgent(prov, "m", t.TempDir(), nil, 10000)
	ca.SetSkillCaps(caps)
	emit := func(db.Activity) {}
	if _, err := ca.ChatStream(context.Background(), "harness", "conv-1", "hi", 1, false, emit, nil); err != nil {
		t.Fatalf("ChatStream: %v", err)
	}
	return prov.system
}

func TestChatStreamInjectsSkillRoutingOnlyWithSkillTool(t *testing.T) {
	prev := ToolAugment
	t.Cleanup(func() { ToolAugment = prev })

	ToolAugment = nil
	if sys := strings.Join(runOnceWithSystem(t, nil), "\n"); strings.Contains(sys, "技能使用纪律") {
		t.Fatalf("routing spec injected without a Skill tool")
	}

	ToolAugment = func(context.Context, string) ([]actool.CoreTool, DeferredInfo, func()) {
		return []actool.CoreTool{fakeSkillTool()}, DeferredInfo{}, nil
	}
	trafficCalled := 0
	sys := strings.Join(runOnceWithSystem(t, func() (bool, bool) { trafficCalled++; return true, false }), "\n")
	if !strings.Contains(sys, "技能使用纪律") {
		t.Fatalf("routing spec missing while Skill tool present:\n%s", sys)
	}
	if !strings.Contains(sys, "流量捕获 开") || !strings.Contains(sys, "浏览器工具 不可用") {
		t.Fatalf("capability facts not reflected:\n%s", sys)
	}
	if trafficCalled != 1 {
		t.Fatalf("skillCaps called %d times, want 1 per turn", trafficCalled)
	}
	_ = harness.HookRunner(nil) // keep import stable if hooks change
}
