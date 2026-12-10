package llmrec

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"testing"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/norma/transcript"
	"github.com/google/uuid"
)

type completeProvider struct{}

func (completeProvider) Stream(context.Context, agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	return func(func(agentsdk.StreamEvent, error) bool) {}
}

func (completeProvider) Complete(context.Context, agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	return agentsdk.Message{
		Role: agentsdk.RoleAssistant,
		Content: []agentsdk.ContentBlock{
			{Type: agentsdk.BlockThinking, Thinking: "reasoning"},
			agentsdk.TextBlock("answer"),
		},
	}, "stop", agentsdk.Usage{InputTokens: 7, OutputTokens: 3}, nil
}

func TestTaskIDContextUsesExplicitRegistryID(t *testing.T) {
	ctx := WithTaskID(context.Background(), " 42 ")
	if got := TaskIDFrom(ctx); got != "42" {
		t.Fatalf("TaskIDFrom()=%q want 42", got)
	}
	if got := TaskIDFrom(WithTaskID(ctx, "   ")); got != "42" {
		t.Fatalf("blank task id should preserve parent context, got %q", got)
	}
	if got := TaskIDFrom(nil); got != "" {
		t.Fatalf("nil context returned %q", got)
	}
}

func TestParseSessionFallbackIsExplorationScoped(t *testing.T) {
	taskID, worker := parseSession("exp12-worker-i99")
	if taskID != "12" || worker != "worker" {
		t.Fatalf("parseSession()=(%q,%q)", taskID, worker)
	}
	if taskID, worker := parseSession("not-a-task"); taskID != "" || worker != "" {
		t.Fatalf("unexpected non-session parse: (%q,%q)", taskID, worker)
	}
}

func TestCompleteForwardsAtomicResponse(t *testing.T) {
	recorder := Wrap(completeProvider{}, nil, "model", "profile", "", "", func() bool { return false })
	msg, stopReason, usage, err := recorder.Complete(context.Background(), agentsdk.CompletionRequest{})
	if err != nil {
		t.Fatalf("Complete() error: %v", err)
	}
	if got := msg.Text(); got != "answer" {
		t.Fatalf("Complete() text=%q want answer", got)
	}
	if stopReason != "stop" {
		t.Fatalf("Complete() stop reason=%q want stop", stopReason)
	}
	if usage.InputTokens != 7 || usage.OutputTokens != 3 {
		t.Fatalf("Complete() usage=%+v", usage)
	}
}

type meteredStreamProvider struct{ completeProvider }

func (meteredStreamProvider) Stream(context.Context, agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	return func(yield func(agentsdk.StreamEvent, error) bool) {
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStart, Usage: agentsdk.Usage{InputTokens: 23}}, nil) {
			return
		}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageDelta, Usage: agentsdk.Usage{OutputTokens: 5}}, nil) {
			return
		}
		yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStop}, nil)
	}
}

func TestSideUsageRecordedOnceOnConsumerCancellation(t *testing.T) {
	dsn := os.Getenv("ARTEX_PG_DSN")
	if dsn == "" {
		t.Skip("requires isolated ARTEX_PG_DSN")
	}
	pg, err := db.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pg.Close()
	// 本包没有 TestMain 建表；Wrap 写计量行依赖 llm_usage 表存在。
	// 之前靠其它包先建表才碰巧通过，单独跑或 schema 被重置后就 42P01。
	if err := pg.EnsureLLMUsageTable(); err != nil {
		t.Fatal(err)
	}
	for _, early := range []bool{false, true} {
		profile := "btw-metering-" + uuid.NewString()
		ctx, cancel := context.WithCancel(transcript.WithSessionID(t.Context(), "exp0-btw-test"))
		recorder := Wrap(meteredStreamProvider{}, pg, "fixture", profile, "", "", func() bool { return false })
		for event, err := range recorder.Stream(ctx, agentsdk.CompletionRequest{}) {
			if err != nil {
				t.Fatal(err)
			}
			if early && event.Type == agentsdk.SEMessageDelta {
				cancel()
				break // Consumer exits before the provider can return a cancellation event.
			}
		}
		cancel()
		var count, input, output int
		var worker, status string
		err = pg.QueryRow(`SELECT count(*),max(input_tokens),max(output_tokens),max(worker),max(status)
FROM llm_usage WHERE profile_name=$1`, profile).Scan(&count, &input, &output, &worker, &status)
		_, _ = pg.Exec(`DELETE FROM llm_usage WHERE profile_name=$1`, profile)
		if err != nil {
			t.Fatal(err)
		}
		wantStatus := "ok"
		if early {
			wantStatus = "error"
		}
		if count != 1 || input != 23 || output != 5 || worker != "btw" || status != wantStatus {
			t.Fatalf("early=%v: count=%d usage=%d/%d worker=%q status=%q", early, count, input, output, worker, status)
		}
	}
}

// A cancelled call is an operator action, not a provider failure: the usage
// ledger must not report it as "error" (deleting a conversation cancels every
// in-flight main/subagent call at once).
func TestLLMStatusMapsCancellation(t *testing.T) {
	if got := llmStatus(nil); got != "ok" {
		t.Fatalf("nil err status=%q want ok", got)
	}
	if got := llmStatus(context.Canceled); got != "canceled" {
		t.Fatalf("context.Canceled status=%q want canceled", got)
	}
	if got := llmStatus(fmt.Errorf("stream: %w", context.Canceled)); got != "canceled" {
		t.Fatalf("wrapped cancel status=%q want canceled", got)
	}
	if got := llmStatus(errors.New("boom")); got != "error" {
		t.Fatalf("provider error status=%q want error", got)
	}
}
