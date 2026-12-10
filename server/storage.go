package server

// Storage management for the local data directory.
//
// Everything the runtime produces lives under <data>: conversation/task
// workspaces, transcripts, browser screenshots, traffic records, delegations,
// evidence and checkpoints. This surface lists those entries with size and
// last-modified time (a clear timeline + occupancy view) and offers batch
// permanent delete / trash / copy / move.
//
// Scope boundary: this is FILE-level management. Deleting a conversation's
// directory here does not delete its database row (the conversation keeps its
// history and simply loses its scratch files); deleting the DB record remains
// the conversation menu's job. The list notes this explicitly.

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// storageCategory is one managed top-level area under <data>.
type storageCategory struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Path  string `json:"path"` // relative to data dir
}

var storageCategories = []storageCategory{
	{"sessions", "会话工作区", "sessions"},
	{"tasks", "任务工作区", "tasks"},
	{"transcripts", "转录", "transcripts"},
	{"browser", "浏览器截图", "browser"},
	{"delegations", "委派产物", "delegations"},
	{"traffic", "流量记录", "traffic"},
	{"evidence", "证据", "evidence"},
	{"checkpoints", "检查点", "checkpoints"},
	{"baselines", "基线", "baselines"},
}

func storageCategoryByKey(key string) (storageCategory, bool) {
	for _, c := range storageCategories {
		if c.Key == key {
			return c, true
		}
	}
	return storageCategory{}, false
}

// storageItemRef addresses one entry: category + a single path element.
type storageItemRef struct {
	Category string `json:"category"`
	Name     string `json:"name"`
}

type storageItem struct {
	Category string    `json:"category"`
	Name     string    `json:"name"`
	Path     string    `json:"path"` // display path relative to <data>
	Kind     string    `json:"kind"` // dir | file
	Size     int64     `json:"size"`
	ModTime  time.Time `json:"mod_time"`
	// ConversationID is filled when the entry name is "conv-<id>", so the UI can
	// label the row with the conversation it belongs to.
	ConversationID int64 `json:"conversation_id,omitempty"`
}

// resolveChecked turns a ref into an absolute path, rejecting anything that
// escapes the category directory (separators, .., symlinks).
func (s *Server) resolveChecked(ref storageItemRef) (string, error) {
	cat, ok := storageCategoryByKey(ref.Category)
	if !ok {
		return "", fmt.Errorf("未知分类 %q", ref.Category)
	}
	name := strings.TrimSpace(ref.Name)
	if name == "" || name == "." || name == ".." ||
		strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return "", fmt.Errorf("非法条目名 %q", ref.Name)
	}
	root := filepath.Join(s.m.dir, cat.Path)
	abs := filepath.Join(root, name)
	if filepath.Dir(abs) != filepath.Clean(root) {
		return "", fmt.Errorf("路径越界")
	}
	return abs, nil
}

func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, ierr := d.Info(); ierr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func convIDFromName(name string) int64 {
	if !strings.HasPrefix(name, "conv-") {
		return 0
	}
	id, err := strconv.ParseInt(strings.TrimPrefix(name, "conv-"), 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

// storageList serves GET /api/storage/list.
func (s *Server) storageList(w http.ResponseWriter, r *http.Request) {
	items := make([]storageItem, 0, 64)
	var total int64
	byCategory := map[string]int64{}
	for _, cat := range storageCategories {
		root := filepath.Join(s.m.dir, cat.Path)
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			abs := filepath.Join(root, e.Name())
			info, ierr := e.Info()
			if ierr != nil {
				continue
			}
			size := info.Size()
			kind := "file"
			if e.IsDir() {
				kind = "dir"
				size = dirSize(abs)
			}
			items = append(items, storageItem{
				Category: cat.Key, Name: e.Name(),
				Path: filepath.ToSlash(filepath.Join(cat.Path, e.Name())),
				Kind: kind, Size: size, ModTime: info.ModTime(),
				ConversationID: convIDFromName(e.Name()),
			})
			total += size
			byCategory[cat.Key] += size
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ModTime.After(items[j].ModTime) })

	trashSize, trashCount := s.trashUsage()
	writeJSON(w, http.StatusOK, map[string]any{
		"items":       items,
		"categories":  storageCategories,
		"by_category": byCategory,
		"total":       total,
		"trash":       map[string]any{"size": trashSize, "count": trashCount},
		"data_dir":    s.m.dir,
		"note":        "这里是数据目录的磁盘占用：永久删除只删文件，不会删除数据库里的对话/任务记录；如需彻底清理请在对话菜单删除记录。",
	})
}

// ── trash ─────────────────────────────────────────────────────────────────

func (s *Server) trashDir() string { return filepath.Join(s.m.dir, "trash") }

type trashEntry struct {
	ID        string    `json:"id"`
	Category  string    `json:"category"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	TrashedAt time.Time `json:"trashed_at"`
}

func (s *Server) trashUsage() (int64, int) {
	entries, err := os.ReadDir(s.trashDir())
	if err != nil {
		return 0, 0
	}
	var total int64
	n := 0
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		n++
		total += dirSize(filepath.Join(s.trashDir(), e.Name()))
	}
	return total, n
}

func (s *Server) trashList(w http.ResponseWriter, r *http.Request) {
	entries, err := os.ReadDir(s.trashDir())
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := make([]trashEntry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		abs := filepath.Join(s.trashDir(), e.Name())
		info, ierr := e.Info()
		at := time.Time{}
		if ierr == nil {
			at = info.ModTime()
		}
		// Name format: <unix>-<category>-<name>
		category, name := "", e.Name()
		parts := strings.SplitN(e.Name(), "-", 3)
		if len(parts) == 3 {
			if _, cerr := strconv.ParseInt(parts[0], 10, 64); cerr == nil {
				category, name = parts[1], parts[2]
			}
		}
		out = append(out, trashEntry{ID: e.Name(), Category: category, Name: name,
			Size: dirSize(abs), TrashedAt: at})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TrashedAt.After(out[j].TrashedAt) })
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (s *Server) trashRestore(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := decode(r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	// Restoring a traffic entry writes back under <data>/traffic; release the
	// recorder's handles first, exactly like delete/trash/move.
	refs := make([]storageItemRef, 0, len(req.IDs))
	for _, id := range req.IDs {
		parts := strings.SplitN(id, "-", 3)
		if len(parts) != 3 {
			continue
		}
		if _, cerr := strconv.ParseInt(parts[0], 10, 64); cerr != nil {
			continue
		}
		refs = append(refs, storageItemRef{Category: parts[1], Name: parts[2]})
	}
	resume, perr := s.pauseTrafficForStorage(refs)
	if perr != nil {
		writeErr(w, http.StatusInternalServerError, "暂停流量记录失败："+perr.Error())
		return
	}
	restored, failed := 0, []string{}
	for _, id := range req.IDs {
		if strings.ContainsAny(id, `/\`) || id == "" || strings.HasPrefix(id, ".") {
			failed = append(failed, id)
			continue
		}
		parts := strings.SplitN(id, "-", 3)
		if len(parts) != 3 {
			failed = append(failed, id)
			continue
		}
		cat, ok := storageCategoryByKey(parts[1])
		if !ok {
			failed = append(failed, id)
			continue
		}
		src := filepath.Join(s.trashDir(), id)
		dst := filepath.Join(s.m.dir, cat.Path, parts[2])
		// A live viewer (e.g. the context meter polling /budget) recreates an empty
		// conversation directory via MkdirAll. If the only clash is such an empty
		// placeholder, drop it so restore succeeds; never overwrite real content.
		if info, err := os.Stat(dst); err == nil {
			empty := false
			if info.IsDir() {
				if entries, derr := os.ReadDir(dst); derr == nil && len(entries) == 0 {
					empty = true
				}
			}
			if !empty {
				failed = append(failed, id) // real name clash: never overwrite
				continue
			}
			if rerr := os.Remove(dst); rerr != nil {
				failed = append(failed, id)
				continue
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			failed = append(failed, id)
			continue
		}
		if err := os.Rename(src, dst); err != nil {
			failed = append(failed, id)
			continue
		}
		restored++
	}
	resp := map[string]any{"restored": restored, "failed": failed}
	if warning := resumeTraffic(resume); warning != "" {
		resp["warning"] = warning
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) trashEmpty(w http.ResponseWriter, r *http.Request) {
	var req struct {
		IDs []string `json:"ids"` // empty = empty the whole trash
	}
	_ = decode(r, &req)
	removed := 0
	if len(req.IDs) == 0 {
		entries, err := os.ReadDir(s.trashDir())
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"removed": 0})
			return
		}
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
				if os.RemoveAll(filepath.Join(s.trashDir(), e.Name())) == nil {
					removed++
				}
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
		return
	}
	for _, id := range req.IDs {
		if strings.ContainsAny(id, `/\`) || id == "" || strings.HasPrefix(id, ".") {
			continue
		}
		if os.RemoveAll(filepath.Join(s.trashDir(), id)) == nil {
			removed++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"removed": removed})
}

// ── actions ───────────────────────────────────────────────────────────────

func decodeStorageRefs(r *http.Request) ([]storageItemRef, string, error) {
	var req struct {
		Items  []storageItemRef `json:"items"`
		Target string           `json:"target"`
	}
	if err := decode(r, &req); err != nil {
		return nil, "", err
	}
	if len(req.Items) == 0 {
		return nil, "", errors.New("未选择条目")
	}
	if len(req.Items) > 200 {
		return nil, "", errors.New("一次最多操作 200 项")
	}
	return req.Items, strings.TrimSpace(req.Target), nil
}

// pauseTrafficForStorage releases the embedded recorder's proxy + SQLite handles
// before a filesystem operation under <data>/traffic. Windows keeps the index
// (WAL) open, so without this pause RemoveAll/Rename report "failed" even though
// the operator explicitly chose to delete storage. Returns a resume func; nil
// when no traffic entry is involved. Callers must resume before writing the
// response so a restart failure is visible.
func (s *Server) pauseTrafficForStorage(refs []storageItemRef) (func() error, error) {
	if s.m == nil {
		return nil, nil
	}
	for _, ref := range refs {
		if ref.Category == "traffic" {
			return s.m.PauseTraffic()
		}
	}
	return nil, nil
}

func resumeTraffic(resume func() error) string {
	if resume == nil {
		return ""
	}
	if err := resume(); err != nil {
		log.Printf("[storage] 流量记录器恢复失败: %v", err)
		return "流量记录器恢复失败：" + err.Error()
	}
	return ""
}

// storageTrash serves POST /api/storage/trash (move to <data>/trash).
func (s *Server) storageTrash(w http.ResponseWriter, r *http.Request) {
	refs, _, err := decodeStorageRefs(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	resume, perr := s.pauseTrafficForStorage(refs)
	if perr != nil {
		writeErr(w, http.StatusInternalServerError, "暂停流量记录失败："+perr.Error())
		return
	}
	moved, failed := 0, []string{}
	_ = os.MkdirAll(s.trashDir(), 0o755)
	for _, ref := range refs {
		abs, rerr := s.resolveChecked(ref)
		if rerr != nil {
			failed = append(failed, ref.Name)
			continue
		}
		if _, serr := os.Stat(abs); serr != nil {
			failed = append(failed, ref.Name)
			continue
		}
		dst := filepath.Join(s.trashDir(), fmt.Sprintf("%d-%s-%s", time.Now().UnixNano(), ref.Category, ref.Name))
		if err := os.Rename(abs, dst); err != nil {
			failed = append(failed, ref.Name)
			continue
		}
		moved++
	}
	resp := map[string]any{"trashed": moved, "failed": failed}
	if warning := resumeTraffic(resume); warning != "" {
		resp["warning"] = warning
	}
	writeJSON(w, http.StatusOK, resp)
}

// storageDelete serves POST /api/storage/delete (permanent).
func (s *Server) storageDelete(w http.ResponseWriter, r *http.Request) {
	refs, _, err := decodeStorageRefs(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	resume, perr := s.pauseTrafficForStorage(refs)
	if perr != nil {
		writeErr(w, http.StatusInternalServerError, "暂停流量记录失败："+perr.Error())
		return
	}
	removed, failed := 0, []string{}
	for _, ref := range refs {
		abs, rerr := s.resolveChecked(ref)
		if rerr != nil {
			failed = append(failed, ref.Name)
			continue
		}
		if err := os.RemoveAll(abs); err != nil {
			failed = append(failed, ref.Name)
			continue
		}
		removed++
	}
	resp := map[string]any{"deleted": removed, "failed": failed}
	if warning := resumeTraffic(resume); warning != "" {
		resp["warning"] = warning
	}
	writeJSON(w, http.StatusOK, resp)
}

func validateCopyTarget(target string) error {
	if target == "" {
		return errors.New("目标目录不能为空")
	}
	if !filepath.IsAbs(target) {
		return errors.New("目标目录必须是绝对路径")
	}
	info, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("目标目录不可用：%v", err)
	}
	if !info.IsDir() {
		return errors.New("目标不是目录")
	}
	return nil
}

func copyPath(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return filepath.WalkDir(src, func(path string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			rel, rerr := filepath.Rel(src, path)
			if rerr != nil {
				return rerr
			}
			out := filepath.Join(dst, rel)
			if d.IsDir() {
				return os.MkdirAll(out, 0o755)
			}
			in, oerr := os.Open(path)
			if oerr != nil {
				return oerr
			}
			defer in.Close()
			wf, oerr := os.OpenFile(out, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
			if oerr != nil {
				return oerr
			}
			defer wf.Close()
			_, cerr := io.Copy(wf, in)
			return cerr
		})
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

// storageCopy serves POST /api/storage/copy {items, target}.
func (s *Server) storageCopy(w http.ResponseWriter, r *http.Request) {
	refs, target, err := decodeStorageRefs(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateCopyTarget(target); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	resume, perr := s.pauseTrafficForStorage(refs)
	if perr != nil {
		writeErr(w, http.StatusInternalServerError, "暂停流量记录失败："+perr.Error())
		return
	}
	copied, failed := 0, []string{}
	for _, ref := range refs {
		abs, rerr := s.resolveChecked(ref)
		if rerr != nil {
			failed = append(failed, ref.Name)
			continue
		}
		dst := filepath.Join(target, ref.Category+"-"+ref.Name)
		if _, serr := os.Stat(dst); serr == nil {
			failed = append(failed, ref.Name) // never overwrite
			continue
		}
		if err := copyPath(abs, dst); err != nil {
			failed = append(failed, ref.Name)
			continue
		}
		copied++
	}
	resp := map[string]any{"copied": copied, "failed": failed}
	if warning := resumeTraffic(resume); warning != "" {
		resp["warning"] = warning
	}
	writeJSON(w, http.StatusOK, resp)
}

// storageMove serves POST /api/storage/move {items, target}.
func (s *Server) storageMove(w http.ResponseWriter, r *http.Request) {
	refs, target, err := decodeStorageRefs(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := validateCopyTarget(target); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	resume, perr := s.pauseTrafficForStorage(refs)
	if perr != nil {
		writeErr(w, http.StatusInternalServerError, "暂停流量记录失败："+perr.Error())
		return
	}
	moved, failed := 0, []string{}
	for _, ref := range refs {
		abs, rerr := s.resolveChecked(ref)
		if rerr != nil {
			failed = append(failed, ref.Name)
			continue
		}
		dst := filepath.Join(target, ref.Category+"-"+ref.Name)
		if _, serr := os.Stat(dst); serr == nil {
			failed = append(failed, ref.Name)
			continue
		}
		// Rename works within a volume; fall back to copy+remove across volumes.
		if err := os.Rename(abs, dst); err != nil {
			if cerr := copyPath(abs, dst); cerr != nil {
				failed = append(failed, ref.Name)
				continue
			}
			if rerr := os.RemoveAll(abs); rerr != nil {
				failed = append(failed, ref.Name)
				continue
			}
		}
		moved++
	}
	resp := map[string]any{"moved": moved, "failed": failed}
	if warning := resumeTraffic(resume); warning != "" {
		resp["warning"] = warning
	}
	writeJSON(w, http.StatusOK, resp)
}

// storagePickDir opens the native Windows folder picker so the operator can
// choose a copy/move target without typing a path.
func (s *Server) storagePickDir(w http.ResponseWriter, r *http.Request) {
	if runtime.GOOS != "windows" {
		writeErr(w, http.StatusBadRequest, "仅 Windows 支持弹出目录选择框")
		return
	}
	const script = `Add-Type -AssemblyName System.Windows.Forms
$d = New-Object System.Windows.Forms.FolderBrowserDialog
$d.Description = '选择目标目录'
$d.ShowNewFolderButton = $true
if ($d.ShowDialog() -eq [System.Windows.Forms.DialogResult]::OK) { [Console]::Out.Write($d.SelectedPath) }`
	out, err := exec.Command("powershell.exe", "-NoProfile", "-STA", "-Command", script).Output()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "无法打开目录选择框: "+err.Error())
		return
	}
	path := strings.TrimSpace(string(out))
	writeJSON(w, http.StatusOK, map[string]any{"path": path, "cancelled": path == ""})
}
