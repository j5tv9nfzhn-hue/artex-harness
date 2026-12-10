package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"
)

// 设置 → 供应商与模型：一次保存必须把模型运行参数完整持久化，并能从列表 DTO
// 原样回读。这条测试盯住 UI ↔ saveProfileRequest ↔ db 列这段契约——漏接一个
// 字段时，界面保存后重新打开会悄悄回落成默认值（用户看到的是「设置没生效」）。
// testID accepts both JSON number and string ids: provider saves return the id
// as a string (i64s, same as the DTOs) while profile saves return a number.
// The settings UI round-trips either form, so the test must not assume one.
func testID(t *testing.T, v any) int64 {
	t.Helper()
	switch n := v.(type) {
	case float64:
		return int64(n)
	case string:
		id, err := strconv.ParseInt(n, 10, 64)
		if err != nil {
			t.Fatalf("invalid id %q: %v", n, err)
		}
		return id
	default:
		t.Fatalf("unexpected id type %T (%v)", v, v)
		return 0
	}
}

func TestProfileParamsPersistThroughAPI(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	s := &Server{m: m}

	postProfile := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/api/llm/profiles", bytes.NewReader(raw))
		w := httptest.NewRecorder()
		s.pgSaveProfile(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	postProvider := func(body map[string]any) (int, map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		r := httptest.NewRequest("POST", "/api/llm/providers", bytes.NewReader(raw))
		w := httptest.NewRecorder()
		s.pgSaveProvider(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	load := func() map[string]LLMProfileDTO {
		t.Helper()
		r := httptest.NewRequest("GET", "/api/llm/profiles", nil)
		w := httptest.NewRecorder()
		s.pgListProfiles(w, r)
		if w.Code != 200 {
			t.Fatalf("list=%d %s", w.Code, w.Body.String())
		}
		var out struct {
			Profiles []LLMProfileDTO `json:"profiles"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		byID := map[string]LLMProfileDTO{}
		for _, p := range out.Profiles {
			byID[p.ID] = p
		}
		return byID
	}

	name := fmt.Sprintf("t-persist-%d", time.Now().UnixNano())
	code, out := postProvider(map[string]any{
		"name": "测试供应商", "format": "openai",
		"base_url": "http://127.0.0.1:5000/v1", "api_key": "sk-test",
	})
	if code != 200 {
		t.Fatalf("provider save=%d %v", code, out)
	}
	providerID := testID(t, out["id"])
	t.Cleanup(func() {
		m.pg.Exec(`DELETE FROM llm_profiles WHERE provider_id=$1`, providerID)
		m.pg.Exec(`DELETE FROM llm_providers WHERE id=$1`, providerID)
	})

	code, out = postProfile(map[string]any{
		"provider_id": providerID, "name": name, "model": "m",
		"rate_per_second": 2.5, "rate_per_minute": 120, "context_window_k": 128,
		"thinking_type": "enabled", "reasoning_effort": "high", "streaming": false,
		"max_tokens": 8192, "max_tokens_field": "max_completion_tokens",
		"session_header_key": "X-Session-Id",
		"retry":              map[string]any{"connect": map[string]any{"attempts": 2, "interval_ms": 500}},
	})
	if code != 200 {
		t.Fatalf("save=%d %v", code, out)
	}
	id := testID(t, out["id"])
	key := strconv.FormatInt(id, 10)

	p, ok := load()[key]
	if !ok {
		t.Fatalf("profile %d missing from list", id)
	}
	if p.Name != name || p.ProviderName != "测试供应商" || p.Format != "openai" || p.Model != "m" {
		t.Fatalf("identity: %+v", p)
	}
	if p.ProviderID != strconv.FormatInt(providerID, 10) {
		t.Fatalf("provider_id=%q, want %d", p.ProviderID, providerID)
	}
	if p.BaseURL != "http://127.0.0.1:5000/v1" {
		t.Fatalf("base_url=%q", p.BaseURL)
	}
	if p.RatePerSecond != 2.5 || p.RatePerMinute != 120 || p.ContextWindowK != 128 {
		t.Fatalf("capacity: rate=%v/%v ctx=%d", p.RatePerSecond, p.RatePerMinute, p.ContextWindowK)
	}
	if p.ThinkingType != "enabled" || p.ReasoningEffort != "high" {
		t.Fatalf("thinking: %q/%q", p.ThinkingType, p.ReasoningEffort)
	}
	if p.Streaming {
		t.Fatal("streaming must persist as false")
	}
	if p.MaxTokens != 8192 || p.MaxTokensField != "max_completion_tokens" {
		t.Fatalf("cap: max_tokens=%d field=%q", p.MaxTokens, p.MaxTokensField)
	}
	if p.SessionHeaderKey != "X-Session-Id" {
		t.Fatalf("session header=%q", p.SessionHeaderKey)
	}
	if p.Retry.Connect.Attempts != 2 || p.Retry.Connect.IntervalMS != 500 {
		t.Fatalf("retry=%+v", p.Retry)
	}

	// 供应商改成 anthropic：字段名开关必须随供应商传播清空（该协议固定字段名）；
	// 空 api_key 走「保留旧密钥」分支。
	code, out = postProvider(map[string]any{
		"id": providerID, "name": "测试供应商", "format": "anthropic",
		"base_url": "http://127.0.0.1:5000/v1", "api_key": "",
	})
	if code != 200 {
		t.Fatalf("provider update=%d %v", code, out)
	}
	p = load()[key]
	if p.Format != "anthropic" || p.MaxTokensField != "" {
		t.Fatalf("after provider update: format=%q field=%q", p.Format, p.MaxTokensField)
	}
	storedProvider, err := m.pg.ProviderByID(providerID)
	if err != nil || storedProvider == nil || storedProvider.APIKey != "sk-test" {
		t.Fatalf("blank api_key on provider edit must keep the stored key: %+v %v", storedProvider, err)
	}

	// 模型参数更新照常生效；非 openai 协议的字段名仍被服务端清空。
	code, out = postProfile(map[string]any{
		"id": id, "provider_id": providerID, "name": name, "model": "m",
		"max_tokens": 2048, "max_tokens_field": "max_completion_tokens",
	})
	if code != 200 {
		t.Fatalf("update=%d %v", code, out)
	}
	if p = load()[key]; p.MaxTokens != 2048 || p.MaxTokensField != "" {
		t.Fatalf("after update: max_tokens=%d field=%q (non-openai must clear the field)", p.MaxTokens, p.MaxTokensField)
	}

	// 负数上限无意义：服务端归零 = 恢复「不强制限制」。
	code, out = postProfile(map[string]any{
		"id": id, "provider_id": providerID, "name": name, "model": "m",
		"max_tokens": -3,
	})
	if code != 200 {
		t.Fatalf("negative=%d %v", code, out)
	}
	if p = load()[key]; p.MaxTokens != 0 {
		t.Fatalf("negative max_tokens must clamp to 0, got %d", p.MaxTokens)
	}
}
