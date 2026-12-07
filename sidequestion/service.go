package sidequestion

import (
	"context"
	"errors"
	"strings"

	"github.com/Autumn-27/artex/agentsdk"
)

// SideQuestionService has no harness, tool executor, transcript writer or model
// failover chain. Answer is one completion; Respond adds bounded preparation
// and at most one context-overflow recovery around that completion.
type SideQuestionService struct{ Provider agentsdk.Provider }

type Answer struct {
	Text    string
	Usage   agentsdk.Usage
	ToolUse bool
}

func (s SideQuestionService) Answer(ctx context.Context, req agentsdk.CompletionRequest, streaming bool, update func(Answer)) (out Answer, err error) {
	if streaming {
		complete := false
		for ev, streamErr := range s.Provider.Stream(ctx, req) {
			if streamErr != nil {
				err = streamErr
				break
			}
			switch ev.Type {
			case agentsdk.SETextDelta:
				out.Text += ev.Text
			case agentsdk.SEToolUseStart:
				out.ToolUse = true
			case agentsdk.SEMessageStart, agentsdk.SEMessageDelta:
				out.Usage.Add(ev.Usage)
			case agentsdk.SEMessageStop:
				complete = true
			}
			if update != nil {
				update(out)
			}
			if ctx.Err() != nil {
				err = ctx.Err()
				break
			}
		}
		if err == nil && !complete {
			err = errors.New("模型响应中断，请重新提问")
		}
	} else {
		var msg agentsdk.Message
		msg, _, out.Usage, err = s.Provider.Complete(ctx, req)
		out.Text, out.ToolUse = msg.Text(), len(msg.ToolUses()) > 0
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err == nil && strings.TrimSpace(out.Text) == "" {
		if out.ToolUse {
			out.Text = "当前旁路提问不能执行工具操作，请在主会话中发出操作请求。"
		} else {
			err = errors.New("模型没有返回回答")
		}
	}
	return out, err
}
