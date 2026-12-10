package agent

import "fmt"

// compactionNotice is the operator-visible line emitted when the SDK actually
// compacts a conversation's history. It mirrors Codex-Nex's `context.compacted`
// process event: "the model forgot" becomes an observable fact instead of
// something inferred from a token drop. kind is "micro" (stale tool results
// cleared) or "auto" (head summarized); preTokens is the gate count that fired.
func compactionNotice(kind string, preTokens int) string {
	switch kind {
	case "micro":
		return fmt.Sprintf("上下文微压缩：已清理过期的工具结果（约 %d tokens）", preTokens)
	case "auto":
		return fmt.Sprintf("上下文已压缩：较早对话已摘要（约 %d tokens）", preTokens)
	default:
		return fmt.Sprintf("上下文已压缩（%s，约 %d tokens）", kind, preTokens)
	}
}
