// Package normabackend 是 agentsdk 面向 vendored norma SDK 的唯一适配器：
// agentsdk.Provider ⇄ norma llm.Provider 的双向类型翻译、以及 norma
// transcript/session 返回值的消息转换都收敛在这里。其余宿主包不得 import
// norma/llm（由 grep 门禁约束，见 ADR-0006）。
package normabackend

import (
	"context"
	"iter"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/norma/llm"
)

// NewProvider builds a norma-backed Provider from the SDK config.
func NewProvider(cfg agentsdk.ProviderConfig) (agentsdk.Provider, error) {
	p, err := llm.NewProvider(llm.Config{
		Format:                llm.Format(cfg.Format),
		BaseURL:               cfg.BaseURL,
		APIKey:                cfg.APIKey,
		Model:                 cfg.Model,
		APIVersion:            cfg.APIVersion,
		HTTPClient:            cfg.HTTPClient,
		Proxy:                 cfg.Proxy,
		MaxRetries:            cfg.MaxRetries,
		RetryInterval:         cfg.RetryInterval,
		EmptyResponseRetries:  cfg.EmptyResponseRetries,
		EmptyResponseInterval: cfg.EmptyResponseInterval,
		ThinkingType:          cfg.ThinkingType,
		ReasoningEffort:       cfg.ReasoningEffort,
		MaxTokensField:        cfg.MaxTokensField,
		RateLimit:             normaRateLimit(cfg.RateLimit),
	})
	if err != nil {
		return nil, err
	}
	return provider{p}, nil
}

func normaRateLimit(rl *agentsdk.RateLimit) *llm.RateLimit {
	if rl == nil {
		return nil
	}
	return &llm.RateLimit{PerSecond: rl.PerSecond, PerMinute: rl.PerMinute}
}

type provider struct{ inner llm.Provider }

func (p provider) Stream(ctx context.Context, req agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	src := p.inner.Stream(ctx, ToNormaRequest(req))
	return func(yield func(agentsdk.StreamEvent, error) bool) {
		for ev, err := range src {
			if !yield(FromNormaStreamEvent(ev), err) {
				return
			}
		}
	}
}

func (p provider) Complete(ctx context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	m, stop, u, err := p.inner.Complete(ctx, ToNormaRequest(req))
	return FromNormaMessage(m), stop, FromNormaUsage(u), err
}

// ToNormaProvider adapts an agentsdk.Provider onto norma's llm.Provider —
// the boundary agentcore.Session.Options.Provider requires. Host code that
// still drives norma sessions passes its provider through here (single site
// per runner), keeping the conversion cost at session construction only.
func ToNormaProvider(p agentsdk.Provider) llm.Provider {
	if p == nil {
		return nil
	}
	if np, ok := p.(provider); ok {
		return np.inner
	}
	return normaProvider{p}
}

type normaProvider struct{ inner agentsdk.Provider }

// WrapNormaProvider adapts a norma llm.Provider onto agentsdk.Provider —
// used at the few places norma still hands us a provider (agentcore.Options
// fields, QueryDeps), so host code can keep working in agentsdk types.
func WrapNormaProvider(p llm.Provider) agentsdk.Provider {
	if p == nil {
		return nil
	}
	return provider{p}
}

func (p normaProvider) Stream(ctx context.Context, req llm.CompletionRequest) iter.Seq2[llm.StreamEvent, error] {
	src := p.inner.Stream(ctx, FromNormaRequest(req))
	return func(yield func(llm.StreamEvent, error) bool) {
		for ev, err := range src {
			if !yield(ToNormaStreamEvent(ev), err) {
				return
			}
		}
	}
}

func (p normaProvider) Complete(ctx context.Context, req llm.CompletionRequest) (llm.Message, string, llm.Usage, error) {
	m, stop, u, err := p.inner.Complete(ctx, FromNormaRequest(req))
	return ToNormaMessage(m), stop, ToNormaUsage(u), err
}

// --- conversions ---

func FromNormaBlock(b llm.ContentBlock) agentsdk.ContentBlock {
	return agentsdk.ContentBlock{
		Type: agentsdk.BlockType(b.Type), Text: b.Text, Thinking: b.Thinking,
		Signature: b.Signature, ID: b.ID, Name: b.Name, Input: b.Input,
		ToolUseID: b.ToolUseID, Content: FromNormaBlocks(b.Content), IsError: b.IsError,
	}
}

func FromNormaBlocks(in []llm.ContentBlock) []agentsdk.ContentBlock {
	if in == nil {
		return nil
	}
	out := make([]agentsdk.ContentBlock, len(in))
	for i, b := range in {
		out[i] = FromNormaBlock(b)
	}
	return out
}

func ToNormaBlock(b agentsdk.ContentBlock) llm.ContentBlock {
	return llm.ContentBlock{
		Type: llm.BlockType(b.Type), Text: b.Text, Thinking: b.Thinking,
		Signature: b.Signature, ID: b.ID, Name: b.Name, Input: b.Input,
		ToolUseID: b.ToolUseID, Content: ToNormaBlocks(b.Content), IsError: b.IsError,
	}
}

func ToNormaBlocks(in []agentsdk.ContentBlock) []llm.ContentBlock {
	if in == nil {
		return nil
	}
	out := make([]llm.ContentBlock, len(in))
	for i, b := range in {
		out[i] = ToNormaBlock(b)
	}
	return out
}

func FromNormaMessage(m llm.Message) agentsdk.Message {
	return agentsdk.Message{Role: agentsdk.Role(m.Role), Content: FromNormaBlocks(m.Content)}
}

func FromNormaMessages(in []llm.Message) []agentsdk.Message {
	if in == nil {
		return nil
	}
	out := make([]agentsdk.Message, len(in))
	for i, m := range in {
		out[i] = FromNormaMessage(m)
	}
	return out
}

func ToNormaMessage(m agentsdk.Message) llm.Message {
	return llm.Message{Role: llm.Role(m.Role), Content: ToNormaBlocks(m.Content)}
}

func ToNormaMessages(in []agentsdk.Message) []llm.Message {
	if in == nil {
		return nil
	}
	out := make([]llm.Message, len(in))
	for i, m := range in {
		out[i] = ToNormaMessage(m)
	}
	return out
}

func FromNormaUsage(u llm.Usage) agentsdk.Usage {
	return agentsdk.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens}
}

func ToNormaUsage(u agentsdk.Usage) llm.Usage {
	return llm.Usage{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheWriteTokens}
}

func FromNormaStreamEvent(ev llm.StreamEvent) agentsdk.StreamEvent {
	return agentsdk.StreamEvent{
		Type: agentsdk.StreamEventType(ev.Type), Text: ev.Text, ToolID: ev.ToolID,
		ToolName: ev.ToolName, ToolIndex: ev.ToolIndex, StopReason: ev.StopReason,
		Usage: FromNormaUsage(ev.Usage),
	}
}

func ToNormaStreamEvent(ev agentsdk.StreamEvent) llm.StreamEvent {
	return llm.StreamEvent{
		Type: llm.StreamEventType(ev.Type), Text: ev.Text, ToolID: ev.ToolID,
		ToolName: ev.ToolName, ToolIndex: ev.ToolIndex, StopReason: ev.StopReason,
		Usage: ToNormaUsage(ev.Usage),
	}
}

func FromNormaRequest(req llm.CompletionRequest) agentsdk.CompletionRequest {
	return agentsdk.CompletionRequest{
		System: req.System, DynamicBoundary: req.DynamicBoundary,
		Messages: FromNormaMessages(req.Messages), Tools: fromNormaSchemas(req.Tools),
		MaxTokens: req.MaxTokens, Temperature: req.Temperature, Stop: req.Stop, Thinking: req.Thinking,
	}
}

func ToNormaRequest(req agentsdk.CompletionRequest) llm.CompletionRequest {
	return llm.CompletionRequest{
		System: req.System, DynamicBoundary: req.DynamicBoundary,
		Messages: ToNormaMessages(req.Messages), Tools: toNormaSchemas(req.Tools),
		MaxTokens: req.MaxTokens, Temperature: req.Temperature, Stop: req.Stop, Thinking: req.Thinking,
	}
}

func fromNormaSchemas(in []llm.ToolSchema) []agentsdk.ToolSchema {
	if in == nil {
		return nil
	}
	out := make([]agentsdk.ToolSchema, len(in))
	for i, s := range in {
		out[i] = agentsdk.ToolSchema{Name: s.Name, Description: s.Description, InputSchema: s.InputSchema}
	}
	return out
}

func toNormaSchemas(in []agentsdk.ToolSchema) []llm.ToolSchema {
	if in == nil {
		return nil
	}
	out := make([]llm.ToolSchema, len(in))
	for i, s := range in {
		out[i] = llm.ToolSchema{Name: s.Name, Description: s.Description, InputSchema: s.InputSchema}
	}
	return out
}

// ToNormaBoundaryMeta converts boundary metadata across the seam.
func ToNormaBoundaryMeta(m agentsdk.BoundaryMeta) llm.BoundaryMeta {
	return llm.BoundaryMeta{
		Trigger: m.Trigger, PreTokens: m.PreTokens,
		MessagesSummarized: m.MessagesSummarized, ActiveSkills: m.ActiveSkills,
	}
}

// FromNormaBoundaryMeta converts boundary metadata back across the seam.
func FromNormaBoundaryMeta(m llm.BoundaryMeta) agentsdk.BoundaryMeta {
	return agentsdk.BoundaryMeta{
		Trigger: m.Trigger, PreTokens: m.PreTokens,
		MessagesSummarized: m.MessagesSummarized, ActiveSkills: m.ActiveSkills,
	}
}
