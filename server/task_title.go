package server

// 会话标题：任务创建后异步让模型起一个短标题，写进 tasks.name。
//
// 不引库的理由：项目已经有 LLM 通道（taskLLMRuntime，带重试与多 profile 故障转移），
// 标题只是一次极短的非流式调用。再引一个「标题生成」库，等于把已有的重试/鉴权/代理
// 全部绕开重做一遍。
//
// 约束：
//   - 只在该任务 name 为空时生成一次（db.SetTaskName 里的 WHERE 也保证了这点）；
//   - 失败只记日志，不影响任务本身；
//   - 有超时，不会因为模型慢而挂住创建请求（调用方是 goroutine）。

import (
	"context"
	"log"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
)

const (
	titleMaxRunes  = 24
	titlePromptSys = "你是任务标题生成器。只输出一个不超过 16 个汉字（或 24 个字符）的短标题，" +
		"概括这次会话要做什么。不要标点、不要引号、不要解释、不要重复用户原话的完整句子。"
)

// messageText returns the first text block of a message.
func messageText(m agentsdk.Message) string {
	for _, b := range m.Content {
		if b.Type == agentsdk.BlockText && strings.TrimSpace(b.Text) != "" {
			return b.Text
		}
	}
	return ""
}

// sanitizeTitle strips the punctuation and ceremony models like to add
// ("标题：…", quotes, trailing periods) and trims to the display budget.
func sanitizeTitle(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "标题：")
	s = strings.TrimPrefix(s, "标题:")
	s = strings.Trim(s, " \"'`《》「」“”‘’")
	s = strings.TrimRight(s, "。.!！?？,，;；")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	return clipRunes(s, titleMaxRunes)
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n])
}

// settingConversationAITitle toggles AI-generated titles for new conversations
// (Settings → 运行开关「AI 自动命名标题」, default on). Off keeps the historic
// first-line truncation placeholder.
const settingConversationAITitle = "conversation_ai_title"

const convTitlePromptSys = "你是对话标题生成器。只输出一个不超过 16 个汉字（或 24 个字符）的短标题，" +
	"概括用户这次对话要做什么。不要标点、不要引号、不要解释、不要重复用户原话的完整句子。"

// ensureConversationTitle replaces the synchronous first-line placeholder title
// with a model-generated one, triggered from the first message send. It must
// never clobber a manual rename that landed during generation: the DB update
// is conditional on the title still being the placeholder (see
// db.RenameConversationIfTitle). Failures are log-only, same as task titles.
// Safe to call in a goroutine.
func (s *Server) ensureConversationTitle(ctx context.Context, c *db.Conversation, firstMsg, placeholder string) {
	if c == nil || s.m == nil || s.m.pg == nil {
		return
	}
	if !s.m.pg.GetBool(settingConversationAITitle, true) {
		return
	}
	if strings.TrimSpace(firstMsg) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()

	// Same precedence as the runner: agent binding → conversation pin →
	// globally active profile. Best-effort single-profile call (no failover
	// chain walk — a title is never worth one).
	var prov agentsdk.Provider
	if eff := s.effectiveProfileForAgent(c.AgentKey, c.LLMProfileID); eff != nil {
		if p, _, ok := s.providerForProfile(*eff); ok {
			prov = p
		}
	}
	if prov == nil {
		if active, err := s.m.pg.ActiveProfile(); err == nil && active != nil {
			if p, _, ok := s.providerForProfile(active.ID); ok {
				prov = p
			}
		}
	}
	if prov == nil {
		log.Printf("[title] conv %d 无可用模型，保留占位标题", c.ID)
		return
	}
	// MaxTokens 48 只够非推理模型：推理型端点会把预算烧在 thinking 上、正文为空，
	// 标题静默生成失败（2026-12-08 实测无日志无标题）。放宽到 512 并在正文为空时
	// 以 1024 再试一次；每条退出路径都留一行日志，杜绝静默丢弃。
	var title string
	for _, budget := range []int{512, 1024} {
		msg, _, _, err := prov.Complete(ctx, agentsdk.CompletionRequest{
			System:    []string{convTitlePromptSys},
			Messages:  []agentsdk.Message{agentsdk.UserText("会话：" + clipRunes(firstMsg, 400))},
			MaxTokens: budget,
		})
		if err != nil {
			log.Printf("[title] conv %d 生成标题失败（忽略）: %v", c.ID, err)
			return
		}
		if text := messageText(msg); strings.TrimSpace(text) != "" {
			title = sanitizeTitle(text)
			break
		}
		if budget == 1024 {
			log.Printf("[title] conv %d 模型两次均未返回文本正文（仅思考/空回复），保留占位标题 %q", c.ID, placeholder)
		}
	}
	if title == "" {
		return
	}
	if title == placeholder {
		log.Printf("[title] conv %d 生成标题与占位相同 %q，跳过", c.ID, title)
		return
	}
	updated, err := s.m.pg.RenameConversationIfTitle(c.ID, placeholder, title)
	if err != nil {
		log.Printf("[title] conv %d 写入标题失败: %v", c.ID, err)
		return
	}
	if updated {
		log.Printf("[title] conv %d → %q", c.ID, title)
	} else {
		log.Printf("[title] conv %d 条件更新未命中（标题已被改动或占位不一致：%q），保留现标题", c.ID, placeholder)
	}
}
