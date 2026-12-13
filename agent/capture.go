package agent

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/intercept"
	"github.com/Autumn-27/artex/sidequestion"
	"github.com/google/uuid"
	"github.com/j5tv9nfzhn-hue/norma/agentcore"
	"github.com/j5tv9nfzhn-hue/norma/harness"
	"github.com/j5tv9nfzhn-hue/norma/llm"
)

// previewInterval is how often a streaming host gets a partial-text callback.
const previewInterval = 120 * time.Millisecond

// StreamPreview identifies one contiguous text/thinking item. Empty Text retires
// that item only AFTER its durable activity has been emitted. Version increases
// across items and clears within one run (the host supplies its run/revision).
type StreamPreview struct {
	Kind      string    `json:"kind"`
	Text      string    `json:"text"`
	ItemID    string    `json:"item_id"`
	Version   int64     `json:"version"`
	StartedAt time.Time `json:"started_at,omitempty"`
}

func legacyStreamPreview(onDelta func(kind, text string)) func(StreamPreview) {
	if onDelta == nil {
		return nil
	}
	return func(p StreamPreview) { onDelta(p.Kind, p.Text) }
}

// streamItemBuffer fences a ticker snapshot against a concurrent durable flush.
// Never hold mu across emit/callback IO. deliveryMu serializes callbacks, while
// version rejects snapshots taken before a clear even if delivery was delayed.
type streamItemBuffer struct {
	mu, deliveryMu sync.Mutex
	text           strings.Builder
	kind, itemID   string
	startedAt      time.Time
	version        int64
	delivered      int64
	onPreview      func(StreamPreview)
}

func (b *streamItemBuffer) add(kind, text string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.itemID == "" {
		b.itemID, b.startedAt = uuid.NewString(), time.Now()
	}
	b.kind = kind
	b.text.WriteString(text)
}

func (b *streamItemBuffer) snapshot() StreamPreview {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.text.Len() == 0 {
		return StreamPreview{}
	}
	b.version++
	return StreamPreview{Kind: b.kind, Text: b.text.String(), ItemID: b.itemID, Version: b.version, StartedAt: b.startedAt}
}

// detach assigns the clear's version before persistence, invalidating snapshots
// still waiting to call back. The host retains its last preview until publish.
func (b *streamItemBuffer) detach() StreamPreview {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.itemID == "" {
		return StreamPreview{}
	}
	b.version++
	p := StreamPreview{Kind: b.kind, Text: b.text.String(), ItemID: b.itemID, Version: b.version, StartedAt: b.startedAt}
	b.text.Reset()
	b.kind, b.itemID = "", ""
	b.startedAt = time.Time{}
	return p
}

func (b *streamItemBuffer) publish(p StreamPreview) {
	if b.onPreview == nil || p.Version == 0 {
		return
	}
	b.deliveryMu.Lock()
	defer b.deliveryMu.Unlock()
	b.mu.Lock()
	if p.Version < b.version || p.Version <= b.delivered {
		b.mu.Unlock()
		return
	}
	b.delivered = p.Version
	b.mu.Unlock()
	b.onPreview(p)
}

func streamItemMetadata(itemID, status, reason string) json.RawMessage {
	m := map[string]string{"status": status, "reason": reason}
	if itemID != "" {
		m["item_id"] = itemID
	}
	out, _ := json.Marshal(m)
	return out
}

func streamTerminalStatus(ctx context.Context, reason harness.TerminalReason, err error) (string, string) {
	if ctx.Err() != nil || reason == harness.ReasonAbortedStreaming || reason == harness.ReasonAbortedTools {
		if reason == "" {
			return "cancelled", "context_cancelled"
		}
		return "cancelled", string(reason)
	}
	if err != nil || (reason != "" && reason != harness.ReasonCompleted && reason != harness.ReasonMaxTurns) {
		if reason == "" {
			return "failed", "stream_error"
		}
		return "failed", string(reason)
	}
	return "completed", string(reason)
}

// captureRun drives one agent turn-to-completion over Session.Prompt and emits a
// coalesced ActivityRecord per execution step (tool_use / tool_result / text /
// thinking / result). It is shared by every LLM agent in the system (worker,
// planner, …) so their execution is visible instead of a black box — the old
// agentcore.Run discarded every event. The emitted records carry only
// Kind/Tool/ToolUseID/IsError/Summary/Detail; the caller's emit fills in
// IntentID/Worker. Returns the final assistant text + terminal error.
//
// KindText/KindThinking arrive as streaming deltas (one event per fragment); a
// contiguous run is coalesced into a single record so the trace shows whole
// messages, not dozens of fragments.
func captureRun(ctx context.Context, opts agentcore.Options, input string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	return captureRunStream(ctx, opts, input, emit, nil)
}

// captureRunStream is captureRun plus a throttled partial-text callback: onDelta
// receives the text buffered so far for the kind being streamed. It lets a host
// paint the answer while it is still arriving. Nothing extra is persisted — the
// callback only feeds an ephemeral preview — so the final record stays the single
// durable copy of the message (no duplicate bubbles on reload).
func captureRunStream(ctx context.Context, opts agentcore.Options, input string, emit func(db.Activity), onDelta func(kind, text string)) (string, harness.TerminalReason, error) {
	return captureRunPreview(ctx, opts, input, emit, legacyStreamPreview(onDelta))
}

func captureRunPreview(ctx context.Context, opts agentcore.Options, input string, emit func(db.Activity), onPreview func(StreamPreview)) (string, harness.TerminalReason, error) {
	s := agentcore.NewSession(opts)
	defer s.Close() // release the session's background-task manager (temp dir + processes)
	return captureRunSessionPreview(ctx, s, input, emit, onPreview)
}

// captureRunSession is captureRun over an existing session, so a caller can run
// multiple prompts on the SAME conversation (e.g. a settlement round that reuses
// the worker's accumulated context after the main run hit max_turns).
func captureRunSession(ctx context.Context, s *agentcore.Session, input string, emit func(db.Activity)) (string, harness.TerminalReason, error) {
	return captureRunSessionStream(ctx, s, input, emit, nil)
}

// captureRunSessionStream is captureRunSession with the onDelta preview hook.
func captureRunSessionStream(ctx context.Context, s *agentcore.Session, input string, emit func(db.Activity), onDelta func(kind, text string)) (string, harness.TerminalReason, error) {
	return captureRunSessionPreview(ctx, s, input, emit, legacyStreamPreview(onDelta))
}

func captureRunSessionPreview(ctx context.Context, s *agentcore.Session, input string, emit func(db.Activity), onPreview func(StreamPreview)) (string, harness.TerminalReason, error) {
	ctx, auditTrace := intercept.WithTrace(ctx, input, approvalHistory(s.Messages()))
	defer auditTrace.Finish()
	var reason harness.TerminalReason
	rec := func(r db.Activity) {
		if r.Kind == "text" || r.Kind == "tool_result" {
			auditTrace.Append(db.InterceptContextEntry{Kind: r.Kind, Tool: r.Tool, ToolUseID: r.ToolUseID, Text: r.Detail, IsError: r.IsError})
		}
		if emit != nil {
			emit(r)
		}
	}
	toolNames := map[string]string{} // tool_use id -> name, to label results

	buffer := &streamItemBuffer{onPreview: onPreview}
	clear := func(p StreamPreview) {
		p.Text = ""
		buffer.publish(p)
	}
	flushWithStatus := func(status, why string) {
		p := buffer.detach()
		if p.ItemID == "" {
			return
		}
		if text := strings.TrimSpace(p.Text); text != "" {
			rec(db.Activity{Kind: p.Kind, Summary: firstLine(text, 200), Detail: text,
				Metadata: streamItemMetadata(p.ItemID, status, why)})
		}
		clear(p) // emit must finish persistence before the preview is retired
	}
	flush := func() { flushWithStatus("completed", "segment_end") }
	addDelta := func(kind, text string) {
		if text == "" {
			return
		}
		buffer.mu.Lock()
		needsFlush := buffer.kind != "" && buffer.kind != kind
		buffer.mu.Unlock()
		if needsFlush {
			flush()
		}
		buffer.add(kind, text)
	}
	if onPreview != nil {
		pump := time.NewTicker(previewInterval)
		done, stopped := make(chan struct{}), make(chan struct{})
		defer func() {
			pump.Stop()
			close(done)
			<-stopped // no callback may outlive this run or resurrect its draft
		}()
		go func() {
			defer close(stopped)
			for {
				select {
				case <-done:
					return
				case <-pump.C:
					buffer.publish(buffer.snapshot())
				}
			}
		}()
	}
	lastTool := &runTrace{startedAt: time.Now()}
	var lastUsage *llm.Usage

	var finalText string
	var rerr error
	for ev, err := range s.Prompt(ctx, input) {
		if err != nil {
			status, why := streamTerminalStatus(ctx, reason, err)
			flushWithStatus(status, why)
			if ctx.Err() != nil { // engine/user cancellation, not a provider failure
				sum, detail := terminalText(ctx, &harness.Terminal{Reason: reason, Err: ctx.Err()}, lastTool)
				rec(activityWithUsage(db.Activity{Kind: "result", Summary: firstLine(sum, 400), Detail: detail,
					Metadata: streamItemMetadata(uuid.NewString(), status, why)}, lastUsage))
				return finalText, reason, ctx.Err()
			}
			rec(activityWithUsage(db.Activity{Kind: "result", IsError: true, Summary: "执行出错: " + err.Error(), Detail: err.Error(),
				Metadata: streamItemMetadata(uuid.NewString(), status, why)}, lastUsage))
			return finalText, reason, err
		}
		switch ev.Kind {
		case harness.KindToolUse:
			if ev.ToolUse == nil {
				continue
			}
			flush()
			toolNames[ev.ToolUse.ID] = ev.ToolUse.Name
			in := string(ev.ToolUse.Input)
			lastTool.start(ev.ToolUse.ID, ev.ToolUse.Name, in)
			auditTrace.Start(ev.ToolUse.ID, ev.ToolUse.Name, ev.ToolUse.Input)
			rec(db.Activity{Kind: "tool_use", Tool: ev.ToolUse.Name, ToolUseID: ev.ToolUse.ID,
				Summary: ev.ToolUse.Name + " " + firstLine(in, 200), Detail: in})
		case harness.KindToolResult:
			if ev.ToolResult == nil {
				continue
			}
			flush()
			out := blocksText(ev.ToolResult.Content)
			lastTool.done(ev.ToolResult.ToolUseID)
			auditTrace.Complete(ev.ToolResult.ToolUseID, out, ev.ToolResult.IsError)
			rec(db.Activity{Kind: "tool_result", Tool: toolNames[ev.ToolResult.ToolUseID], ToolUseID: ev.ToolResult.ToolUseID,
				IsError: ev.ToolResult.IsError, Summary: firstLine(out, 200), Detail: out})
		case harness.KindText:
			addDelta("text", ev.Text)
		case harness.KindThinking:
			addDelta("thinking", ev.Text)
		case harness.KindUsage:
			// live cumulative token usage (per model turn). Emitted as a non-rendered
			// "usage" activity carrying only the token fields; the UI uses the latest
			// one for a running session's live token count. Don't flush() here — the
			// buffered final-answer text must stay for the KindResult de-dup.
			if ev.Usage != nil {
				u := *ev.Usage
				lastUsage = &u
				rec(db.Activity{Kind: "usage",
					InputTokens: &u.InputTokens, OutputTokens: &u.OutputTokens,
					CacheReadTokens: &u.CacheReadTokens, CacheWriteTokens: &u.CacheWriteTokens})
			}
		case harness.KindResult:
			if ev.Terminal != nil {
				if ev.Terminal.Reason != harness.ReasonAbortedStreaming {
					sidequestion.Finish(ctx, ev.Terminal.Messages)
				}
				finalText = ev.Terminal.Text
				reason = ev.Terminal.Reason
				status, why := streamTerminalStatus(ctx, reason, ev.Terminal.Err)
				// Transfer the final text's identity to the result, retaining the old
				// one-row result/detail behaviour. Do not clear until rec returns.
				buffer.mu.Lock()
				isFinalText := buffer.kind == "text" && strings.TrimSpace(buffer.text.String()) == strings.TrimSpace(ev.Terminal.Text)
				buffer.mu.Unlock()
				var finalPreview StreamPreview
				if isFinalText {
					finalPreview = buffer.detach()
				} else {
					flushWithStatus(status, why)
				}
				sum, detail := ev.Terminal.Text, ev.Terminal.Text
				if sum == "" || ev.Terminal.Reason == harness.ReasonAbortedTools || ev.Terminal.Reason == harness.ReasonAbortedStreaming {
					sum, detail = terminalText(ctx, ev.Terminal, lastTool)
				}
				u := ev.Terminal.Usage // cumulative token usage for this session
				itemID := finalPreview.ItemID
				if itemID == "" {
					itemID = uuid.NewString()
				}
				rec(db.Activity{Kind: "result", IsError: ev.Terminal.Err != nil,
					Summary: firstLine(sum, 400), Detail: detail,
					Metadata:    streamItemMetadata(itemID, status, why),
					InputTokens: &u.InputTokens, OutputTokens: &u.OutputTokens,
					CacheReadTokens: &u.CacheReadTokens, CacheWriteTokens: &u.CacheWriteTokens})
				clear(finalPreview)
				if ev.Terminal.Err != nil {
					rerr = ev.Terminal.Err
				}
			}
		}
	}
	status, why := streamTerminalStatus(ctx, reason, rerr)
	flushWithStatus(status, why) // safety if the stream ended without KindResult
	return finalText, reason, rerr
}

func activityWithUsage(activity db.Activity, usage *llm.Usage) db.Activity {
	if usage == nil {
		return activity
	}
	u := *usage
	activity.InputTokens = &u.InputTokens
	activity.OutputTokens = &u.OutputTokens
	activity.CacheReadTokens = &u.CacheReadTokens
	activity.CacheWriteTokens = &u.CacheWriteTokens
	return activity
}

// blocksText concatenates the text of a tool-result's content blocks.
func blocksText(blocks []llm.ContentBlock) string {
	var b strings.Builder
	for _, bl := range blocks {
		if bl.Type == llm.BlockText && bl.Text != "" {
			if b.Len() > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(bl.Text)
		}
	}
	return b.String()
}

// firstLine returns a single-line, rune-capped preview for the summary column.
func firstLine(s string, max int) string {
	s = strings.TrimSpace(s)
	if before, _, found := strings.Cut(s, "\n"); found {
		s = before
	}
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max]) + "…"
	}
	return s
}

// Preserve the recorded session's visible messages, excluding thinking blocks.
// This is audit context; the judge receives only bounded, paired execution
// evidence selected from it, never assistant prose or thinking blocks.
func approvalHistory(messages []llm.Message) []db.InterceptContextEntry {
	var entries []db.InterceptContextEntry
	for _, message := range messages {
		for _, block := range message.Content {
			entry := db.InterceptContextEntry{Kind: string(message.Role)}
			switch block.Type {
			case llm.BlockText:
				entry.Text = block.Text
			case llm.BlockToolUse:
				entry.Kind, entry.Tool, entry.ToolUseID, entry.Text = "tool_use", block.Name, block.ID, string(block.Input)
			case llm.BlockToolResult:
				entry.Kind, entry.ToolUseID, entry.Text, entry.IsError = "tool_result", block.ToolUseID, blocksText(block.Content), block.IsError
			default:
				continue
			}
			entries = append(entries, entry)
		}
	}
	return entries
}
