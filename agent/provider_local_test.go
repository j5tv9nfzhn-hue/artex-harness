package agent

import (
	"net/http"
	"net/url"
	"testing"
)

// 本地 HTTP 模型端点（Ollama/LMStudio/vLLM 等）连接失败的回归测试：
// 补 scheme、anthropic 双 /v1、全局代理不得劫持回环、免 key 本地放行。

func TestConfigFromLocalBaseURLNormalization(t *testing.T) {
	cases := []struct {
		name     string
		provider string
		base     string
		wantBase string
		wantKey  string // "" = 不强制（仅本地免 key 场景断言哨兵）
	}{
		{"no scheme loopback openai", "openai", "127.0.0.1:5000/v1", "http://127.0.0.1:5000/v1", LocalNoKeySentinel},
		{"localhost openai full endpoint", "openai", "http://localhost:11434/v1/chat/completions", "http://localhost:11434/v1", LocalNoKeySentinel},
		{"anthropic double v1 stripped", "anthropic", "http://127.0.0.1:5000/v1", "http://127.0.0.1:5000", LocalNoKeySentinel},
		{"anthropic full endpoint", "anthropic", "http://127.0.0.1:5000/v1/messages", "http://127.0.0.1:5000", LocalNoKeySentinel},
		{"no scheme lan host", "openai", "192.168.1.20:8000/v1", "http://192.168.1.20:8000/v1", LocalNoKeySentinel},
		{"no scheme public host gets https", "openai", "api.example.com/v1", "https://api.example.com/v1", ""},
		{"ipv6 loopback", "openai", "[::1]:5000/v1", "http://[::1]:5000/v1", LocalNoKeySentinel},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := ConfigFrom(tc.provider, "m", tc.base, "", "")
			if cfg.BaseURL != tc.wantBase {
				t.Fatalf("BaseURL = %q, want %q", cfg.BaseURL, tc.wantBase)
			}
			if tc.wantKey != "" && cfg.APIKey != tc.wantKey {
				t.Fatalf("APIKey = %q, want sentinel %q", cfg.APIKey, tc.wantKey)
			}
			if tc.wantKey == "" && cfg.APIKey != "" {
				t.Fatalf("cloud profile without key must stay keyless (rejected upstream), got %q", cfg.APIKey)
			}
		})
	}
}

func TestConfigFromLocalKeepsRealKey(t *testing.T) {
	cfg := ConfigFrom("openai", "m", "http://127.0.0.1:5000/v1", "real-key", "")
	if cfg.APIKey != "real-key" {
		t.Fatalf("APIKey = %q, want real-key", cfg.APIKey)
	}
}

func TestProxyFuncForBypassesLocalHosts(t *testing.T) {
	fn, err := ProxyFuncFor("http://127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		"http://127.0.0.1:5000/v1/chat/completions",
		"http://localhost:11434/v1/chat/completions",
		"http://[::1]:5000/v1/chat/completions",
		"http://192.168.1.20:8000/v1/chat/completions",
	} {
		u, _ := url.Parse(raw)
		got, err := fn(&http.Request{URL: u})
		if err != nil || got != nil {
			t.Fatalf("%s: proxy = %v, err = %v; want direct (nil)", raw, got, err)
		}
	}
	// 公网目标仍走代理。
	u, _ := url.Parse("https://api.openai.com/v1/chat/completions")
	got, err := fn(&http.Request{URL: u})
	if err != nil || got == nil {
		t.Fatalf("public host: proxy = %v, err = %v; want proxy URL", got, err)
	}
}

func TestProxyFuncForInfersScheme(t *testing.T) {
	fn, err := ProxyFuncFor("127.0.0.1:7890")
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse("https://api.example.com/v1")
	got, _ := fn(&http.Request{URL: u})
	if got == nil || got.Scheme != "http" || got.Host != "127.0.0.1:7890" {
		t.Fatalf("proxy = %v, want http://127.0.0.1:7890", got)
	}
	if bad := NormalizeProxy("socks5://127.0.0.1:1080"); bad != "socks5://127.0.0.1:1080" {
		t.Fatalf("NormalizeProxy must keep existing scheme, got %q", bad)
	}
}

func TestIsLocalBaseURL(t *testing.T) {
	local := []string{
		"http://127.0.0.1:5000/v1", "localhost:11434", "http://[::1]:8000",
		"http://192.168.0.5:8000/v1", "http://ollama:11434", "http://10.0.0.2/v1",
	}
	for _, raw := range local {
		if !IsLocalBaseURL(raw) {
			t.Fatalf("%q should be local", raw)
		}
	}
	remote := []string{"https://api.openai.com/v1", "api.example.com/v1", ""}
	for _, raw := range remote {
		if IsLocalBaseURL(raw) {
			t.Fatalf("%q should not be local", raw)
		}
	}
}
