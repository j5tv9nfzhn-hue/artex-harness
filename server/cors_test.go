package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 跨域预检必须放行 API 实际使用的全部方法与头部。此前 Allow-Methods 少了 PATCH、
// Allow-Headers 少了 Authorization：任务元数据/分类/漏洞等 PATCH 接口在跨域部署下
// 会被浏览器预检直接拦掉（同源部署则完全正常，所以很容易漏测）。
func TestCORSPreflightAllowsAPIMethodsAndAuthHeader(t *testing.T) {
	t.Parallel()
	called := false
	allowed := map[string]bool{"https://ui.example": true}
	h := corsWithOrigins(allowed, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))

	req := httptest.NewRequest(http.MethodOptions, "/api/tasks/1", nil)
	req.Header.Set("Origin", "https://ui.example")
	req.Header.Set("Access-Control-Request-Method", "PATCH")
	req.Header.Set("Access-Control-Request-Headers", "authorization,content-type")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNoContent {
		t.Fatalf("preflight status=%d, want 204", rec.Code)
	}
	if called {
		t.Fatal("预检不应到达业务 handler")
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://ui.example" {
		t.Fatalf("Allow-Origin=%q, want reflected origin", got)
	}
	if got := rec.Header().Get("Access-Control-Allow-Credentials"); got != "true" {
		t.Fatalf("Allow-Credentials=%q, want true", got)
	}
	if got := rec.Header().Get("Vary"); !strings.Contains(got, "Origin") {
		t.Fatalf("Vary=%q, want Origin", got)
	}

	methods := rec.Header().Get("Access-Control-Allow-Methods")
	for _, m := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		if !strings.Contains(methods, m) {
			t.Fatalf("Allow-Methods=%q 缺少 %s", methods, m)
		}
	}
	headers := strings.ToLower(rec.Header().Get("Access-Control-Allow-Headers"))
	for _, want := range []string{"content-type", "authorization"} {
		if !strings.Contains(headers, want) {
			t.Fatalf("Allow-Headers=%q 缺少 %s", headers, want)
		}
	}
}

// 同源请求（例如内嵌控制台的 POST）不需要配置白名单，也不能被通配符放行。
func TestCORSSameOriginPassesWithoutAllowlist(t *testing.T) {
	t.Parallel()
	h := corsWithOrigins(nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			t.Errorf("handler 收到的 method=%s, want PATCH", r.Method)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))

	req := httptest.NewRequest(http.MethodPatch, "/api/tasks/1", strings.NewReader(`{}`))
	req.Host = "console.local"
	req.Header.Set("Origin", "http://console.local")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK || rec.Body.String() != `{"ok":true}` {
		t.Fatalf("status=%d body=%q, want 200 and original body", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://console.local" {
		t.Fatalf("Allow-Origin=%q, want same origin", got)
	}
}

// 未配置白名单的跨域预检必须失败，响应里不能出现 ACAO（不再有 "*"）。
func TestCORSRejectsUnknownOriginPreflight(t *testing.T) {
	t.Parallel()
	called := false
	h := corsWithOrigins(nil, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))

	req := httptest.NewRequest(http.MethodOptions, "/api/tasks/1", nil)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Access-Control-Request-Method", "PATCH")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("preflight status=%d, want 403", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Allow-Origin=%q, want empty", got)
	}
	if called {
		t.Fatal("被拒绝的预检不应到达业务 handler")
	}
}

// 没有 Origin 的请求（同源 GET、curl、服务端调用）保持原样透传。
func TestCORSPassesThroughRequestsWithoutOrigin(t *testing.T) {
	t.Parallel()
	h := corsWithOrigins(nil, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("Allow-Origin=%q, want empty", got)
	}
}
