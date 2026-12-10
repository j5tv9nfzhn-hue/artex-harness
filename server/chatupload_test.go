package server

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestSanitizeUploadName(t *testing.T) {
	cases := map[string]string{
		"../../etc/passwd": "passwd",
		`C:\x\a b(1).png`:  "a_b_1_.png",
		"..":               "file",
		"中文名.txt":          "中文名.txt",
	}
	for in, want := range cases {
		if got := sanitizeUploadName(in); got != want {
			t.Fatalf("sanitize(%q)=%q want %q", in, got, want)
		}
	}
}

// 上传端点：多文件落盘、图片标记 image（仅用于缩略图）、非图片也收；超限拒绝。
func TestConversationUpload(t *testing.T) {
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	s := &Server{m: m}
	conv, err := m.pg.CreateConversation("harness", "upload", nil)
	if err != nil {
		t.Fatal(err)
	}

	png := []byte("\x89PNG\r\n\x1a\nfakepng")
	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for name, body := range map[string][]byte{"a.png": png, "notes.txt": []byte("hello")} {
		fw, _ := w.CreateFormFile("file", name)
		fw.Write(body)
	}
	w.Close()
	r := httptest.NewRequest("POST", "/", &buf)
	r.Header.Set("Content-Type", w.FormDataContentType())
	r.SetPathValue("id", strconv.FormatInt(conv.ID, 10))
	rec := httptest.NewRecorder()
	s.conversationUpload(rec, r)
	if rec.Code != 200 {
		t.Fatalf("upload=%d %s", rec.Code, rec.Body.String())
	}

	vals := map[string]chatAttachment{}
	for _, a := range parseAttachments(t, rec.Body.Bytes()) {
		vals[a.Name] = a
	}
	p := vals["a.png"]
	if !p.Image || p.Mime != "image/png" || p.Path == "" {
		t.Fatalf("png attachment=%+v", p)
	}
	if vals["notes.txt"].Image {
		t.Fatal("txt marked image")
	}
	abs := filepath.Join(m.dir, "sessions", s.convBusyKey(conv.ID), p.Path)
	if _, err := os.Stat(abs); err != nil {
		t.Fatalf("uploaded file missing: %v", err)
	}
}

func parseAttachments(t *testing.T, body []byte) []chatAttachment {
	t.Helper()
	var out struct {
		Attachments []chatAttachment `json:"attachments"`
	}
	if err := jsonUnmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out.Attachments
}

func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }
