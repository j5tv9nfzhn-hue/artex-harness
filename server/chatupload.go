package server

import (
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/Autumn-27/artex/db"
)

// chatAttachment is one uploaded file as the frontend + agent see it. Path is relative
// to the chat's working dir (e.g. "uploads/report.txt"), which is the agent's CWD, so
// it can Read/Bash the file directly; Name/Size drive the UI card.
type chatAttachment struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
	// Mime is the sniffed content type; Image marks image uploads so the UI can
	// render a thumbnail. Images are never inlined into model input — they are
	// ordinary files the agent reads with Read/Bash (ADR-0012, no multimodal).
	Mime  string `json:"mime,omitempty"`
	Image bool   `json:"image,omitempty"`
	// Abs 是落盘的绝对路径(m.dir 已是绝对)。建任务前暂存(scope=staging)时前端要用它把
	// 提示词写进描述;task/session 走 composeAgentMessage 在后端拼路径,不依赖此字段。
	Abs string `json:"abs,omitempty"`
}

// composeAgentMessage appends an attachment manifest to the user's message so the agent
// knows which files were uploaded and where to Read them. baseDir is the agent's working
// dir (its CWD); we emit ABSOLUTE paths (baseDir + relative) so the agent can Read/Bash
// them unambiguously regardless of how it interprets relative paths.
func composeAgentMessage(msg string, atts []chatAttachment, baseDir string) string {
	if len(atts) == 0 {
		return msg
	}
	var b strings.Builder
	b.WriteString(msg)
	b.WriteString("\n\n【用户上传的附件】(绝对路径，需要时用 Read/Bash 查看)：")
	for _, a := range atts {
		fmt.Fprintf(&b, "\n- %s（%s）", filepath.Join(baseDir, a.Path), humanBytes(a.Size))
	}
	return b.String()
}

// userActivityWithAttachments builds the persisted 'user' activity. With attachments,
// Detail holds JSON {text, attachments} so the transcript renders text + attachment
// cards; Summary stays the plain text (the list payload omits Detail, lazy-loaded).
func userActivityWithAttachments(worker, text string, atts []chatAttachment) db.Activity {
	a := db.Activity{Worker: worker, Kind: "user", Summary: text}
	if len(atts) > 0 {
		blob, _ := json.Marshal(map[string]any{"text": text, "attachments": atts})
		a.Detail = string(blob)
	}
	return a
}

// userActivityWithInsert is the bubble for a mid-turn insertion. It records the
// mode and the queued state so the console can badge it as 插队 and the
// operator's instruction stays visible even if the turn is aborted.
func userActivityWithInsert(worker, text string, atts []chatAttachment, mode string) db.Activity {
	a := db.Activity{Worker: worker, Kind: "user", Summary: text}
	payload := map[string]any{"text": text, "insert": mode, "insert_state": "queued"}
	if len(atts) > 0 {
		payload["attachments"] = atts
	}
	blob, _ := json.Marshal(payload)
	a.Detail = string(blob)
	return a
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

const (
	maxChatUploadFiles = 10
	maxChatUploadBytes = 20 << 20 // 20MB / file
)

// imageMimes are the types the attachment chip previews as a thumbnail. They
// are display-only; the send path never converts attachments to model image
// blocks (ADR-0012: no vision/multimodal).
var imageMimes = map[string]bool{
	"image/jpeg": true, "image/png": true, "image/webp": true, "image/gif": true,
}

// conversationUpload serves POST /api/conversations/{id}/upload (multipart,
// repeated "file" fields). Files land in <session dir>/uploads/ with a random
// prefix so same-named uploads never collide; the original name is preserved in
// chatAttachment.Name for display. vmSize/type are checked before writing.
func (s *Server) conversationUpload(w http.ResponseWriter, r *http.Request) {
	c, _, ok := s.conversationForPath(w, r)
	if !ok {
		return
	}
	dir := filepath.Join(filepath.Join(s.m.dir, "sessions", s.convBusyKey(c.ID)), "uploads")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		writeErr(w, 500, err.Error())
		return
	}
	if err := r.ParseMultipartForm(maxChatUploadBytes * 2); err != nil {
		writeErr(w, 400, "上传解析失败："+err.Error())
		return
	}
	files := r.MultipartForm.File["file"]
	if len(files) == 0 {
		writeErr(w, 400, "没有文件")
		return
	}
	if len(files) > maxChatUploadFiles {
		writeErr(w, 400, fmt.Sprintf("一次最多 %d 个文件", maxChatUploadFiles))
		return
	}
	out := make([]chatAttachment, 0, len(files))
	for _, hdr := range files {
		if hdr.Size > maxChatUploadBytes {
			writeErr(w, 400, fmt.Sprintf("%s 超过 20MB", hdr.Filename))
			return
		}
		body, err := hdr.Open()
		if err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		head := make([]byte, 512)
		n, _ := io.ReadFull(body, head)
		head = head[:n]
		ctype := http.DetectContentType(head)
		if !imageMimes[ctype] {
			// 非图片不强制白名单：文本/压缩包/脚本都可能有用，模型用 Read 取。
			if ext := strings.ToLower(filepath.Ext(hdr.Filename)); ext != "" {
				if guessed := mime.TypeByExtension(ext); guessed != "" {
					ctype = guessed
				}
			}
		}
		safe := sanitizeUploadName(hdr.Filename)
		stored := fmt.Sprintf("%d-%d-%s", time.Now().UnixNano()%1e9, rand.Int63n(1e6), safe)
		dst := filepath.Join(dir, stored)
		f, err := os.Create(dst)
		if err != nil {
			body.Close()
			writeErr(w, 500, err.Error())
			return
		}
		err = func() error {
			defer f.Close()
			defer body.Close()
			if _, err := f.Write(head); err != nil {
				return err
			}
			_, err := io.Copy(f, body)
			return err
		}()
		if err != nil {
			writeErr(w, 500, err.Error())
			return
		}
		out = append(out, chatAttachment{
			Name: hdr.Filename, Path: "uploads/" + stored, Size: hdr.Size,
			Mime: ctype, Image: imageMimes[ctype],
		})
	}
	writeJSON(w, 200, map[string]any{"attachments": out})
}

// sanitizeUploadName keeps the display name filesystem-safe on every platform.
func sanitizeUploadName(name string) string {
	name = filepath.Base(strings.ReplaceAll(name, "\\", "/"))
	var b strings.Builder
	for _, r := range name {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '.', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	s := strings.Trim(b.String(), "._")
	if s == "" {
		return "file"
	}
	if len(s) > 80 {
		s = s[len(s)-80:]
	}
	return s
}
