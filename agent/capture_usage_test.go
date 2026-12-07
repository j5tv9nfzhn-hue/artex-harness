package agent

import (
	"context"
	"errors"
	"github.com/Autumn-27/artex/agentsdk/normabackend"
	"iter"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/agentcore"
)

type captureUsageProvider struct {
	stream func(context.Context, func(agentsdk.StreamEvent, error) bool)
}

func (p captureUsageProvider) Stream(ctx context.Context, _ agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	return func(yield func(agentsdk.StreamEvent, error) bool) { p.stream(ctx, yield) }
}

func (p captureUsageProvider) Complete(ctx context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	acc := agentsdk.NewAccumulator()
	for ev, err := range p.Stream(ctx, req) {
		if err != nil {
			return agentsdk.Message{}, "", agentsdk.Usage{}, err
		}
		acc.Add(ev)
	}
	return acc.Message(), acc.StopReason, acc.Usage, nil
}

func TestCaptureRunPersistsUsageOnProviderFailure(t *testing.T) {
	wantErr := errors.New("provider failed after reporting usage")
	provider := captureUsageProvider{stream: func(_ context.Context, yield func(agentsdk.StreamEvent, error) bool) {
		// 遵守迭代器协议:yield 返回 false 后立即停止,不再调用它。
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStart, Usage: agentsdk.Usage{InputTokens: 11, CacheReadTokens: 3}}, nil) {
			return
		}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: "partial"}, nil) {
			return
		}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageDelta, Usage: agentsdk.Usage{OutputTokens: 7, CacheWriteTokens: 2}}, nil) {
			return
		}
		yield(agentsdk.StreamEvent{}, wantErr)
	}}

	var activities []db.Activity
	_, _, err := captureRun(context.Background(), agentcore.Options{Provider: normabackend.ToNormaProvider(provider), MaxTurns: 1}, "test", func(a db.Activity) {
		activities = append(activities, a)
	})
	if !errors.Is(err, wantErr) {
		t.Fatalf("captureRun error=%v, want %v", err, wantErr)
	}
	assertCapturedResultUsage(t, activities, 11, 7, 3, 2)
}

func TestCaptureRunPersistsUsageOnCancellation(t *testing.T) {
	started := make(chan struct{})
	provider := captureUsageProvider{stream: func(ctx context.Context, yield func(agentsdk.StreamEvent, error) bool) {
		// 遵守迭代器协议:yield 返回 false 后立即停止,不再调用它。
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStart, Usage: agentsdk.Usage{InputTokens: 13, CacheReadTokens: 5}}, nil) {
			return
		}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: "partial"}, nil) {
			return
		}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageDelta, Usage: agentsdk.Usage{OutputTokens: 9, CacheWriteTokens: 4}}, nil) {
			return
		}
		close(started)
		<-ctx.Done()
		yield(agentsdk.StreamEvent{}, ctx.Err())
	}}

	ctx, cancel := context.WithCancel(context.Background())
	var activities []db.Activity
	done := make(chan error, 1)
	go func() {
		_, _, err := captureRun(ctx, agentcore.Options{Provider: normabackend.ToNormaProvider(provider), MaxTurns: 1}, "test", func(a db.Activity) {
			activities = append(activities, a)
		})
		done <- err
	}()
	<-started
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("captureRun error=%v, want context canceled", err)
	}
	assertCapturedResultUsage(t, activities, 13, 9, 5, 4)
}

func assertCapturedResultUsage(t *testing.T, activities []db.Activity, input, output, read, write int) {
	t.Helper()
	results := 0
	for _, activity := range activities {
		if activity.Kind != "result" {
			continue
		}
		results++
		if activity.InputTokens == nil || *activity.InputTokens != input ||
			activity.OutputTokens == nil || *activity.OutputTokens != output ||
			activity.CacheReadTokens == nil || *activity.CacheReadTokens != read ||
			activity.CacheWriteTokens == nil || *activity.CacheWriteTokens != write {
			t.Fatalf("result usage=%+v, want input=%d output=%d read=%d write=%d", activity, input, output, read, write)
		}
	}
	if results != 1 {
		t.Fatalf("result activity count=%d, activities=%+v", results, activities)
	}
}
