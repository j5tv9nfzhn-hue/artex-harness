package agent

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/j5tv9nfzhn-hue/norma/skill"
)

// 内置技能库资产纪律（ADR-0010）：仓库 skills/ 下每个技能必须可被运行时
// 加载器解析、name 与目录名一致（可见性绑定与 usage 账本都按目录名键控）、
// description 非空（它同时也是模型唯一的触发依据）。
// 对话排除名单必须覆盖全部「仅任务上下文」工具（含新补的
// list_untested_assets），否则 DB 绑定会把它漏进对话工具面。
func TestConversationExcludedToolsCoverage(t *testing.T) {
	names := ConversationExcludedToolNames()
	want := map[string]bool{"list_untested_assets": true, "graph_overview": true, "list_findings": true, "add_task_scope": true}
	for _, n := range names {
		delete(want, n)
	}
	if len(want) > 0 {
		t.Fatalf("excluded list missing %v", want)
	}
}

func TestBuiltinSkillAssetsLoad(t *testing.T) {
	dir, err := filepath.Abs("../skills")
	if err != nil {
		t.Fatal(err)
	}
	reg, err := skill.LoadDir(dir)
	if err != nil {
		t.Fatalf("LoadDir(%s): %v", dir, err)
	}
	// 本轮起 harness 是对话默认 agent，内置库必须全部可见可加载；数量下限防误删。
	list := reg.List()
	if len(list) < 22 {
		t.Fatalf("loaded %d skills, want >= 22", len(list))
	}
	// 第二批技能名必须存在（绑定与资产不同步时这里先红，而不是运行时静默少技能）。
	have := map[string]bool{}
	for _, s := range list {
		have[s.Name] = true
	}
	for _, want := range []string{
		"http-smuggling-test", "cache-poison-test", "race-condition-test",
		"cloud-infra-test", "enterprise-identity-test", "apk-recon", "cicd-test", "llm-app-test",
	} {
		if !have[want] {
			t.Fatalf("missing second-batch skill %q", want)
		}
	}
	for _, s := range list {
		if s.Dir == "" {
			t.Fatalf("skill %q has no dir", s.Name)
		}
		base := filepath.Base(s.Dir)
		if s.Name != base {
			t.Fatalf("skill name %q != directory %q (visibility keys on the directory name)", s.Name, base)
		}
		if len(s.Description) < 20 {
			t.Fatalf("skill %q description too short (%d chars): descriptions are the model's only trigger", s.Name, len(s.Description))
		}
		// 触发纪律：描述必须写「何时用」，而不是功能摘要。
		if !strings.Contains(s.Description, "时使用") && !strings.Contains(s.Description, "前使用") &&
			!strings.Contains(s.Description, "后使用") && !strings.Contains(s.Description, "时优先") {
			t.Fatalf("skill %q description lacks a when-to-use trigger phrase: %q", s.Name, s.Description)
		}
		if len(s.Instructions) < 400 {
			t.Fatalf("skill %q body too thin (%d chars)", s.Name, len(s.Instructions))
		}
	}
}
