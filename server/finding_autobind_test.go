package server

import (
	"context"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

func TestEvidenceRefs(t *testing.T) {
	text := "GET /login.jsp?x=1 返回 200；随后 `curl -X POST https://app.local/api/user/delete?id=2` 302；" +
		"再次 GET /login.jsp 与 POST /api/user/delete 重复，https://cdn.other/x.js"
	refs := evidenceRefs(text)
	if len(refs) < 3 {
		t.Fatalf("refs=%v, want at least 3 shapes", refs)
	}
	if refs[0].Method != "GET" || refs[0].Path != "/login.jsp" {
		t.Fatalf("first ref = %+v, query must be stripped", refs[0])
	}
	seenLogin, sawHost := 0, false
	for _, r := range refs {
		if r.Path == "/login.jsp" {
			seenLogin++
		}
		if r.Path == "/api/user/delete" && r.Host == "app.local" {
			sawHost = true
		}
	}
	if seenLogin != 1 { // ?x=1 与裸路径剥离 query 后同 key，去重为一条
		t.Fatalf("duplicate shapes not deduped: %v", refs)
	}
	if !sawHost {
		t.Fatalf("URL ref lost host: %v", refs)
	}
}

// 证据文本引用了本会话已录制的请求 → 登记后自动绑定，DTO 验证轴随即为真。
func TestRecordConversationFindingAutoBindsRecordedTraffic(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	pg := s.m.pg
	ctx := context.Background()
	if err := s.m.SetTrafficEnabled(true); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.m.SetTrafficEnabled(false) })

	conv, err := pg.CreateConversation("harness", "autobind", nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	if _, err := s.m.traffic.Load().DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES('autobind-hit',?,'app.local','POST','/api/user/delete','https://app.local/api/user/delete?id=2',302,'text/html',0,0,'/api/user/delete')`, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.traffic.Load().DB().Exec(`INSERT INTO exchange_bodies(id,req_head,resp_head,req_body,resp_body)
VALUES('autobind-hit','POST /api/user/delete HTTP/1.1','HTTP/1.1 302 Found',x'',x'')`); err != nil {
		t.Fatal(err)
	}

	// 命中。
	id, err := s.recordConversationFinding(ctx, db.RecordFindingInput{
		ConversationID: conv.ID, VulnClass: "越权", Severity: "high",
		Summary:  "带普通账号 POST /api/user/delete?id=2 删除了他人对象",
		Evidence: "curl -X POST 'https://app.local/api/user/delete?id=2' → 302 Location:/list",
	})
	if err != nil {
		t.Fatal(err)
	}
	f, err := pg.GetFinding(id)
	if err != nil || f == nil {
		t.Fatal(err)
	}
	if f.TrafficCount != 1 {
		t.Fatalf("auto-bind traffic count = %d, want 1", f.TrafficCount)
	}

	// 证据只写无关请求 → 不绑。
	id2, err := s.recordConversationFinding(ctx, db.RecordFindingInput{
		ConversationID: conv.ID, VulnClass: "x", Severity: "low",
		Summary: "无请求可对应", Evidence: "GET /nowhere 404",
	})
	if err != nil {
		t.Fatal(err)
	}
	f2, _ := pg.GetFinding(id2)
	if f2.TrafficCount != 0 {
		t.Fatalf("unrelated evidence auto-bound %d rows", f2.TrafficCount)
	}
}

// 捕获关时不自动绑定（没有可绑的录制数据来源）。
func TestAutoBindSkippedWhenCaptureOff(t *testing.T) {
	s, _, _ := trafficEvidenceServer(t)
	s.m.SetTrafficEnabled(false)
	conv, err := s.m.pg.CreateConversation("harness", "autobind-off", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.m.traffic.Load().DB().Exec(`INSERT INTO exchanges(id,ts,host,method,url_template,url,status,content_type,req_len,resp_len,path)
VALUES('autobind-off-hit',?,'app.local','GET','/x','https://app.local/x',200,'text/html',1,2,'/x')`, time.Now().Unix()); err != nil {
		t.Fatal(err)
	}
	id, err := s.recordConversationFinding(context.Background(), db.RecordFindingInput{
		ConversationID: conv.ID, VulnClass: "x", Severity: "low", Summary: "GET /x 200",
	})
	if err != nil {
		t.Fatal(err)
	}
	f, _ := s.m.pg.GetFinding(id)
	if f.TrafficCount != 0 {
		t.Fatalf("capture off but auto-bound %d", f.TrafficCount)
	}
}
