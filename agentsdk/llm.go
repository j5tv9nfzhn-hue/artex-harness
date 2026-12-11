// Package agentsdk 是本项目自有的 Agent SDK 抽象层（ADR-0006）：消息模型、
// Provider 接口与流事件全部是宿主自有类型，不再直接引用 vendored norma 的
// llm 包。norma-backed 实现住在 agentsdk/normabackend（唯一允许 import
// norma/llm 的宿主包），未来替换为其它 Agent SDK 时只需换适配器。
//
// 类型形状刻意与 norma llm 保持同构（含 JSON 字段名），使迁移是机械的、且
// transcript/sidequestion 快照等已落盘 JSON 不需要数据迁移。
package agentsdk

import (
	"context"
	"encoding/json"
	"iter"
	"net/http"
	"strings"
	"time"
)

// Role identifies the author of a message.
type Role string

const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// BlockType enumerates the kinds of content a message block may carry.
type BlockType string

const (
	BlockText       BlockType = "text"
	BlockThinking   BlockType = "thinking"
	BlockToolUse    BlockType = "tool_use"
	BlockToolResult BlockType = "tool_result"
	// BlockCompactBoundary marks a compaction boundary message (see BoundaryMessage).
	BlockCompactBoundary BlockType = "compact_boundary"
)

// ContentBlock is one piece of message content (Anthropic union shape).
type ContentBlock struct {
	Type BlockType `json:"type"`

	Text string `json:"text,omitempty"`

	Thinking  string `json:"thinking,omitempty"`
	Signature string `json:"signature,omitempty"`

	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Input json.RawMessage `json:"input,omitempty"`

	ToolUseID string         `json:"tool_use_id,omitempty"`
	Content   []ContentBlock `json:"content,omitempty"`
	IsError   bool           `json:"is_error,omitempty"`
}

// TextBlock builds a text content block.
func TextBlock(s string) ContentBlock { return ContentBlock{Type: BlockText, Text: s} }

// ToolResultText builds a tool_result block carrying a single text block.
func ToolResultText(toolUseID, text string, isError bool) ContentBlock {
	return ContentBlock{
		Type:      BlockToolResult,
		ToolUseID: toolUseID,
		Content:   []ContentBlock{TextBlock(text)},
		IsError:   isError,
	}
}

// Message is a single conversation turn.
type Message struct {
	Role    Role           `json:"role"`
	Content []ContentBlock `json:"content"`
}

// UserText builds a user message with one text block.
func UserText(s string) Message {
	return Message{Role: RoleUser, Content: []ContentBlock{TextBlock(s)}}
}

// ToolUses returns the tool_use blocks of a message.
func (m Message) ToolUses() []ContentBlock {
	var out []ContentBlock
	for _, b := range m.Content {
		if b.Type == BlockToolUse {
			out = append(out, b)
		}
	}
	return out
}

// Text concatenates all text blocks of a message.
func (m Message) Text() string {
	var s string
	for _, b := range m.Content {
		if b.Type == BlockText {
			s += b.Text
		}
	}
	return s
}

// Usage reports token accounting, including prompt-cache tokens.
type Usage struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	CacheReadTokens  int `json:"cache_read_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
}

// Add accumulates token counts from another Usage.
func (u *Usage) Add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
	u.CacheReadTokens += o.CacheReadTokens
	u.CacheWriteTokens += o.CacheWriteTokens
}

// ToolSchema is a tool definition exposed to the model.
type ToolSchema struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

// CompletionRequest is a single, provider-neutral model invocation.
type CompletionRequest struct {
	System          []string
	DynamicBoundary int
	Messages        []Message
	Tools           []ToolSchema
	MaxTokens       int
	Temperature     *float64
	Stop            []string
	Thinking        string
}

// StreamEventType enumerates the normalized streaming events.
type StreamEventType string

const (
	SEMessageStart      StreamEventType = "message_start"
	SETextDelta         StreamEventType = "text_delta"
	SEThinkingDelta     StreamEventType = "thinking_delta"
	SEThinkingSignature StreamEventType = "thinking_signature"
	SEToolUseStart      StreamEventType = "tool_use_start"
	SEToolInputJSON     StreamEventType = "tool_input_delta"
	SEMessageDelta      StreamEventType = "message_delta"
	SEMessageStop       StreamEventType = "message_stop"
)

// StreamEvent is one normalized model-level streaming event.
type StreamEvent struct {
	Type       StreamEventType
	Text       string
	ToolID     string
	ToolName   string
	ToolIndex  int // which parallel tool call a start/input fragment belongs to
	StopReason string
	Usage      Usage
}

// Format selects the wire protocol of a Provider.
type Format string

const (
	FormatAnthropic          Format = "anthropic"
	FormatOpenAI             Format = "openai"
	FormatOpenAIResponses    Format = "openai-responses"
	MaxTokensFieldCompletion        = "max_completion_tokens"
)

// RateLimit caps request rate shared across callers of one provider.
type RateLimit struct {
	PerSecond float64
	PerMinute float64
}

// ProviderConfig configures the built-in providers behind the SDK seam.
// Field-for-field mirror of the eventual backend config (see normabackend).
type ProviderConfig struct {
	Format     Format
	BaseURL    string
	APIKey     string
	Model      string
	APIVersion string
	HTTPClient *http.Client
	Proxy      string

	MaxRetries    int
	RetryInterval time.Duration

	EmptyResponseRetries  int
	EmptyResponseInterval time.Duration

	RateLimit *RateLimit

	ThinkingType    string
	ReasoningEffort string
	MaxTokensField  string
}

// Provider produces completions, streamed or single-shot.
type Provider interface {
	Stream(ctx context.Context, req CompletionRequest) iter.Seq2[StreamEvent, error]
	Complete(ctx context.Context, req CompletionRequest) (Message, string, Usage, error)
}

// Accumulator reassembles a complete assistant Message from stream events.
type Accumulator struct {
	blocks     []ContentBlock
	toolInputs []*strings.Builder
	// toolByIndex/lastTool keep parallel tool arguments with their own call;
	// appending to the last builder corrupts a response that starts several
	// calls together or interleaves their fragments.
	toolByIndex map[int]*strings.Builder
	lastTool    *strings.Builder
	textBuf     *strings.Builder
	thinkBuf    *strings.Builder
	thinkSig    string
	StopReason  string
	Usage       Usage
}

// NewAccumulator returns an empty Accumulator.
func NewAccumulator() *Accumulator { return &Accumulator{} }

// Add folds one event into the accumulator.
func (a *Accumulator) Add(ev StreamEvent) {
	switch ev.Type {
	case SEMessageStart:
		a.Usage.Add(ev.Usage)
	case SETextDelta:
		if a.textBuf == nil {
			a.flushThinking()
			a.textBuf = &strings.Builder{}
		}
		a.textBuf.WriteString(ev.Text)
	case SEThinkingDelta:
		if a.thinkBuf == nil {
			a.flushText()
			a.thinkBuf = &strings.Builder{}
		}
		a.thinkBuf.WriteString(ev.Text)
	case SEThinkingSignature:
		a.thinkSig = ev.Text
	case SEToolUseStart:
		a.flushText()
		a.flushThinking()
		a.blocks = append(a.blocks, ContentBlock{Type: BlockToolUse, ID: ev.ToolID, Name: ev.ToolName})
		b := &strings.Builder{}
		a.toolInputs = append(a.toolInputs, b)
		if a.toolByIndex == nil {
			a.toolByIndex = map[int]*strings.Builder{}
		}
		a.toolByIndex[ev.ToolIndex] = b
		a.lastTool = b
	case SEToolInputJSON:
		if b := a.toolByIndex[ev.ToolIndex]; b != nil {
			b.WriteString(ev.Text)
		} else if a.lastTool != nil {
			a.lastTool.WriteString(ev.Text)
		}
	case SEMessageDelta:
		if ev.StopReason != "" {
			a.StopReason = ev.StopReason
		}
		a.Usage.Add(ev.Usage)
	case SEMessageStop:
		a.flushText()
		a.flushThinking()
	}
}

func (a *Accumulator) flushText() {
	if a.textBuf != nil {
		if s := a.textBuf.String(); s != "" {
			a.blocks = append(a.blocks, TextBlock(s))
		}
		a.textBuf = nil
	}
}

func (a *Accumulator) flushThinking() {
	if a.thinkBuf != nil {
		if s := a.thinkBuf.String(); s != "" {
			a.blocks = append(a.blocks, ContentBlock{
				Type:      BlockThinking,
				Thinking:  s,
				Signature: a.thinkSig,
			})
		}
		a.thinkBuf = nil
		a.thinkSig = ""
	}
}

// Message finalizes and returns the assembled assistant message. Partial tool
// inputs are validated; malformed JSON falls back to "{}".
func (a *Accumulator) Message() Message {
	a.flushText()
	a.flushThinking()
	ti := 0
	out := make([]ContentBlock, len(a.blocks))
	for i, b := range a.blocks {
		if b.Type == BlockToolUse {
			raw := strings.TrimSpace(a.toolInputs[ti].String())
			ti++
			if raw == "" || !json.Valid([]byte(raw)) {
				raw = "{}"
			}
			b.Input = json.RawMessage(raw)
		}
		out[i] = b
	}
	return Message{Role: RoleAssistant, Content: out}
}

// BoundaryMeta is the structured payload of a compact boundary.
type BoundaryMeta struct {
	Trigger            string   `json:"trigger,omitempty"`
	PreTokens          int      `json:"pre_tokens"`
	MessagesSummarized int      `json:"messages_summarized,omitempty"`
	ActiveSkills       []string `json:"active_skills,omitempty"`
}

// BoundaryMessage builds a compact-boundary marker carrying its metadata.
func BoundaryMessage(meta BoundaryMeta) Message {
	payload, _ := json.Marshal(meta)
	return Message{Role: RoleUser, Content: []ContentBlock{{
		Type:  BlockCompactBoundary,
		Input: payload,
	}}}
}

// ParseBoundaryMeta extracts the metadata from a boundary marker.
func ParseBoundaryMeta(m Message) (BoundaryMeta, bool) {
	if !IsBoundaryMarker(m) {
		return BoundaryMeta{}, false
	}
	raw := m.Content[0].Input
	var meta BoundaryMeta
	if err := json.Unmarshal(raw, &meta); err == nil {
		return meta, true
	}
	var pre int
	if err := json.Unmarshal(raw, &pre); err == nil {
		return BoundaryMeta{PreTokens: pre}, true
	}
	return BoundaryMeta{}, true
}

// IsBoundaryMarker reports whether m is a compact-boundary marker.
func IsBoundaryMarker(m Message) bool {
	return len(m.Content) == 1 && m.Content[0].Type == BlockCompactBoundary
}

// LastBoundaryIndex returns the index of the last boundary marker, or -1.
func LastBoundaryIndex(msgs []Message) int {
	for i := len(msgs) - 1; i >= 0; i-- {
		if IsBoundaryMarker(msgs[i]) {
			return i
		}
	}
	return -1
}

// MessagesAfterBoundary returns the slice from the last boundary marker onward.
func MessagesAfterBoundary(msgs []Message) []Message {
	i := LastBoundaryIndex(msgs)
	if i < 0 {
		return msgs
	}
	return msgs[i:]
}

// MessagesForAPI returns the messages actually sent to the model: the working
// set after the last boundary, markers stripped, unpaired tool blocks dropped.
func MessagesForAPI(msgs []Message) []Message {
	working := MessagesAfterBoundary(msgs)
	out := make([]Message, 0, len(working))
	for _, m := range working {
		if IsBoundaryMarker(m) {
			continue
		}
		out = append(out, m)
	}
	return PairToolBlocks(out)
}

// PairToolBlocks drops tool blocks left unpaired within msgs.
func PairToolBlocks(msgs []Message) []Message {
	useIDs := make(map[string]bool)
	resIDs := make(map[string]bool)
	for _, m := range msgs {
		for _, b := range m.Content {
			switch b.Type {
			case BlockToolUse:
				useIDs[b.ID] = true
			case BlockToolResult:
				resIDs[b.ToolUseID] = true
			}
		}
	}
	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		kept := make([]ContentBlock, 0, len(m.Content))
		for _, b := range m.Content {
			switch b.Type {
			case BlockToolUse:
				if !resIDs[b.ID] {
					continue
				}
			case BlockToolResult:
				if !useIDs[b.ToolUseID] {
					continue
				}
			}
			kept = append(kept, b)
		}
		if len(kept) > 0 {
			out = append(out, Message{Role: m.Role, Content: kept})
		}
	}
	return out
}
