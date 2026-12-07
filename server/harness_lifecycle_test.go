package server

import (
	"context"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/agentsdk"
	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/protocol"
	"github.com/Autumn-27/norma/transcript"
)

type harnessLifecycleCall struct {
	request   agentsdk.CompletionRequest
	reply     chan string
	cancelled chan struct{}
}

// Each request reaches the actual HarnessAgent/session/transcript path. Replies
// and cancellation unwind are controlled independently to exercise fast resume.
type harnessLifecycleProvider struct {
	calls      chan *harnessLifecycleCall
	cancelGate <-chan struct{}
}

func (p *harnessLifecycleProvider) Stream(ctx context.Context, req agentsdk.CompletionRequest) iter.Seq2[agentsdk.StreamEvent, error] {
	return func(yield func(agentsdk.StreamEvent, error) bool) {
		call := &harnessLifecycleCall{request: req, reply: make(chan string, 1), cancelled: make(chan struct{})}
		if !yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStart}, nil) ||
			!yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: "partial lifecycle answer\n"}, nil) {
			return
		}
		select {
		case p.calls <- call:
		case <-ctx.Done():
			return
		}
		select {
		case answer := <-call.reply:
			if !yield(agentsdk.StreamEvent{Type: agentsdk.SETextDelta, Text: answer}, nil) ||
				!yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageDelta, StopReason: "end_turn"}, nil) {
				return
			}
			yield(agentsdk.StreamEvent{Type: agentsdk.SEMessageStop}, nil)
		case <-ctx.Done():
			close(call.cancelled)
			if p.cancelGate != nil {
				<-p.cancelGate
			}
			yield(agentsdk.StreamEvent{}, ctx.Err())
		}
	}
}

func (p *harnessLifecycleProvider) Complete(ctx context.Context, req agentsdk.CompletionRequest) (agentsdk.Message, string, agentsdk.Usage, error) {
	return accumulateStreamForTest(ctx, p.Stream, req)
}

type harnessLifecycleFixture struct {
	t        *testing.T
	m        *Manager
	s        *Server
	p        *harnessLifecycleProvider
	managers []*Manager
	servers  []*Server
	cancels  []context.CancelFunc
	taskIDs  []string
}

func newHarnessLifecycleFixture(t *testing.T, cancelGate <-chan struct{}) *harnessLifecycleFixture {
	t.Helper()
	// Never fall back to a developer's config file/database. The coordinator
	// supplies a scratch PostgreSQL DSN explicitly for this integration suite.
	if strings.TrimSpace(os.Getenv("HARNESS_PG_DSN")) == "" {
		t.Skip("set HARNESS_PG_DSN to an isolated PostgreSQL database for lifecycle tests")
	}
	m, err := NewManager(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	f := &harnessLifecycleFixture{t: t, m: m, managers: []*Manager{m}}
	enabled, limit := m.ConcurrencyLimit()
	oldAugment, oldResolve, oldPrompt := agent.ToolAugment, agent.ToolResolve, agent.PromptOverride
	agent.ToolAugment, agent.ToolResolve, agent.PromptOverride = nil, nil, nil
	t.Cleanup(func() {
		for _, cancel := range f.cancels {
			cancel()
		}
		for _, s := range f.servers {
			for _, task := range s.m.List() {
				s.engine.StopTask(task.ID)
			}
		}
		agent.ToolAugment, agent.ToolResolve, agent.PromptOverride = oldAugment, oldResolve, oldPrompt
		for _, id := range f.taskIDs {
			if _, err := f.m.DeleteTask(id, DeleteTaskOptions{}); err != nil {
				t.Errorf("delete lifecycle task %s: %v", id, err)
			}
		}
		if err := f.m.SetConcurrency(enabled, limit); err != nil {
			t.Errorf("restore concurrency: %v", err)
		}
		for _, manager := range f.managers {
			manager.Close()
		}
	})
	if err := m.SetConcurrency(false, defaultConcurrencyLimit); err != nil {
		t.Fatal(err)
	}
	f.newServer(cancelGate)
	return f
}

func (f *harnessLifecycleFixture) newServer(cancelGate <-chan struct{}) {
	ctx, cancel := context.WithCancel(context.Background())
	p := &harnessLifecycleProvider{calls: make(chan *harnessLifecycleCall, 32), cancelGate: cancelGate}
	h := agent.NewHarnessAgent(p, "lifecycle-test", f.m.dir,
		transcript.NewStore(filepath.Join(f.m.dir, "transcripts")), 128000, 8)
	s := &Server{m: f.m, engine: NewEngine(f.m), ctx: ctx, projectDirs: newProjectGuard(),
		chatBusy: map[string]bool{}, chatCancel: map[string]context.CancelCauseFunc{}}
	s.engine.SetHarnessResolver(func(*Task) (*agent.HarnessAgent, bool) { return h, true })
	s.engine.harnessAdmission = s.acceptHarnessMessage
	f.s, f.p = s, p
	f.servers, f.cancels = append(f.servers, s), append(f.cancels, cancel)
}

func (f *harnessLifecycleFixture) task(name string) *Task {
	f.t.Helper()
	harnessMode := true
	task, err := f.m.CreateTaskWithOptions(name, "lifecycle goal", db.TaskCreateOptions{HarnessMode: &harnessMode})
	if err != nil {
		f.t.Fatal(err)
	}
	f.taskIDs = append(f.taskIDs, task.ID)
	if err := f.m.SetTaskStatus(task.ID, "done"); err != nil {
		f.t.Fatal(err)
	}
	return task
}

func (f *harnessLifecycleFixture) say(task *Task, text string) int64 {
	f.t.Helper()
	revision, err := f.s.engine.Say(task, text)
	if err != nil || revision == 0 {
		f.t.Fatalf("Say(%q): revision=%d err=%v", text, revision, err)
	}
	return revision
}

func (f *harnessLifecycleFixture) nextCall() *harnessLifecycleCall {
	f.t.Helper()
	select {
	case call := <-f.p.calls:
		return call
	case <-time.After(5 * time.Second):
		f.t.Fatal("accepted harness input did not call the model")
		return nil
	}
}

func (f *harnessLifecycleFixture) noCall() {
	f.t.Helper()
	select {
	case call := <-f.p.calls:
		f.t.Fatalf("unexpected model request: %s", lifecycleRequestText(call.request))
	case <-time.After(100 * time.Millisecond):
	}
}

func waitHarnessLifecycle(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("harness lifecycle transition did not finish")
}

func (f *harnessLifecycleFixture) done(task *Task) {
	f.t.Helper()
	waitHarnessLifecycle(f.t, func() bool {
		return task.lifecycleSnapshot().Status == "done" && f.s.engine.ActiveLLMCalls(task.ID) == 0
	})
}

func lifecycleRequestText(req agentsdk.CompletionRequest) string {
	var text strings.Builder
	for _, message := range req.Messages {
		text.WriteString(message.Text())
		text.WriteByte('\n')
	}
	return text.String()
}

func TestHarnessSayAfterDoneCallsModelWithHistory(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	task := f.task("same service continuation")
	f.say(task, "remember lifecycle fact jade-482")
	first := f.nextCall()
	first.reply <- "remembered lifecycle answer amber-291"
	f.done(task)

	f.say(task, "follow-up lifecycle question")
	second := f.nextCall()
	if task.lifecycleSnapshot().Status != "running" || task.lifecycleSnapshot().CompletedAt != 0 {
		t.Fatalf("follow-up did not revive task: %+v", task.lifecycleSnapshot())
	}
	text := lifecycleRequestText(second.request)
	for _, want := range []string{"remember lifecycle fact jade-482", "remembered lifecycle answer amber-291", "follow-up lifecycle question"} {
		if strings.Count(text, want) != 1 {
			t.Fatalf("history missing or duplicated %q: %s", want, text)
		}
	}
	second.reply <- "follow-up completed"
	f.done(task)
	f.noCall()
}

func TestHarnessSayAfterServiceRebuildStartsConsumer(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	task := f.task("reloaded conversation")
	f.say(task, "before-restart lifecycle message")
	f.nextCall().reply <- "before-restart lifecycle answer"
	f.done(task)
	f.cancels[0]()
	f.s.engine.StopTask(task.ID)
	m, err := NewManager(f.m.dir, "")
	if err != nil {
		t.Fatal(err)
	}
	f.m, f.managers = m, append(f.managers, m)
	f.newServer(nil)
	f.s.restoreTaskRuntimes()
	reloaded, ok := f.m.Task(task.ID)
	if !ok || reloaded == task || f.s.engine.Started(reloaded.ID) {
		t.Fatal("restart did not restore an idle terminal task without a consumer")
	}
	f.noCall()
	f.say(reloaded, "after-restart lifecycle message")
	call := f.nextCall()
	text := lifecycleRequestText(call.request)
	for _, want := range []string{"before-restart lifecycle message", "before-restart lifecycle answer", "after-restart lifecycle message"} {
		if strings.Count(text, want) != 1 {
			t.Fatalf("reloaded context missing or duplicated %q: %s", want, text)
		}
	}
	if strings.Contains(text, harnessFirstInput) {
		t.Fatal("reloaded Say consumed a generic bootstrap turn")
	}
	call.reply <- "reloaded answer"
	f.done(reloaded)
	f.noCall()
}

func TestHarnessConcurrentSayUsesAdmissionQueue(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	a, b := f.task("concurrent conversation A"), f.task("concurrent conversation B")
	if err := f.m.SetConcurrency(true, 1); err != nil {
		t.Fatal(err)
	}
	start, results := make(chan struct{}), make(chan error, 2)
	for _, task := range []*Task{a, b} {
		go func(task *Task) {
			<-start
			_, err := f.s.engine.Say(task, "concurrent-input-"+task.ID)
			results <- err
		}(task)
	}
	close(start)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if a.lifecycleSnapshot().Queued == b.lifecycleSnapshot().Queued {
		t.Fatal("concurrent Say did not admit exactly one conversation")
	}
	running, queued := a, b
	if a.lifecycleSnapshot().Queued {
		running, queued = b, a
	}
	first := f.nextCall()
	if !strings.Contains(lifecycleRequestText(first.request), "concurrent-input-"+running.ID) {
		t.Fatal("queued conversation bypassed the concurrency limit")
	}
	position := queued.lifecycleSnapshot().QueuedAt
	f.say(queued, "queued-second-input-"+queued.ID)
	if queued.lifecycleSnapshot().QueuedAt != position || !f.s.engine.IsPaused(queued.ID) {
		t.Fatal("additional queued input changed FIFO position or removed the execution barrier")
	}
	f.s.reconcileConcurrency()
	f.noCall()
	first.reply <- "slot released"
	f.done(running)
	f.s.reconcileConcurrency()
	second := f.nextCall()
	if strings.Count(lifecycleRequestText(second.request), "concurrent-input-"+queued.ID) != 1 {
		t.Fatal("queued first input was lost or duplicated")
	}
	second.reply <- "queued first answer"
	third := f.nextCall()
	if strings.Count(lifecycleRequestText(third.request), "queued-second-input-"+queued.ID) != 1 {
		t.Fatal("queued second input was lost or duplicated")
	}
	third.reply <- "queued second answer"
	f.done(queued)
	f.noCall()
}

func TestHarnessPauseResumeContinuesInterruptedTurn(t *testing.T) {
	for _, fastResume := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume-before-unwind-%v", fastResume), func(t *testing.T) {
			var gate chan struct{}
			var release sync.Once
			if fastResume {
				gate = make(chan struct{})
			}
			f := newHarnessLifecycleFixture(t, gate)
			if gate != nil {
				// Registered after fixture cleanup so even a failed assertion releases
				// the provider before StopTask waits for its goroutine.
				t.Cleanup(func() { release.Do(func() { close(gate) }) })
			}
			task := f.task("interrupted conversation")
			f.say(task, "retained lifecycle context indigo-731")
			f.nextCall().reply <- "retained lifecycle result coral-239"
			f.done(task)
			f.say(task, "interrupted-human-input-violet-921")
			interrupted := f.nextCall()
			if _, err := f.s.applyTaskControl(task, "pause"); err != nil {
				t.Fatal(err)
			}
			select {
			case <-interrupted.cancelled:
			case <-time.After(5 * time.Second):
				t.Fatal("pause did not cancel the actual model request")
			}
			if !fastResume {
				waitHarnessLifecycle(t, func() bool { return f.s.engine.ActiveLLMCalls(task.ID) == 0 })
			}
			if state := task.lifecycleSnapshot(); !state.Paused || state.Status == "done" {
				t.Fatalf("pause was mistaken for completion: %+v", state)
			}
			f.noCall()
			if _, err := f.s.applyTaskControl(task, "resume"); err != nil {
				t.Fatal(err)
			}
			if gate != nil {
				release.Do(func() { close(gate) })
			}
			continued := f.nextCall()
			text := lifecycleRequestText(continued.request)
			for _, want := range []string{"retained lifecycle context indigo-731", "retained lifecycle result coral-239", "interrupted-human-input-violet-921", harnessResumeInput} {
				if strings.Count(text, want) != 1 {
					t.Fatalf("resume lost or duplicated %q: %s", want, text)
				}
			}
			continued.reply <- "resumed without another human message"
			f.done(task)
			f.noCall()
		})
	}
}

func TestHarnessPauseAtInputHandoffPreservesMessage(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	task := f.task("input handoff")
	var pauseOnce sync.Once
	paused := make(chan error, 1)
	f.s.engine.SetTurnOpenedHook(func(_ *Task, turn protocol.Turn) {
		if turn.Kind == db.TurnHarness {
			pauseOnce.Do(func() {
				_, err := f.s.applyTaskControl(task, "pause")
				paused <- err
			})
		}
	})
	f.say(task, "handoff-human-input-saffron-382")
	select {
	case err := <-paused:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("handoff hook did not pause the task")
	}
	f.noCall()
	if _, err := f.s.applyTaskControl(task, "resume"); err != nil {
		t.Fatal(err)
	}
	call := f.nextCall()
	text := lifecycleRequestText(call.request)
	if strings.Count(text, "handoff-human-input-saffron-382") != 1 || strings.Contains(text, harnessResumeInput) {
		t.Fatalf("undelivered input was replaced or duplicated: %s", text)
	}
	call.reply <- "handoff finished"
	f.done(task)
	f.noCall()
}

func TestHarnessIdleResumeDoesNotRunAnotherTurn(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	task := f.task("idle conversation")
	f.say(task, "finish and wait")
	f.nextCall().reply <- "idle answer"
	f.done(task)
	for range 3 {
		f.s.engine.Pause(task.ID, agent.AbortPausedByUser)
		f.s.engine.Resume(task)
	}
	f.noCall()
	if task.lifecycleSnapshot().Status != "done" {
		t.Fatal("idle resume changed the resting lifecycle")
	}
	f.say(task, "real input after idle resume")
	call := f.nextCall()
	if strings.Count(lifecycleRequestText(call.request), "real input after idle resume") != 1 {
		t.Fatal("real message after idle resume was lost or duplicated")
	}
	call.reply <- "real answer"
	f.done(task)
	f.noCall()
}

func TestHarnessFullQueueDoesNotRecordRejectedUserMessage(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	holder, queued := f.task("queue holder"), f.task("full inbox")
	if err := f.m.SetConcurrency(true, 1); err != nil {
		t.Fatal(err)
	}
	f.say(holder, "hold the only slot")
	f.nextCall()
	for i := range harnessInboxDepth {
		f.say(queued, fmt.Sprintf("accepted queued body %d\ncomplete detail", i))
	}
	before := f.m.pg.TaskRevision(taskIDInt(queued.ID))
	if revision, err := f.s.engine.Say(queued, "rejected-body-must-not-appear"); err == nil || revision != 0 {
		t.Fatalf("full queue accepted message: revision=%d err=%v", revision, err)
	}
	if f.m.pg.TaskRevision(taskIDInt(queued.ID)) != before {
		t.Fatal("rejected message allocated a successful turn revision")
	}
	rows, _, err := queued.Store.ActivityList(nil, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	users := 0
	for _, row := range rows {
		if strings.Contains(row.Summary, "rejected-body") {
			t.Fatal("rejected input produced an activity")
		}
		if row.Kind != "user" {
			continue
		}
		users++
		detail, err := queued.Store.ActivityDetail(row.ID)
		if err != nil || row.Worker != "user" || detail != row.Summary || !strings.Contains(detail, "\ncomplete detail") {
			t.Fatalf("user activity lost full body: row=%+v detail=%q err=%v", row, detail, err)
		}
	}
	if users != harnessInboxDepth {
		t.Fatalf("user activities=%d, accepted inputs=%d", users, harnessInboxDepth)
	}
	f.noCall()
}

func TestHarnessCancelledRejectsAllRevivalPaths(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	task := f.task("cancelled conversation")
	if err := f.m.SetTaskStatus(task.ID, "cancelled"); err != nil {
		t.Fatal(err)
	}
	if revision, err := f.s.engine.Say(task, "must be rejected"); err == nil || revision != 0 {
		t.Fatalf("cancelled task accepted Say: revision=%d err=%v", revision, err)
	}
	if f.s.engine.NotifyDelegation(task, "must remain undelivered") {
		t.Fatal("delegation revived a cancelled task")
	}
	if _, err := f.s.admitTask(task, "resume"); err == nil {
		t.Fatal("shared admission revived a cancelled task")
	}
	if err := f.m.ApplyTaskAdmission(task.ID, "cancelled", "running", false, "resume", false); err == nil {
		t.Fatal("admission persistence revived a cancelled task")
	}
	if task.HasPendingHarnessMessage() || f.m.pg.TaskRevision(taskIDInt(task.ID)) != 0 || task.lifecycleSnapshot().Status != "cancelled" {
		t.Fatal("cancelled task acquired pending input, revision or a running status")
	}
	f.noCall()
}

func TestHarnessOtherSettledStatusesCanReceiveSay(t *testing.T) {
	for _, status := range []string{"failed", "timeout"} {
		t.Run(status, func(t *testing.T) {
			f := newHarnessLifecycleFixture(t, nil)
			task := f.task("settled " + status)
			if err := f.m.SetTaskStatus(task.ID, status); err != nil {
				t.Fatal(err)
			}
			f.say(task, "settled follow-up "+status)
			call := f.nextCall()
			if state := task.lifecycleSnapshot(); state.Status != "running" || state.CompletedAt != 0 {
				t.Fatalf("settled task was not admitted: %+v", state)
			}
			call.reply <- "settled follow-up answer"
			f.done(task)
			f.noCall()
		})
	}
}

func TestHarnessDeleteAndShutdownDoNotCompleteInterruptedTurn(t *testing.T) {
	for _, deletion := range []bool{false, true} {
		t.Run(fmt.Sprintf("deletion-%v", deletion), func(t *testing.T) {
			f := newHarnessLifecycleFixture(t, nil)
			task := f.task("interrupted service lifetime")
			f.say(task, "input interrupted by service lifetime")
			call := f.nextCall()
			if deletion {
				if !f.s.engine.BeginDelete(task.ID) {
					t.Fatal("delete barrier was not installed")
				}
			} else {
				f.cancels[0]()
			}
			select {
			case <-call.cancelled:
			case <-time.After(5 * time.Second):
				t.Fatal("lifetime cancellation did not reach the model")
			}
			if !f.s.engine.waitRuntimeExit(task.ID, 5*time.Second) {
				t.Fatal("interrupted harness consumer did not exit")
			}
			if task.lifecycleSnapshot().Status != "running" {
				t.Fatal("delete/shutdown cancellation was recorded as completion")
			}
			if _, err := f.s.engine.Say(task, "must reject during teardown"); err == nil {
				t.Fatal("teardown accepted another model turn")
			}
			f.noCall()
		})
	}
}

func TestHarnessQueuedMessagesSurviveServiceRebuild(t *testing.T) {
	f := newHarnessLifecycleFixture(t, nil)
	holder, queued := f.task("restart slot holder"), f.task("durable queued conversation")
	if err := f.m.SetConcurrency(true, 1); err != nil {
		t.Fatal(err)
	}
	f.say(holder, "hold the slot until after service rebuild")
	f.nextCall()
	inputs := make([]string, harnessInboxDepth)
	for i := range inputs {
		inputs[i] = fmt.Sprintf("durable queued input %d jade-751\noriginal body", i)
		f.say(queued, inputs[i])
	}
	position := queued.lifecycleSnapshot().QueuedAt
	if !queued.lifecycleSnapshot().Queued {
		t.Fatal("accepted messages did not wait for the only slot")
	}
	f.cancels[0]()
	f.s.engine.StopTask(holder.ID)
	f.s.engine.StopTask(queued.ID)
	m, err := NewManager(f.m.dir, "")
	if err != nil {
		t.Fatal(err)
	}
	f.m, f.managers = m, append(f.managers, m)
	f.newServer(nil)
	f.s.restoreTaskRuntimes()
	reloaded, ok := m.Task(queued.ID)
	if !ok || reloaded == queued || reloaded.lifecycleSnapshot().QueuedAt != position {
		t.Fatal("service rebuild lost the queued task or its FIFO position")
	}
	// The old slot occupant is also restored and remains busy until explicitly
	// released. No queued input may reach the provider before that release.
	restoredHolder := f.nextCall()
	if strings.Contains(lifecycleRequestText(restoredHolder.request), inputs[0]) {
		t.Fatal("queued input bypassed the restored slot occupant")
	}
	before := m.pg.TaskRevision(taskIDInt(reloaded.ID))
	if _, err := f.s.engine.Say(reloaded, "ninth input must be rejected after restart"); err == nil {
		t.Fatal("restored inbox lost its eight-message capacity")
	}
	if m.pg.TaskRevision(taskIDInt(reloaded.ID)) != before {
		t.Fatal("rejected restored input allocated a revision")
	}
	f.s.reconcileConcurrency()
	f.noCall()
	restoredHolder.reply <- "release the restored slot"
	reloadedHolder, _ := m.Task(holder.ID)
	f.done(reloadedHolder)
	f.s.reconcileConcurrency()
	for i, input := range inputs {
		call := f.nextCall()
		text := lifecycleRequestText(call.request)
		if strings.Count(text, input) != 1 || strings.Contains(text, harnessFirstInput) {
			t.Fatalf("input %d was lost, duplicated or bootstrapped: %s", i, text)
		}
		for _, later := range inputs[i+1:] {
			if strings.Contains(text, later) {
				t.Fatalf("input %d overtook the FIFO: %s", i, text)
			}
		}
		call.reply <- fmt.Sprintf("durable input %d completed", i)
	}
	f.done(reloaded)
	messages, err := m.pg.PendingHarnessMessages(t.Context(), taskIDInt(reloaded.ID))
	if err != nil || len(messages) != 0 {
		t.Fatalf("executed inputs still pending: %+v err=%v", messages, err)
	}
	f.noCall()
}

func TestHarnessCompletedResultPauseResumeSettlesWithoutModelCall(t *testing.T) {
	for _, fastResume := range []bool{false, true} {
		t.Run(fmt.Sprintf("resume-during-result-emit-%v", fastResume), func(t *testing.T) {
			f := newHarnessLifecycleFixture(t, nil)
			task := f.task("completed result pause boundary")
			if err := f.m.SetConcurrency(true, 1); err != nil {
				t.Fatal(err)
			}
			f.say(task, "finish once despite pause during result emission")
			call := f.nextCall()
			// This fixture emits no usage or intermediate activity after the
			// provider reply. Block result publication after its real PG insert,
			// while captureRunSession already holds ReasonCompleted / nil error.
			f.s.engine.bc.mu.Lock()
			var unlock sync.Once
			release := func() { unlock.Do(func() { f.s.engine.bc.mu.Unlock() }) }
			t.Cleanup(release)
			call.reply <- "completed-result-before-pause-amber-638"
			waitHarnessLifecycle(t, func() bool {
				rows, _, err := task.Store.ActivityList(nil, 0, 100)
				if err != nil {
					return false
				}
				for _, row := range rows {
					if row.Kind == "result" {
						detail, err := task.Store.ActivityDetail(row.ID)
						return err == nil && strings.Contains(detail, "completed-result-before-pause-amber-638")
					}
				}
				return false
			})
			if _, err := f.s.applyTaskControl(task, "pause"); err != nil {
				t.Fatal(err)
			}
			if !fastResume {
				release()
				waitHarnessLifecycle(t, func() bool { return f.s.engine.ActiveLLMCalls(task.ID) == 0 })
				if task.lifecycleSnapshot().Status == "done" {
					t.Fatal("completed result ignored the persisted user pause")
				}
			}
			if _, err := f.s.applyTaskControl(task, "resume"); err != nil {
				t.Fatal(err)
			}
			release()
			f.done(task)
			if f.s.runningTaskCount("") != 0 {
				t.Fatal("completed result kept its concurrency slot after resume")
			}
			f.noCall()
		})
	}
}
