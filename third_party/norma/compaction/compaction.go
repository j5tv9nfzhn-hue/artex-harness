// Modified for the independent artex-harness Norma core (2026-12-12).
// Original Norma portions: Apache-2.0; derived distribution: AGPL-3.0. See NOTICE.

// Package compaction keeps a conversation within a model's context window using
// three mechanisms aligned 1:1 with claude-code (see docs/COMPACTION-SPEC-3.md):
//
//   - MicroCompact — clear stale COMPACTABLE tool-result bodies (non-destructive:
//     the result can be re-read). Keeps the most recent N compactable results and
//     clears the rest.
//   - AutoCompact  — summarize the working head behind a compact boundary at the
//     token threshold (or predictively). Non-destructive: the full history is
//     retained in the message array; only messages after the last boundary are
//     sent to the model (llm.MessagesForAPI).
//   - Reactive     — on a prompt-too-long (413) error, force one AutoCompact and
//     retry. It reuses AutoCompact; it is not a separate algorithm.
//
// Snip and Context-Collapse are intentionally absent: snip's removal decision can
// only come from a model tool / user command (no automatic trigger), and
// context-collapse is disabled by default in claude-code. Thresholds are derived
// from the model's context window (minus a summary reservation and a buffer),
// with a predictive pre-request check. Token counts prefer the previous model
// response's input_tokens and otherwise fall back to a 4/3-scaled per-block
// length estimate.
package compaction

import (
	"context"
	"log"
	"os"
	"sort"
	"strings"

	"github.com/j5tv9nfzhn-hue/norma/llm"
)

// Summarizer condenses messages into a digest. Injected so the host controls
// which model summarizes (and so tests can mock).
type Summarizer func(ctx context.Context, msgs []llm.Message) (string, error)

// Config tunes the compactor.
type Config struct {
	// ContextWindow is the model's total context window in tokens (default 200000).
	ContextWindow int
	// MaxOutputTokens is the model's max output capability; the summary reservation
	// is min(MaxOutputTokens, 20000) (default 8000).
	MaxOutputTokens int
	// KeepRecent is the number of recent messages AutoCompact always preserves as
	// the un-summarized tail (default 8). MicroCompact uses its own microKeepRecent.
	KeepRecent int
	// OnCompact, when set, is called after the history ACTUALLY changed: kind is
	// "micro" (stale tool results cleared) or "auto" (head summarized), preTokens is
	// the gate count that triggered it. A host can turn this into an audit row, so
	// "a compaction happened" is observed rather than inferred from token deltas —
	// the two are not the same thing when a new turn also resets the count.
	OnCompact func(kind string, preTokens int)
	// PostCompact, when set, is called after a compaction that actually changed
	// history and returns extra messages inserted AFTER the summary (and any
	// re-injected skills) but BEFORE the preserved recent tail. Hosts use it to
	// re-surface a working set whose verbatim contents the prose summary cannot
	// preserve (current todo plan, recently read/written files). Messages must be
	// self-contained text/user messages with no tool_use/tool_result blocks.
	PostCompact func() []llm.Message
	// AutoRatio / MicroRatio express the two gates as fractions of the EFFECTIVE
	// window instead of "window minus a fixed buffer".
	//
	// Why ratios: a fixed 13K buffer is 40% of a 32K window and 1.3% of a 1M one, so
	// the same code triggered at wildly different points. The harness here runs
	// pentest work, where tool output arrives in bursts and the durable knowledge
	// (assets/facts/findings) already lives in the graph rather than in the
	// transcript — so compacting early costs little and running out of window
	// mid-exploit costs a lot. Defaults: auto 0.7, micro 0.5.
	AutoRatio  float64
	MicroRatio float64
}

func (c *Config) defaults() {
	if c.ContextWindow == 0 {
		c.ContextWindow = 200000
	}
	if c.MaxOutputTokens == 0 {
		c.MaxOutputTokens = 8000
	}
	if c.KeepRecent == 0 {
		c.KeepRecent = 8
	}
	if c.AutoRatio <= 0 || c.AutoRatio >= 1 {
		c.AutoRatio = 0.7
	}
	if c.MicroRatio <= 0 || c.MicroRatio >= c.AutoRatio {
		c.MicroRatio = 0.5
	}
}

// compactableTools — tools whose results MicroCompact may clear. Mirrors
// claude-code COMPACTABLE_TOOLS (file read, shell, grep/glob, web, edit/write);
// deliberately excludes LS/MultiEdit/NotebookEdit.
var compactableTools = map[string]bool{
	"Read": true, "Bash": true, "Grep": true, "Glob": true,
	"WebFetch": true, "WebSearch": true, "Edit": true, "Write": true,
}

const (
	microClearedMessage   = "[Old tool result content cleared]" // == claude-code TIME_BASED_MC_CLEARED_MESSAGE
	microKeepRecent       = 5                                   // == claude-code KEEP_RECENT (compactable results kept)
	toolResultGrowthGuess = 15000                               // == claude-code TOOL_RESULT_GROWTH_ESTIMATE
	maxAutoCompactFails   = 3                                   // == claude-code MAX_CONSECUTIVE_AUTOCOMPACT_FAILURES
)

// Compactor applies the strategy. Construct with New.
type Compactor struct {
	cfg       Config
	summarize Summarizer
	failures  int
	tripped   bool
}

// New builds a Compactor. summarize may be nil to disable AutoCompact.
func New(cfg Config, summarize Summarizer) *Compactor {
	cfg.defaults()
	return &Compactor{cfg: cfg, summarize: summarize}
}

// --- threshold math ---

// reservedForSummary is min(model max output, 20000). MaxOutputTokens stands in
// for the model's output capability; 0 (unset) reserves the full 20000.
func (c *Compactor) reservedForSummary() int {
	r := c.cfg.MaxOutputTokens
	if r > 20000 || r == 0 {
		r = 20000
	}
	return r
}

// effectiveWindow is the window actually available for live history: the model's
// context minus room reserved for the summary request and the reply.
//
// It never drops below half the configured window. Without that floor a small
// profile breaks the arithmetic completely: at ContextWindow=32000 the 20000-token
// summary reserve leaves 12000, the default 13000 buffer then pushes
// autoThreshold to -1000, and the compactor spends the whole run "over threshold"
// while there is nothing it can usefully compact — measured on a real run, the
// request grew to 103010 tokens against a 32000-token window with zero
// compactions. Half the window is small enough that compaction still fires well
// before the provider's hard limit.
func (c *Compactor) effectiveWindow() int {
	w := c.cfg.ContextWindow - c.reservedForSummary()
	if floor := c.cfg.ContextWindow / 2; w < floor {
		return floor
	}
	return w
}

// buffer tiers off the EFFECTIVE window (== claude-code getAutocompactBufferTokens).
// Capped at a quarter of that window for the same reason as the floor above: a
// buffer larger than the window inverts the threshold.
func (c *Compactor) buffer() int {
	ew := c.effectiveWindow()
	var buf int
	switch {
	case ew >= 800000:
		buf = 50000
	case ew >= 400000:
		buf = 30000
	default:
		buf = 13000
	}
	if cap := ew / 4; buf > cap {
		return cap
	}
	return buf
}
func (c *Compactor) notify(kind string, preTokens int) {
	if c.cfg.OnCompact != nil {
		c.cfg.OnCompact(kind, preTokens)
	}
}

// autoThreshold is the summarization gate: AutoRatio of the live window, but never
// past (window − buffer). The buffer stays as the backstop for a caller that lifts
// the ratio close to 1; it is no longer the primary knob.
func (c *Compactor) autoThreshold() int {
	ew := c.effectiveWindow()
	ratio := c.cfg.AutoRatio
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.7
	}
	byRatio := int(float64(ew) * ratio)
	if cap := ew - c.buffer(); byRatio > cap {
		return cap
	}
	return byRatio
}

// microThreshold clears stale tool results long before summarizing. In pentest runs
// most tokens are scanner output whose full text already sits on disk, so this tier
// is where a long run should be absorbed — reaching the summarizer at all should be
// the exception, not the routine.
func (c *Compactor) microThreshold() int {
	ratio := c.cfg.MicroRatio
	if ratio <= 0 || ratio >= 1 {
		ratio = 0.5
	}
	return int(float64(c.effectiveWindow()) * ratio)
}

// maxTurnGrowth == claude-code estimateMaxTurnGrowth: min(maxOutput,20000)+15000.
func (c *Compactor) maxTurnGrowth() int { return c.reservedForSummary() + toolResultGrowthGuess }
func (c *Compactor) predictiveOver(tok int) bool {
	return tok+c.maxTurnGrowth() > c.effectiveWindow()
}

// count returns the token count of the API view (post-boundary). When
// lastInputTokens > 0 (the total token size the previous model response
// reported), it is preferred over local estimation — mirroring claude-code's
// tokenCountWithEstimation. After a working-set mutation, callers pass 0 to force
// a fresh per-block estimate.
// count is deliberately the LARGER of the two numbers available: the token count
// the previous response reported, and a local estimate of the working set.
//
// Taking the reported number alone is what let a real HARNESS run sail past its
// window: the reported figure lagged the working set (the same turn reported 14027
// while the request it was gating measured 28578, and by the sixth file 61032), so
// the gate never opened and nothing was ever compacted. Over-estimating costs an
// early, cheap summary; under-estimating costs a prompt-too-long failure.
func (c *Compactor) count(msgs []llm.Message, lastInputTokens int) int {
	est := EstimateTokens(llm.MessagesForAPI(msgs)) * 4 / 3
	if lastInputTokens > est {
		return lastInputTokens
	}
	return est
}

// EstimateTokens approximates the token footprint of messages (~4 chars/token),
// counting each block by type (text, thinking text, tool_use name+input, and
// nested tool_result content). Mirrors claude-code roughTokenCountEstimation
// (without the 4/3 scale, which count applies).
func EstimateTokens(msgs []llm.Message) int {
	chars := 0
	for _, m := range msgs {
		for _, b := range m.Content {
			chars += blockChars(b)
		}
	}
	return chars / 4
}

// blockChars is the per-block character footprint. A Norma ContentBlock has no
// image/document type; if one is added, its fixed 2000-token cost (claude-code
// IMAGE_MAX_TOKEN_SIZE) would be added here.
func blockChars(b llm.ContentBlock) int {
	switch b.Type {
	case llm.BlockText:
		return len(b.Text)
	case llm.BlockThinking:
		return len(b.Thinking)
	case llm.BlockToolUse:
		return len(b.Name) + len(b.Input)
	case llm.BlockToolResult:
		n := 0
		for _, cb := range b.Content {
			n += blockChars(cb)
		}
		return n
	default:
		return len(b.Text)
	}
}

// Pre conditions the history before a model request: MicroCompact to clear stale
// tool results, then AutoCompact at the threshold (or predictively). Both are
// non-destructive. lastInputTokens is the previous response's total token size
// (0 if none yet), used as the initial gate count.
func (c *Compactor) Pre(ctx context.Context, msgs []llm.Message, lastInputTokens int) []llm.Message {
	if c.cfg.ContextWindow <= 0 {
		return msgs
	}
	tok := c.count(msgs, lastInputTokens)
	if debugOn() {
		logDebug("Pre window=%d eff=%d micro=%d auto=%d tok=%d msgs=%d", c.cfg.ContextWindow, c.effectiveWindow(), c.microThreshold(), c.autoThreshold(), tok, len(msgs))
	}
	if tok <= c.microThreshold() {
		return msgs
	}
	// MicroCompact: clear old COMPACTABLE tool results (non-destructive). Only
	// re-estimate when it actually changed the array; otherwise the gate count
	// (which prefers the accurate last-response size) still holds.
	if out, changed := c.microCompact(msgs); changed {
		msgs = out
		c.notify("micro", tok)
		tok = c.count(msgs, 0)
	}
	// AutoCompact: at the threshold, or predictively if the next turn would overflow.
	if tok >= c.autoThreshold() || c.predictiveOver(tok) {
		if out, ok := c.autoCompact(ctx, msgs, tok, "auto"); ok {
			msgs = out
			c.notify("auto", tok)
		}
	}
	return msgs
}

// Reactive force-compacts after a prompt-too-long error by running one
// AutoCompact (mirrors claude-code tryReactiveCompact, which only summarizes —
// no micro/collapse/snip cascade). Returns whether the API view shrank.
func (c *Compactor) Reactive(ctx context.Context, msgs []llm.Message) ([]llm.Message, bool) {
	before := c.count(msgs, 0)
	if out, ok := c.autoCompact(ctx, msgs, before, "reactive"); ok {
		return out, c.count(out, 0) < before
	}
	return msgs, false
}

// IsOverflow is the method form (satisfies the harness Compactor interface).
func (c *Compactor) IsOverflow(err error) bool { return IsOverflow(err) }

// IsOverflow reports whether err is a context-length / prompt-too-long failure.
func IsOverflow(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "too long") || strings.Contains(s, "context length") ||
		strings.Contains(s, "context_length") || strings.Contains(s, "maximum context") ||
		strings.Contains(s, "status 413")
}

// --- working-set geometry ---

// workingBounds returns [start, tailStart): start is just after the last
// boundary marker (0 if none); tailStart is where the preserved recent tail
// begins. Messages in [start, tailStart) are eligible for summary.
func (c *Compactor) workingBounds(msgs []llm.Message) (start, tailStart int) {
	start = llm.LastBoundaryIndex(msgs) + 1
	tailStart = max(lastNNonMarkerStart(msgs, c.cfg.KeepRecent), start)
	return
}

func lastNNonMarkerStart(msgs []llm.Message, keep int) int {
	count, i := 0, len(msgs)
	for i > 0 && count < keep {
		i--
		if !llm.IsBoundaryMarker(msgs[i]) {
			count++
		}
	}
	return i
}

// --- MicroCompact: keep the most recent N compactable results, clear the rest ---

// microCompact clears the bodies of all COMPACTABLE tool results except the most
// recent microKeepRecent, returning the (possibly new) message slice and whether
// anything changed. It is non-destructive: a cleared result can be re-read.
func (c *Compactor) microCompact(msgs []llm.Message) ([]llm.Message, bool) {
	// Collect compactable tool_use ids in encounter order.
	var ids []string
	for _, m := range msgs {
		for _, b := range m.Content {
			if b.Type == llm.BlockToolUse && compactableTools[b.Name] {
				ids = append(ids, b.ID)
			}
		}
	}
	if len(ids) <= microKeepRecent {
		return msgs, false // nothing old enough to clear
	}
	clearSet := make(map[string]bool, len(ids)-microKeepRecent)
	for _, id := range ids[:len(ids)-microKeepRecent] {
		clearSet[id] = true
	}
	changed := false
	out := append([]llm.Message(nil), msgs...)
	for i := range out {
		var nc []llm.ContentBlock
		for j, b := range out[i].Content {
			if b.Type == llm.BlockToolResult && clearSet[b.ToolUseID] && !isCleared(b.Content) {
				if nc == nil {
					nc = append([]llm.ContentBlock(nil), out[i].Content...)
				}
				nc[j].Content = []llm.ContentBlock{llm.TextBlock(microClearedMessage)}
				changed = true
			}
		}
		if nc != nil {
			out[i].Content = nc
		}
	}
	if !changed {
		return msgs, false
	}
	return out, true
}

func isCleared(blocks []llm.ContentBlock) bool {
	return len(blocks) == 1 && blocks[0].Type == llm.BlockText && blocks[0].Text == microClearedMessage
}

// --- AutoCompact: non-destructive boundary + summary ---

func (c *Compactor) autoCompact(ctx context.Context, msgs []llm.Message, preTok int, trigger string) ([]llm.Message, bool) {
	if c.summarize == nil || c.tripped {
		return msgs, false
	}
	start, tailStart := c.workingBounds(msgs)
	if tailStart <= start {
		return msgs, false
	}
	toSummarize := contentOnly(msgs[start:tailStart])
	if len(toSummarize) == 0 {
		return msgs, false
	}
	summary, err := c.summarize(ctx, toSummarize)
	if err != nil {
		c.failures++
		if c.failures >= maxAutoCompactFails {
			c.tripped = true
		}
		return msgs, false
	}
	c.failures = 0

	// Skill instructions in the summarized head are lossy in the prose summary, so
	// re-inject the latest invocation of each skill verbatim just after the summary
	// (post-boundary → sent to the model). Retained history keeps the originals; we
	// only re-surface skills that fell behind the new boundary.
	reinjected := reinjectSkills(msgs, tailStart)
	// Host working-set reinjection: the summary preserves decisions, not the
	// verbatim contents of files the model is actively using. Optional, bounded
	// by the host, and inserted before the tail so the API view starts with
	// summary → skills → working set → recent history.
	var extra []llm.Message
	if c.cfg.PostCompact != nil {
		extra = c.cfg.PostCompact()
	}
	boundary := llm.BoundaryMessage(llm.BoundaryMeta{
		Trigger:            trigger,
		PreTokens:          preTok,
		MessagesSummarized: len(toSummarize),
		ActiveSkills:       skillNames(reinjected),
	})
	summaryMsg := llm.Message{Role: llm.RoleUser, Content: []llm.ContentBlock{
		llm.TextBlock(compactContinuationPreamble + summary),
	}}
	// Retain everything before tailStart (non-destructive); insert the new
	// boundary + summary (+ re-injected skills / host working set) just before
	// the preserved recent tail.
	out := make([]llm.Message, 0, len(msgs)+2+len(reinjected)+len(extra))
	out = append(out, msgs[:tailStart]...)
	out = append(out, boundary, summaryMsg)
	out = append(out, reinjected...)
	out = append(out, extra...)
	out = append(out, msgs[tailStart:]...)
	return out, true
}

// compactContinuationPreamble prefixes the inserted summary message, mirroring
// claude-code getCompactUserSummaryMessage. formatCompactSummary already prefixes
// the digest with "Summary:\n".
const compactContinuationPreamble = "This session is being continued from a previous conversation that ran out of context. The conversation is summarized below:\n\n"

// Skill re-injection budget: per-skill and total token caps for verbatim skill
// instructions re-surfaced after a compaction boundary (mirrors claude-code's
// 5K/25K policy). Most-recently-invoked skills win when the total is exceeded.
const (
	maxSkillReinjectTokens      = 5000
	maxSkillReinjectTotalTokens = 25000
)

// skillNames returns the invoked-skill names of the given re-injected messages.
func skillNames(msgs []llm.Message) []string {
	var out []string
	for _, m := range msgs {
		if name, ok := llm.SkillInvocationName(m); ok {
			out = append(out, name)
		}
	}
	return out
}

// reinjectSkills finds the latest invocation of each skill in the history behind
// the new boundary (msgs[:tailStart]) and returns copies to place after the
// summary, newest-first under budget, restored to chronological order. A skill
// whose latest invocation is already in the preserved tail (index >= tailStart)
// is skipped — it is still in the model's view.
func reinjectSkills(msgs []llm.Message, tailStart int) []llm.Message {
	type entry struct {
		msg llm.Message
		idx int
	}
	latest := map[string]*entry{}
	var order []string
	for i, m := range msgs {
		name, ok := llm.SkillInvocationName(m)
		if !ok {
			continue
		}
		if e, seen := latest[name]; seen {
			e.msg, e.idx = m, i
		} else {
			latest[name] = &entry{msg: m, idx: i}
			order = append(order, name)
		}
	}
	if len(latest) == 0 {
		return nil
	}
	// Candidates whose latest invocation fell behind the boundary, newest-first.
	var cands []*entry
	for _, name := range order {
		if e := latest[name]; e.idx < tailStart {
			cands = append(cands, e)
		}
	}
	sort.Slice(cands, func(a, b int) bool { return cands[a].idx > cands[b].idx })

	kept := make([]*entry, 0, len(cands))
	total := 0
	for _, e := range cands {
		m := llm.TruncateSkillMessage(e.msg, maxSkillReinjectTokens*4)
		t := EstimateTokens([]llm.Message{m})
		if total+t > maxSkillReinjectTotalTokens {
			continue // drop this one; a smaller, older skill may still fit
		}
		total += t
		kept = append(kept, &entry{msg: m, idx: e.idx})
	}
	if len(kept) == 0 {
		return nil
	}
	sort.Slice(kept, func(a, b int) bool { return kept[a].idx < kept[b].idx })
	out := make([]llm.Message, 0, len(kept))
	for _, e := range kept {
		out = append(out, e.msg)
	}
	return out
}

func contentOnly(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, 0, len(msgs))
	for _, m := range msgs {
		if !llm.IsBoundaryMarker(m) {
			out = append(out, m)
		}
	}
	return out
}

// debugOn mirrors harness.compactDebug for the compactor's own trace.
func debugOn() bool { return os.Getenv("HARNESS_DEBUG_COMPACT") == "1" }

func logDebug(format string, args ...any) { log.Printf("[compact] "+format, args...) }
