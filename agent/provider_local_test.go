package agent

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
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
		{"docker host bare gets http", "openai", "host.docker.internal:11434/v1", "http://host.docker.internal:11434/v1", LocalNoKeySentinel},
		{"docker host anthropic strips v1", "anthropic", "http://host.docker.internal:5000/v1", "http://host.docker.internal:5000", LocalNoKeySentinel},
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
		"http://host.docker.internal:11434/v1/chat/completions",
		"http://host.containers.internal:11434/v1/chat/completions",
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
		"http://host.docker.internal:11434/v1", "host.containers.internal:11434",
	}
	for _, raw := range local {
		if !IsLocalBaseURL(raw) {
			t.Fatalf("%q should be local", raw)
		}
	}
	remote := []string{"https://api.openai.com/v1", "api.example.com/v1", "", "http://host.docker.internal.evil.com:11434"}
	for _, raw := range remote {
		if IsLocalBaseURL(raw) {
			t.Fatalf("%q should not be local", raw)
		}
	}
}

// 本地端点不设响应头等待上限（排队等推理槽位是正常等待，见 responseHeaderTimeoutFor）；
// 云端保持 60s 早失败。空 base_url 按云端保守处理。
func TestResponseHeaderTimeoutFor(t *testing.T) {
	for _, raw := range []string{
		"http://127.0.0.1:11434/v1", "http://host.docker.internal:11434/v1",
		"http://ollama:11434", "http://192.168.1.20:8000/v1",
	} {
		if got := responseHeaderTimeoutFor(raw); got != 0 {
			t.Fatalf("responseHeaderTimeoutFor(%q) = %v, want 0 (unbounded for local)", raw, got)
		}
	}
	for _, raw := range []string{"https://api.openai.com/v1", ""} {
		if got := responseHeaderTimeoutFor(raw); got != responseHeaderTimeout {
			t.Fatalf("responseHeaderTimeoutFor(%q) = %v, want %v", raw, got, responseHeaderTimeout)
		}
	}
}

// 复现并回归「Docker 里接本机网关、多对话并行返回连接失败」：模拟一个串行排队的
// 本地推理网关——同时只处理一个请求，其余连接在 TCP 层已建立、只是响应头迟迟
// 不来。墙钟按真实故障等比缩小：有限的头等待上限（旧行为对所有端点一律 60s）
// 会在排队中途切断请求；本地模式不限头等待（由 ctx 兜底）则并行请求全部排队成功。
func TestParallelConversationsSurviveSerializedLocalGateway(t *testing.T) {
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock() // 单推理槽位：串行处理，响应头在轮到自己之前不会来
		defer mu.Unlock()
		time.Sleep(200 * time.Millisecond)
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	post := func(client *http.Client) error {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL+"/v1/chat/completions", strings.NewReader(`{"ping":true}`))
		if err != nil {
			return err
		}
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}

	// 旧行为（等比缩放）：头等待上限 100ms < 单请求处理 200ms → 必失败。
	capped, err := quotaAwareHTTPClient("", "", 100*time.Millisecond)
	if err != nil {
		t.Fatalf("capped client: %v", err)
	}
	if err := post(capped); err == nil || !strings.Contains(err.Error(), "timeout awaiting response headers") {
		t.Fatalf("capped client err = %v, want timeout awaiting response headers", err)
	}

	// 新行为：本地端点不限头等待，6 个并行请求排队后全部成功（总等待约 1.2s）。
	local, err := quotaAwareHTTPClient("", "", responseHeaderTimeoutFor(srv.URL))
	if err != nil {
		t.Fatalf("local client: %v", err)
	}
	const parallel = 6
	errs := make([]error, parallel)
	var wg sync.WaitGroup
	for i := 0; i < parallel; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = post(local)
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("parallel request %d failed behind serialized gateway: %v", i, err)
		}
	}
}
