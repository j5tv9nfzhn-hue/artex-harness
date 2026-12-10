// Package sidequestion captures immutable main-agent checkpoints. It never owns
// an agent session or a tool executor.
package sidequestion

import (
	"context"
	"encoding/json"
	"fmt"
	"iter"
	"strings"
	"sync"
	"time"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"github.com/Autumn-27/norma/harness"
	nllm "github.com/Autumn-27/norma/llm"
)

type Parent struct {
	ConversationID int64 `json:"conversation_id,omitempty"`
	TaskID         int64 `json:"task_id,omitempty"`
	ExplorationID  int64 `json:"exploration_id,omitempty"`
	IntentID       int64 `json:"intent_id,omitempty"`
}

func (p Parent) Key() string {
	if p.ConversationID > 0 {
		return fmt.Sprintf("conv-%d", p.ConversationID)
	}
	if p.IntentID > 0 {
		return fmt.Sprintf("task-%d-exp-%d-worker-i%d", p.TaskID, p.ExplorationID, p.IntentID)
	}
	return fmt.Sprintf("task-%d-exp-%d-main", p.TaskID, p.ExplorationID)
}

// Model contains only configuration identity, never credentials or proxy URLs.
type Model struct {
	ProfileID    int64  `json:"profile_id"`
	Name         string `json:"name"`
	Format       string `json:"format"`
	Model        string `json:"model"`
	Identity     string `json:"identity"`
	Streaming    bool   `json:"streaming"`
	WindowTokens int    `json:"window_tokens"`
}

type Snapshot struct {
	Parent     Parent                     `json:"parent"`
	RunID      int64                      `json:"run_id"`
	Version    int64                      `json:"version"`
	CapturedAt time.Time                  `json:"captured_at"`
	Model      Model                      `json:"model"`
	Request    agentsdk.CompletionRequest `json:"request"`
}

func CloneRequest(req agentsdk.CompletionRequest) (agentsdk.CompletionRequest, error) {
	b, err := json.Marshal(req)
	if err != nil {
		return agentsdk.CompletionRequest{}, err
	}
	var out agentsdk.CompletionRequest
	err = json.Unmarshal(b, &out)
	return out, err
}

type Publisher func(Snapshot)
type publisherKey struct{}
type captureKey struct{}
type attemptKey struct{}

func WithPublisher(ctx context.Context, publish Publisher) context.Context {
	return context.WithValue(ctx, publisherKey{}, publish)
}

type Capture struct {
	mu      sync.Mutex
	parent  Parent
	runID   int64
	version int64
	publish Publisher
	last    *Snapshot
}

// Attach uses QueryDeps rather than a global provider hook so compaction and
// other auxiliary completions cannot replace the main conversation checkpoint.
func Attach(ctx context.Context, parent Parent, deps harness.QueryDeps, provider agentsdk.Provider) (context.Context, harness.QueryDeps) {
	publish, _ := ctx.Value(publisherKey{}).(Publisher)
	if publish == nil {
		return ctx, deps
	}
	c := &Capture{parent: parent, runID: time.Now().UnixNano(), publish: publish}
	// deps 的 CallModel(CallModelSync) 是 norma 类型(func 值)，provider 是
	// agentsdk 类型：两个方向各在边界转换一次（normabackend），捕获逻辑本身
	// 只在 agentsdk 类型上工作。
	var stream func(context.Context, agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error]
	if deps.CallModel != nil {
		src := deps.CallModel
		stream = func(ctx context.Context, req agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
			nseq := src(ctx, normabackend.ToNormaRequest(req))
			return func(yield func(agentsdk.StreamEvent, error) bool) {
				for ev, err := range nseq {
					if !yield(normabackend.FromNormaStreamEvent(ev), err) {
						return
					}
				}
			}
		}
	} else {
		stream = provider.Stream
	}
	var complete func(context.Context, agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error)
	if deps.CallModelSync != nil {
		src := deps.CallModelSync
		complete = func(ctx context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
			m, stop, u, err := src(ctx, normabackend.ToNormaRequest(req))
			return normabackend.FromNormaMessage(m), stop, normabackend.FromNormaUsage(u), err
		}
	} else {
		complete = provider.Complete
	}
	deps.CallModel = func(ctx context.Context, req nllm.CompletionRequest) iter.Seq2[nllm.StreamEvent, error] {
		sdkSeq := stream(context.WithValue(ctx, attemptKey{}, c), normabackend.FromNormaRequest(req))
		return func(yield func(nllm.StreamEvent, error) bool) {
			for ev, err := range sdkSeq {
				if !yield(normabackend.ToNormaStreamEvent(ev), err) {
					return
				}
			}
		}
	}
	deps.CallModelSync = func(ctx context.Context, req nllm.CompletionRequest) (nllm.Message, string, nllm.Usage, error) {
		m, stop, u, err := complete(context.WithValue(ctx, attemptKey{}, c), normabackend.FromNormaRequest(req))
		return normabackend.ToNormaMessage(m), stop, normabackend.ToNormaUsage(u), err
	}
	return context.WithValue(ctx, captureKey{}, c), deps
}

func (c *Capture) save(req agentsdk.CompletionRequest, model Model) {
	copy, err := CloneRequest(req)
	if err != nil {
		return
	} // Observability must not break the main run.
	c.mu.Lock()
	c.version++
	s := Snapshot{Parent: c.parent, RunID: c.runID, Version: c.version, CapturedAt: time.Now().UTC(), Model: model, Request: copy}
	c.last = &s
	c.mu.Unlock()
	c.publish(s)
}

// Finish adds tool results that landed after the final model request. Norma's
// first API message is its host reminder, absent from Terminal.Messages.
func Finish(ctx context.Context, messages []agentsdk.Message) {
	c, _ := ctx.Value(captureKey{}).(*Capture)
	if c == nil {
		return
	}
	c.mu.Lock()
	s := c.last
	c.mu.Unlock()
	if s == nil {
		return
	}
	req := s.Request
	var prefix []agentsdk.Message
	if len(req.Messages) > 0 && strings.HasPrefix(req.Messages[0].Text(), "<system-reminder>") {
		prefix = append(prefix, req.Messages[0])
	}
	req.Messages = append(prefix, agentsdk.MessagesForAPI(messages)...)
	c.save(req, s.Model)
}

type boundProvider struct {
	inner agentsdk.Provider
	model Model
}

// Bind belongs immediately around a concrete provider, inside any routing pool.
func Bind(inner agentsdk.Provider, model Model) agentsdk.Provider {
	return &boundProvider{inner, model}
}

func (p *boundProvider) Stream(ctx context.Context, req agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	return func(yield func(agentsdk.StreamEvent, error) bool) {
		c, _ := ctx.Value(attemptKey{}).(*Capture)
		if c == nil {
			for ev, err := range p.inner.Stream(ctx, req) {
				if !yield(ev, err) {
					return
				}
			}
			return
		}
		c.save(req, p.model)
		acc := agentsdk.NewAccumulator()
		failed := false
		complete := false
		for ev, err := range p.inner.Stream(ctx, req) {
			if err != nil {
				failed = true
			} else {
				acc.Add(ev)
				if ev.Type == agentsdk.SEMessageStop {
					complete = true
				}
			}
			if !yield(ev, err) {
				// The consumer stopped early (for example the UI stopped the
				// turn). Publish the pre-stream request as the terminal
				// checkpoint, but never append the accumulator's partial
				// assistant message: a cancelled stream is not a completed
				// reply. Keeping the second snapshot preserves the version
				// cadence expected by side-question capture.
				if ctx.Err() == nil {
					c.save(req, p.model)
				}
				return
			}
		}
		if !failed && complete && ctx.Err() == nil {
			msg := acc.Message()
			req.Messages = agentsdk.MessagesForAPI(append(append([]agentsdk.Message{}, req.Messages...), msg))
			c.save(req, p.model)
		}
	}
}

func (p *boundProvider) Complete(ctx context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	c, _ := ctx.Value(attemptKey{}).(*Capture)
	if c != nil {
		c.save(req, p.model)
	}
	msg, stop, usage, err := p.inner.Complete(ctx, req)
	if c != nil && err == nil && ctx.Err() == nil {
		req.Messages = agentsdk.MessagesForAPI(append(append([]agentsdk.Message{}, req.Messages...), msg))
		c.save(req, p.model)
	}
	return msg, stop, usage, err
}
