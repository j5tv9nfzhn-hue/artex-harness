package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// POST /api/tasks 是 CLI、脚本与控制台共用的创建入口。目标决定授权的全部范围，
// 因此空白目标必须在 HTTP 层被拒绝：只在表单里拦一次，直接调 API 就能建出
// 一个"不知道要做什么"的任务。这里固定该契约，避免将来被默认值悄悄吞掉。
func TestCreateTaskRejectsBlankGoal(t *testing.T) {
	for _, body := range []string{`{}`, `{"goal":""}`, `{"goal":"   "}`, `{"goal":"\t\n"}`} {
		req := httptest.NewRequest(http.MethodPost, "/api/tasks", strings.NewReader(body))
		rec := httptest.NewRecorder()
		s := &Server{}
		s.createTask(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("body %q: status = %d, want 400 (body=%s)", body, rec.Code, rec.Body.String())
		}
		var payload struct {
			Error string `json:"error"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("body %q: response is not JSON: %v", body, err)
		}
		if !strings.Contains(payload.Error, "目标不能为空") {
			t.Fatalf("body %q: error = %q, want it to name the empty goal", body, payload.Error)
		}
	}
}
