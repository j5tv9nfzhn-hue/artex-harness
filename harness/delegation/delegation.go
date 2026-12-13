// Package delegation tracks one task's delegated subagent runs.
//
// Why it exists: the console used to infer delegation state by pairing Agent
// tool_use/tool_result activity rows. A background delegation breaks that
// assumption — the tool returns immediately with a task id, and the result lands
// minutes later. This package is the authoritative in-process registry for both
// synchronous and background delegations, and produces the completion
// notifications the parent conversation consumes.
//
// Design boundary (ADR-0005): this is still ONE conversational agent deciding
// to delegate. There are no teams, no leader/member mailboxes, no cross-session
// orchestration. A delegation is a unit of work the agent chose to spawn.
package delegation

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Status is the lifecycle state of one delegation.
type Status string

const (
	StatusRunning Status = "running"
	StatusDone    Status = "done"
	StatusFailed  Status = "failed"
	StatusKilled  Status = "killed"
	// StatusInterrupted: 进程重启时 journal 里仍为 running 的委派被 Restore 标记为
	// 此状态（不再直接判 failed）：运行时（agent 层）随后用 Resume 重新派发后台委派
	// 并继续，前台委派则由 FailInterrupted 显式落 failed。它算「终态」仅为并发计数
	// 口径（不占在跑名额）；语义上仍可经 Resume 回到 running。
	StatusInterrupted Status = "interrupted"
)

func (s Status) Terminal() bool { return s != StatusRunning }

// Record is an immutable snapshot of one delegation for the API/panel.
type Record struct {
	ID          string    `json:"id"`
	AgentType   string    `json:"agent_type"`
	Prompt      string    `json:"prompt"`
	Description string    `json:"description,omitempty"`
	Status      Status    `json:"status"`
	Background  bool      `json:"background"`
	StartedAt   time.Time `json:"started_at"`
	EndedAt     time.Time `json:"ended_at,omitempty"`
	DurationMS  int64     `json:"duration_ms"`
	OutputPath  string    `json:"output_path,omitempty"`
	Result      string    `json:"result,omitempty"`
	Error       string    `json:"error,omitempty"`
	WorkDir     string    `json:"work_dir,omitempty"`
	AgentID     string    `json:"agent_id,omitempty"` // sidechain transcript id
	// Live is the running child's in-progress text and current tool. Empty for
	// terminal records (the Result holds the final answer); never journaled.
	Live     string `json:"live,omitempty"`
	LiveTool string `json:"live_tool,omitempty"`
	LiveKind string `json:"live_kind,omitempty"`
	// Reclaimed marks a delegation whose isolated work directory was removed by
	// the retention sweep (TTL). The record itself is kept — it is the audit
	// trail and the console still lists it; only the scratch directory is gone.
	Reclaimed bool `json:"reclaimed,omitempty"`
	// Refused marks a delegation whose final text was a model content refusal
	// (harness/refusal.Detect), rather than an ordinary failure: the subagent said
	// no instead of doing the work. Status is untouched — a refused run is
	// still StatusFailed when it errored, StatusDone when it answered with
	// refusal text — so front-end and statistics keep reading Status, and
	// Refused is the extra signal that says *why* it ended that way.
	Refused bool `json:"refused,omitempty"`
	// Notified marks that this background delegation's completion notification
	// was successfully handed to the parent (outbox ack, opencode-style).
	// Journaled so a restart can reconstruct still-pending notifications for
	// terminal background records instead of losing them with the in-memory
	// queue. Records predating this field are backfilled on first Restore
	// (see notifiedEpochFile) so history is not re-notified.
	Notified bool `json:"notified,omitempty"`
}

// notifiedEpochFile marks that this journal's pre-ack history has been
// backfilled as notified; its presence enables pending reconstruction.
const notifiedEpochFile = ".notified-epoch"

type entry struct {
	rec    Record
	cancel context.CancelFunc
	// notes are user instructions inserted while the child runs; they are
	// consumed by the child's PendingNotes poll at a tool-turn boundary. Kept
	// in memory only: the durable operator intent is the conversation activity
	// row written by the server, and a restart cannot deliver into a dead run.
	notes []string
	// live is the in-progress stream of a running child: text deltas and the
	// current tool. It is deliberately NOT journaled — it is ephemeral UI state,
	// and persisting token deltas would bloat the journal for no audit value.
	live liveState
}

// liveState is the streaming preview of one running delegation.
type liveState struct {
	text  strings.Builder // assistant text of the current model turn
	kind  string          // "text" | "thinking"
	tool  string          // tool currently executing, if any
	steps int
}

// Notification is what the parent conversation receives when a background
// delegation finishes. It deliberately carries the output path, not the full
// body — the model reads it on demand with Read/TaskOutput.
type Notification struct {
	TaskID     string `json:"task_id"`
	AgentType  string `json:"agent_type"`
	Status     Status `json:"status"`
	OutputPath string `json:"output_path"`
	Summary    string `json:"summary"`
}

func (n Notification) String() string {
	return fmt.Sprintf("<task-notification>\n"+
		"  <task-id>%s</task-id>\n"+
		"  <agent-type>%s</agent-type>\n"+
		"  <status>%s</status>\n"+
		"  <output-file>%s</output-file>\n"+
		"  <summary>%s</summary>\n"+
		"</task-notification>",
		n.TaskID, n.AgentType, n.Status, n.OutputPath, n.Summary)
}

// Registry owns the delegations for ONE task. Safe for concurrent use.
//
// Durability: records are journaled to <outputDir>/delegations.jsonl so that a
// process restart keeps the audit trail. Live cancel functions cannot survive a
// restart (there is no process to cancel into), so a restored record is always
// terminal — see Restore.
type Registry struct {
	mu      sync.Mutex
	entries map[string]*entry
	order   []string
	pending []Notification
	dir     string // output directory
	seq     int
	// Testable I/O boundaries; nil uses the filesystem and package logger.
	openJournal  func(string) (io.WriteCloser, error)
	journalError func(string, error)
}

// New creates a registry. outputDir is where per-delegation result files are
// written; it is created lazily on the first background delegation.
func New(outputDir string) *Registry {
	return &Registry{entries: map[string]*entry{}, dir: outputDir}
}

// journalPath is where this registry's records are persisted for restart
// recovery. It lives beside the result bodies so deleting a task's data
// directory also drops its journal.
func (r *Registry) journalPath() string {
	if r.dir == "" {
		return ""
	}
	return filepath.Join(r.dir, "delegations.jsonl")
}

// persistLocked appends the current snapshot of ONE record. The journal is a
// line-per-version log (not a rewrite): a crash mid-write loses at most the last
// line, and Restore keeps the last version of each id. Caller holds r.mu.
//
// Best-effort by design: a read-only or full disk must not break delegation
// execution. Every failure is diagnosed; an in-memory update is not a durability
// acknowledgement. Diagnostics never include prompts or result bodies.
func (r *Registry) persistLocked(id string) {
	path := r.journalPath()
	if path == "" {
		return
	}
	e, ok := r.entries[id]
	if !ok {
		return
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		r.reportJournalError("mkdir", err)
		return
	}
	line, err := json.Marshal(e.rec)
	if err != nil {
		r.reportJournalError("marshal", err)
		return
	}
	open := r.openJournal
	if open == nil {
		open = func(path string) (io.WriteCloser, error) {
			return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		}
	}
	f, err := open(path)
	if err != nil {
		r.reportJournalError("open", err)
		return
	}
	data := append(line, '\n')
	n, err := f.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err != nil {
		r.reportJournalError("write", err)
	}
	if err := f.Close(); err != nil {
		r.reportJournalError("close", err)
	}
}

func (r *Registry) reportJournalError(operation string, err error) {
	if r.journalError != nil {
		r.journalError(operation, err)
		return
	}
	log.Printf("[delegation] journal %s failed: %v; restart recovery may be incomplete", operation, err)
}

// Restore loads journaled records for this task. Records that were still
// "running" when the process died are marked interrupted for relaunch by the
// agent layer (ADR-0006); terminal background records whose completion was
// never acked get their pending notification reconstructed (outbox).
//
// Idempotent: calling it twice does not duplicate records.
func (r *Registry) Restore() (int, error) {
	path := r.journalPath()
	if path == "" {
		return 0, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			// Fresh journal: establish the notified-epoch now so records
			// finishing from here on are eligible for reconstruction (the
			// backfill branch below only runs when a journal exists).
			_ = os.MkdirAll(r.dir, 0o755)
			_ = os.WriteFile(filepath.Join(r.dir, notifiedEpochFile), []byte("1"), 0o644)
			return 0, nil
		}
		return 0, err
	}
	type kv struct {
		id  string
		rec Record
	}
	var seqRecs []kv
	seen := map[string]int{}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec Record
		if err := json.Unmarshal([]byte(line), &rec); err != nil || rec.ID == "" {
			continue // torn or foreign line: skip rather than fail the whole restore
		}
		if i, ok := seen[rec.ID]; ok {
			seqRecs[i].rec = rec // last version wins
			continue
		}
		seen[rec.ID] = len(seqRecs)
		seqRecs = append(seqRecs, kv{id: rec.ID, rec: rec})
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	restored := 0
	for _, item := range seqRecs {
		rec := item.rec
		if _, exists := r.entries[rec.ID]; exists {
			continue
		}
		if !rec.Status.Terminal() {
			// ADR-0006 重启续跑：不再直接判 failed。标记 interrupted 并落 journal，
			// 由 agent 层在启动恢复时重派后台委派（Resume）续跑同一条记录。
			rec.Status = StatusInterrupted
			rec.Error = "进程重启：该委派随进程中断，等待自动恢复重派"
			if rec.EndedAt.IsZero() {
				rec.EndedAt = rec.StartedAt
			}
			rec.DurationMS = rec.EndedAt.Sub(rec.StartedAt).Milliseconds()
			r.entries[rec.ID] = &entry{rec: rec}
			r.persistLocked(rec.ID)
		} else {
			r.entries[rec.ID] = &entry{rec: rec}
		}
		r.order = append(r.order, rec.ID)
		if n, err := strconv.Atoi(strings.TrimPrefix(rec.ID, "d")); err == nil && n > r.seq {
			r.seq = n
		}
		restored++
	}
	// Outbox reconstruction (opencode-style): terminal BACKGROUND records whose
	// completion was never acked (Notified=false) get their pending
	// notification rebuilt here, so a crash between finish and parent delivery
	// does not silently swallow the result. First Restore on a legacy journal
	// backfills every existing terminal record as notified (epoch marker) —
	// those deliveries already happened (or are ancient history) and must not
	// re-fire; only records finishing after the marker can be unacked.
	epochPath := filepath.Join(r.dir, notifiedEpochFile)
	if _, err := os.Stat(epochPath); os.IsNotExist(err) {
		for _, id := range r.order {
			if e, ok := r.entries[id]; ok && e.rec.Background && e.rec.Status.Terminal() && e.rec.Status != StatusInterrupted && !e.rec.Notified {
				e.rec.Notified = true
				r.persistLocked(id)
			}
		}
		_ = os.WriteFile(epochPath, []byte("1"), 0o644)
	} else {
		for _, id := range r.order {
			e, ok := r.entries[id]
			if !ok || !e.rec.Background || e.rec.Notified || !e.rec.Status.Terminal() || e.rec.Status == StatusInterrupted {
				continue
			}
			r.pending = append(r.pending, Notification{
				TaskID: e.rec.ID, AgentType: e.rec.AgentType, Status: e.rec.Status,
				OutputPath: e.rec.OutputPath, Summary: clip(e.rec.Result, 1500),
			})
		}
	}
	sort.SliceStable(r.order, func(i, j int) bool { return seqOf(r.order[i]) < seqOf(r.order[j]) })
	return restored, nil
}

// Interrupted returns the records Restore marked interrupted (process died
// while they were running), in journal order. The agent layer relaunches the
// background ones at startup; foreground ones are failed explicitly.
func (r *Registry) Interrupted() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Record
	for _, id := range r.order {
		if e, ok := r.entries[id]; ok && e.rec.Status == StatusInterrupted {
			out = append(out, e.rec)
		}
	}
	return out
}

// Resume flips an interrupted record back to running for relaunch. Returns
// false when the record is unknown or not interrupted. The original
// StartedAt/Prompt/WorkDir are kept — it is the same delegation continuing,
// and the journal keeps the full audit trail of both attempts.
func (r *Registry) Resume(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || e.rec.Status != StatusInterrupted {
		return false
	}
	e.rec.Status = StatusRunning
	e.rec.Error = ""
	e.rec.EndedAt = time.Time{}
	e.rec.DurationMS = 0
	r.persistLocked(id)
	return true
}

// FailInterrupted seals an interrupted record as failed without a relaunch
// (used for foreground delegations, whose parent turn resumes separately and
// may re-dispatch on its own judgement).
func (r *Registry) FailInterrupted(id, errText string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || e.rec.Status != StatusInterrupted {
		return false
	}
	e.rec.Status = StatusFailed
	e.rec.Error = errText
	e.rec.EndedAt = time.Now()
	e.rec.DurationMS = e.rec.EndedAt.Sub(e.rec.StartedAt).Milliseconds()
	r.persistLocked(id)
	return true
}

func seqOf(id string) int {
	n, err := strconv.Atoi(strings.TrimPrefix(id, "d"))
	if err != nil {
		return 0
	}
	return n
}

// SweepStats reports what a retention pass did.
type SweepStats struct {
	Scanned   int `json:"scanned"`
	Reclaimed int `json:"reclaimed"`
	Kept      int `json:"kept"`
	Failed    int `json:"failed"`
}

// Sweep removes isolated work directories of TERMINAL delegations older than
// olderThan. This is the retention policy the Sprint 3 notes listed as missing:
// a long-running task used to accumulate one directory per delegation forever.
//
// Rules (deliberate, so the operator can predict it):
//   - running delegations are never touched;
//   - the result body (content-addressed, in the parent dir) is never touched —
//     only the scratch directory under <outputDir>/<id>/;
//   - the record stays in the registry (marked Reclaimed) so the panel keeps
//     showing what happened;
//   - olderThan <= 0 disables the sweep.
func (r *Registry) Sweep(now time.Time, olderThan time.Duration) SweepStats {
	var st SweepStats
	if olderThan <= 0 || r.dir == "" {
		return st
	}
	type victim struct {
		id  string
		dir string
	}
	var victims []victim
	r.mu.Lock()
	for id, e := range r.entries {
		if !e.rec.Status.Terminal() {
			continue
		}
		st.Scanned++
		if e.rec.Reclaimed {
			continue
		}
		if e.rec.WorkDir == "" {
			continue
		}
		ended := e.rec.EndedAt
		if ended.IsZero() {
			ended = e.rec.StartedAt
		}
		if now.Sub(ended) < olderThan {
			st.Kept++
			continue
		}
		victims = append(victims, victim{id: id, dir: e.rec.WorkDir})
	}
	r.mu.Unlock()

	for _, v := range victims {
		// Refuse to walk outside the delegation store: WorkDir is registry data and
		// must never be able to point the sweep at the task workspace or "/".
		if clean := filepath.Clean(v.dir); !strings.HasPrefix(clean, filepath.Clean(r.dir)+string(os.PathSeparator)) {
			continue
		}
		if err := os.RemoveAll(v.dir); err != nil {
			st.Failed++
			continue
		}
		r.mu.Lock()
		if e, ok := r.entries[v.id]; ok {
			e.rec.Reclaimed = true
			e.rec.WorkDir = ""
			r.persistLocked(v.id)
		}
		r.mu.Unlock()
		st.Reclaimed++
	}
	return st
}

// Start registers a delegation before its goroutine begins. The returned id is
// what the Agent tool gives the model for a background run.
func (r *Registry) Start(agentType, prompt, description, workDir string, background bool, started time.Time) string {
	id, _ := r.tryStart(agentType, prompt, description, workDir, background, started, 0)
	return id
}

// MaxParallelError is returned by TryStart when the per-task delegation cap is
// reached. The Agent tool surfaces it to the model, which then waits for a
// running child to finish instead of spawning more.
type MaxParallelError struct{ Max int }

func (e *MaxParallelError) Error() string {
	return fmt.Sprintf("子代理并发已达上限 %d：请等已有子代理完成，不要继续派发新的子代理。", e.Max)
}

func (r *Registry) runningLocked() int {
	n := 0
	for _, e := range r.entries {
		if !e.rec.Status.Terminal() {
			n++
		}
	}
	return n
}

// TryStart is Start with a concurrency cap (0 = unlimited). It returns
// MaxParallelError when the cap is already reached, so the caller can tell the
// model instead of silently queueing unbounded work.
func (r *Registry) TryStart(agentType, prompt, description, workDir string, background bool, started time.Time, max int) (string, error) {
	return r.tryStart(agentType, prompt, description, workDir, background, started, max)
}

func (r *Registry) tryStart(agentType, prompt, description, workDir string, background bool, started time.Time, max int) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if max > 0 && r.runningLocked() >= max {
		return "", &MaxParallelError{Max: max}
	}
	r.seq++
	id := fmt.Sprintf("d%d", r.seq)
	if started.IsZero() {
		started = time.Now()
	}
	r.entries[id] = &entry{rec: Record{
		ID: id, AgentType: agentType, Prompt: prompt, Description: description,
		Status: StatusRunning, Background: background, StartedAt: started, WorkDir: workDir,
	}}
	r.order = append(r.order, id)
	r.persistLocked(id)
	return id, nil
}

// AttachCancel stores the cancel func for a running delegation.
func (r *Registry) AttachCancel(id string, cancel context.CancelFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		e.cancel = cancel
	}
}

// InjectNote queues one user instruction for a running delegation. The child's
// loop polls it at every tool-turn boundary and injects it as a user message.
// Returns false when the delegation is unknown or already terminal — the
// caller must surface that instead of silently dropping the instruction.
func (r *Registry) InjectNote(id, text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || e.rec.Status != StatusRunning {
		return false
	}
	e.notes = append(e.notes, text)
	return true
}

// DrainNotes returns and clears queued insert instructions for one delegation.
// The child's PendingNotes poll calls it at each boundary; the delegation finish
// path calls it once more so undelivered instructions can be redirected to the
// parent instead of vanishing.
func (r *Registry) DrainNotes(id string) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || len(e.notes) == 0 {
		return nil
	}
	notes := e.notes
	e.notes = nil
	return notes
}

// PendingNoteCount reports how many insert instructions are still waiting for a
// boundary (shown by the subagent panel).
func (r *Registry) PendingNoteCount(id string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		return len(e.notes)
	}
	return 0
}

// LiveDelta appends a text/thinking delta to a running delegation's preview.
// At the start of a new model turn the host calls ResetLive first.
func (r *Registry) LiveDelta(id, kind, delta string) {
	if delta == "" || kind == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || e.rec.Status.Terminal() {
		return
	}
	if e.live.kind != kind {
		e.live.text.Reset()
		e.live.kind = kind
	}
	// Cap the preview so a runaway child cannot exhaust memory; the durable
	// transcript still keeps everything.
	if e.live.text.Len() < 64<<10 {
		e.live.text.WriteString(delta)
	}
}

// LiveTool records the tool a running delegation is executing.
func (r *Registry) LiveTool(id, tool string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok && !e.rec.Status.Terminal() {
		e.live.tool = tool
	}
}

// ResetLive clears the preview at a model-turn boundary.
func (r *Registry) ResetLive(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		e.live.text.Reset()
		e.live.kind = ""
		e.live.tool = ""
	}
}

// livePreview returns the current preview for a record (caller holds r.mu).
func livePreview(e *entry) string {
	if e.live.text.Len() == 0 {
		return ""
	}
	return e.live.text.String()
}

// Finish records a terminal state. It is idempotent: a delegation finished
// twice (e.g. kill racing with completion) keeps the first terminal state.
func (r *Registry) Finish(id string, status Status, result, errText string) {
	r.FinishWithRefused(id, status, result, errText, false)
}

// FinishWithRefused is Finish plus the refusal mark: refused=true when the
// delegation's final text was a model content refusal rather than an
// ordinary failure. The journal persists the flag automatically (Record is
// marshalled whole), so a restarted process still lists it.
func (r *Registry) FinishWithRefused(id string, status Status, result, errText string, refused bool) {
	r.finish(id, status, result, errText, refused, true)
}

// finish records a terminal state. notify=false is used when the parent
// conversation is being deleted: the parent is gone, so queueing a completion
// notification can only race the DELETE and fail with a foreign-key error.
func (r *Registry) finish(id string, status Status, result, errText string, refused, notify bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok || e.rec.Status.Terminal() {
		return
	}
	e.rec.Status = status
	e.rec.Result = result
	e.rec.Error = errText
	e.rec.Refused = refused
	e.rec.EndedAt = time.Now()
	e.rec.DurationMS = e.rec.EndedAt.Sub(e.rec.StartedAt).Milliseconds()
	if e.cancel != nil {
		e.cancel()
	}
	if e.rec.Background && notify {
		r.pending = append(r.pending, Notification{
			TaskID: id, AgentType: e.rec.AgentType, Status: status,
			OutputPath: e.rec.OutputPath, Summary: clip(result, 1500), // 通知正文带到 1500 字：父级无需为读结果多花一次工具调用即可行动；全文仍在 output-file
		})
	}
	r.persistLocked(id)
}

// Kill terminates a running delegation. Returns false if unknown/terminal.
func (r *Registry) Kill(id string) bool { return r.kill(id, true) }

// KillSilent terminates a running delegation without queueing a completion
// notification. The conversation delete/archive path uses it: the parent row
// disappears immediately afterwards, so a notification would race the DELETE
// and hit conversation_activities' foreign key.
func (r *Registry) KillSilent(id string) bool { return r.kill(id, false) }

func (r *Registry) kill(id string, notify bool) bool {
	r.mu.Lock()
	e, ok := r.entries[id]
	if !ok || e.rec.Status.Terminal() {
		r.mu.Unlock()
		return false
	}
	cancel := e.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.finish(id, StatusKilled, "", "delegation stopped by operator", false, notify)
	return true
}

// SetOutputPath records where a delegation's result body is stored.
func (r *Registry) SetOutputPath(id, path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		e.rec.OutputPath = path
		r.persistLocked(id)
	}
}

// SetWorkDir rebinds a delegation's working directory. The runtime calls this
// to move a background run into an isolated directory (outside the task
// workspace, so concurrent delegations and their file writes never pollute the
// parent's file tree / DIFF / checkpoints).
func (r *Registry) SetWorkDir(id, dir string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		e.rec.WorkDir = dir
		r.persistLocked(id)
	}
}

// SetAgentID attaches the sidechain transcript id once the child run has one.
func (r *Registry) SetAgentID(id, agentID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if e, ok := r.entries[id]; ok {
		e.rec.AgentID = agentID
		r.persistLocked(id)
	}
}

// WriteOutput persists a delegation result body (content-addressed by hash so
// repeated identical results do not pile up) and returns its path.
func (r *Registry) WriteOutput(id, body string) (string, error) {
	if r.dir == "" {
		return "", fmt.Errorf("no output directory configured")
	}
	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		return "", err
	}
	h := sha256.Sum256([]byte(body))
	name := hex.EncodeToString(h[:12]) + ".txt"
	path := filepath.Join(r.dir, name)
	if _, err := os.Stat(path); err == nil {
		r.SetOutputPath(id, path)
		return path, nil
	}
	tmp, err := os.CreateTemp(r.dir, ".out-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", err
	}
	r.SetOutputPath(id, path)
	return path, nil
}

// DrainNotifications returns and clears the pending completion notifications.
func (r *Registry) DrainNotifications() []Notification {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]Notification(nil), r.pending...)
	r.pending = nil
	return out
}

// MarkNotified records successful hand-off of the given delegations'
// completion notifications to the parent (outbox ack). Journaled per record
// so Restore only reconstructs notifications that were never delivered.
// Callers invoke it after the parent accepted the block, before draining.
func (r *Registry) MarkNotified(ids ...string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if e, ok := r.entries[id]; ok && !e.rec.Notified {
			e.rec.Notified = true
			r.persistLocked(id)
		}
	}
}

// PeekNotifications returns notifications without clearing them (for the API).
func (r *Registry) PeekNotifications() []Notification {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Notification(nil), r.pending...)
}

// List returns all delegations in start order, with live elapsed time for
// running ones.
func (r *Registry) List() []Record {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := time.Now()
	out := make([]Record, 0, len(r.order))
	for _, id := range r.order {
		e := r.entries[id]
		rec := e.rec
		if !rec.Status.Terminal() {
			rec.DurationMS = now.Sub(rec.StartedAt).Milliseconds()
			rec.Live = livePreview(e)
			rec.LiveTool = e.live.tool
			rec.LiveKind = e.live.kind
		}
		out = append(out, rec)
	}
	return out
}

// Get returns one delegation (copy) by id.
func (r *Registry) Get(id string) (Record, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[id]
	if !ok {
		return Record{}, false
	}
	rec := e.rec
	if !rec.Status.Terminal() {
		rec.Live = livePreview(e)
		rec.LiveTool = e.live.tool
		rec.LiveKind = e.live.kind
	}
	return rec, true
}

// Summary counts delegations by status.
func (r *Registry) Summary() map[Status]int {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[Status]int{}
	for _, e := range r.entries {
		out[e.rec.Status]++
	}
	return out
}

// RunningCount reports how many delegations are still live. Shutdown uses it as
// part of the drain condition: a detached subagent outlives its parent turn, so
// waiting only for the parent's LLM call would let it keep writing after exit.
func (r *Registry) RunningCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.runningLocked()
}

// KillAll cancels every live delegation in this registry. Called after the
// bounded shutdown drain expires; returning the count makes the log actionable.
func (r *Registry) KillAll() int {
	r.mu.Lock()
	ids := make([]string, 0)
	for id, e := range r.entries {
		if !e.rec.Status.Terminal() {
			ids = append(ids, id)
		}
	}
	r.mu.Unlock()
	killed := 0
	for _, id := range ids {
		if r.Kill(id) {
			killed++
		}
	}
	return killed
}

// Global is a process-wide map of taskID → Registry, so the HTTP layer and the
// agent runtime (which are different objects) see the same delegations.
var Global = &global{regs: map[string]*Registry{}}

type global struct {
	mu   sync.Mutex
	regs map[string]*Registry
}

// For returns (creating if needed) the registry for a task. outputDir is used
// only on first creation. A newly created registry is seeded from its on-disk
// journal, so a restarted process still lists the delegations it had (they come
// back terminal — see Restore).
func (g *global) For(taskID, outputDir string) *Registry {
	g.mu.Lock()
	if r, ok := g.regs[taskID]; ok {
		g.mu.Unlock()
		return r
	}
	r := New(outputDir)
	g.regs[taskID] = r
	g.mu.Unlock()

	// Do the file IO outside the global lock: restoring one task must not block
	// every other task's registry lookup.
	if _, err := r.Restore(); err != nil {
		log.Printf("[delegation] 任务 %s 的委派journal恢复失败: %v", taskID, err)
	}
	return r
}

// SweepAll applies the retention policy to every known task registry. Returns
// the number of isolated directories removed.
func (g *global) SweepAll(now time.Time, olderThan time.Duration) int {
	g.mu.Lock()
	regs := make([]*Registry, 0, len(g.regs))
	for _, r := range g.regs {
		regs = append(regs, r)
	}
	g.mu.Unlock()

	removed := 0
	for _, r := range regs {
		removed += r.Sweep(now, olderThan).Reclaimed
	}
	return removed
}

// RunningCount sums live delegations across every task registry.
func (g *global) RunningCount() int {
	g.mu.Lock()
	regs := make([]*Registry, 0, len(g.regs))
	for _, r := range g.regs {
		regs = append(regs, r)
	}
	g.mu.Unlock()
	n := 0
	for _, r := range regs {
		n += r.RunningCount()
	}
	return n
}

// KillAll cancels every live delegation on process shutdown. Parent cancellation
// deliberately does not reach detached subagents, so this is the only reliable
// way to stop them once the drain window is over.
func (g *global) KillAll() int {
	g.mu.Lock()
	regs := make([]*Registry, 0, len(g.regs))
	for _, r := range g.regs {
		regs = append(regs, r)
	}
	g.mu.Unlock()
	killed := 0
	for _, r := range regs {
		killed += r.KillAll()
	}
	return killed
}

// Drop removes a task's registry (task deleted / shutdown).
func (g *global) Drop(taskID string) {
	g.mu.Lock()
	delete(g.regs, taskID)
	g.mu.Unlock()
}

// Peek returns an existing registry without creating one (for read-only views).
func (g *global) Peek(taskID string) *Registry {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.regs[taskID]
}

// ToJSON is a small helper for activity metadata payloads.
func ToJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func clip(s string, n int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// SortedIDs is exported for tests/API determinism checks.
func (r *Registry) SortedIDs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.order...)
	sort.Strings(out)
	return out
}
