package agent

import "testing"

func TestCompactionNotice(t *testing.T) {
	cases := []struct {
		kind string
		tok  int
		want string
	}{
		{"micro", 12000, "上下文微压缩：已清理过期的工具结果（约 12000 tokens）"},
		{"auto", 64000, "上下文已压缩：较早对话已摘要（约 64000 tokens）"},
		{"other", 0, "上下文已压缩（other，约 0 tokens）"},
	}
	for _, c := range cases {
		if got := compactionNotice(c.kind, c.tok); got != c.want {
			t.Errorf("compactionNotice(%q,%d)=%q want %q", c.kind, c.tok, got, c.want)
		}
	}
}
