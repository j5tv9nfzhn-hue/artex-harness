package server

// Sprint 4: the console renders an inline approval card from the AG-UI event
// stream. That projection is a pure function, so it is pinned here without a
// model or a database — a mapping regression would make a blocked run invisible
// again, which is exactly the defect the inline card was added to fix.

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Autumn-27/artex/db"
)

func TestAguiProjectsInterceptRequest(t *testing.T) {
	// Metadata is the copy the list query actually returns (detail is omitted for
	// size), so the projection must prefer it — a card built from detail alone had
	// no pending id and no tool name.
	payload := `{"pending_id":42,"tool":"Write","input":{"file_path":"x.txt","content":"hi"}}`
	events := aguiFromActivity(db.Activity{
		ID: 7, Kind: "intercept_request", Summary: "工具 Write 请求审批 (#42)",
		Metadata: []byte(payload),
	}, "task-1", "run-1", 3)
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1", len(events))
	}
	ev := events[0]
	if ev.Type != "INTERCEPT_REQUEST" {
		t.Fatalf("type = %q, want INTERCEPT_REQUEST", ev.Type)
	}
	if ev.Seq != 7 {
		t.Fatalf("seq = %d, want the activity id (resume cursor)", ev.Seq)
	}
	var got struct {
		PendingID int64          `json:"pending_id"`
		Tool      string         `json:"tool"`
		Input     map[string]any `json:"input"`
	}
	if err := json.Unmarshal([]byte(ev.Content), &got); err != nil {
		t.Fatalf("content is not the JSON payload the card parses: %v (%q)", err, ev.Content)
	}
	if got.PendingID != 42 || got.Tool != "Write" {
		t.Fatalf("payload lost its addressing: %+v", got)
	}
	if got.Input["file_path"] != "x.txt" {
		t.Fatalf("input not preserved: %+v", got.Input)
	}
}

func TestAguiProjectsPermissionDecision(t *testing.T) {
	events := aguiFromActivity(db.Activity{
		ID: 8, Kind: "permission_decision", Summary: "权限策略：Write → ask（rule）", Detail: "模式 default",
	}, "task-1", "run-1", 3)
	if len(events) != 1 || events[0].Type != "PERMISSION_DECISION" {
		t.Fatalf("permission_decision not projected: %+v", events)
	}
	if events[0].Seq != 8 {
		t.Fatalf("seq = %d, want 8", events[0].Seq)
	}
}

// An approval request must never be silently dropped: an unmapped kind yields no
// events, so this guards against someone "cleaning up" the switch later.
func TestAguiUnknownKindYieldsNothing(t *testing.T) {
	if evs := aguiFromActivity(db.Activity{ID: 9, Kind: "definitely-not-a-kind"}, "t", "r", 1); len(evs) != 0 {
		t.Fatalf("unknown kind produced %d events, want 0", len(evs))
	}
}

func TestAguiProjectsUserAndResultBodies(t *testing.T) {
	body := "first line\n" + strings.Repeat("完整正文", 120) + "\nlast line"
	for _, tc := range []struct {
		name    string
		kind    string
		role    string
		isError bool
	}{
		{name: "human", kind: "user", role: "user"},
		{name: "final answer", kind: "result", role: "assistant"},
		{name: "terminal error", kind: "result", role: "assistant", isError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := aguiFromActivity(db.Activity{ID: 41, Kind: tc.kind, Summary: "first line", Detail: body, IsError: tc.isError}, "task-1", "run-1", 1)
			if len(events) != 3 || events[0].Type != "TEXT_MESSAGE_START" || events[1].Type != "TEXT_MESSAGE_CONTENT" || events[2].Type != "TEXT_MESSAGE_END" {
				t.Fatalf("incomplete message: %+v", events)
			}
			if events[0].Role != tc.role || events[1].Delta != body {
				t.Fatalf("message role/body lost: %+v", events)
			}
			if tc.isError != (events[0].Status == "error") {
				t.Fatalf("terminal error marker=%q, want error=%t", events[0].Status, tc.isError)
			}
			for _, event := range events {
				if event.Seq != 41 || event.MsgID != "m41" {
					t.Fatalf("message identity changed: %+v", event)
				}
			}
			encoded, err := json.Marshal(events[0])
			if err != nil {
				t.Fatal(err)
			}
			if tc.isError && !strings.Contains(string(encoded), `"status":"error"`) {
				t.Fatalf("error marker not serialized: %s", encoded)
			}
		})
	}
}

func TestAguiToolCallsPairByProviderIDAndKeepFullOutput(t *testing.T) {
	input := `{"path":"fixture.txt"}`
	output := "tool first line\n" + strings.Repeat("完整工具输出", 80) + "\ntool tail"
	call := aguiFromActivity(db.Activity{ID: 10, Kind: "tool_use", Tool: "Read", ToolUseID: "provider-call-7", Detail: input}, "task-1", "run-1", 1)
	result := aguiFromActivity(db.Activity{ID: 11, Kind: "tool_result", Tool: "Read", ToolUseID: "provider-call-7", Summary: "tool first line", Detail: output, IsError: true}, "task-1", "run-1", 1)
	if len(call) != 3 || len(result) != 1 {
		t.Fatalf("call=%+v result=%+v", call, result)
	}
	for _, event := range append(call, result...) {
		if event.CallID != "provider-call-7" {
			t.Fatalf("provider call ID was replaced by an activity ID: %+v", event)
		}
	}
	if call[1].Delta != input || result[0].Content != output || result[0].Status != "error" {
		t.Fatalf("tool body/status lost: call=%+v result=%+v", call, result)
	}
	legacy := aguiFromActivity(db.Activity{ID: 12, Kind: "tool_result", Summary: "old output"}, "task-1", "run-1", 1)
	if len(legacy) != 1 || legacy[0].CallID != "t12" || legacy[0].Content != "old output" {
		t.Fatalf("legacy result fallback changed: %+v", legacy)
	}
}

func TestAguiProjectionLoadsBodiesAcrossReplayAndLivePages(t *testing.T) {
	final := "final first line\n" + strings.Repeat("完整结论", 100) + "\nfinal tail"
	bodies := map[int64]string{
		1:  "human first line\nfull human message",
		2:  "thinking first line\nfull thinking",
		3:  `{"path":"fixture.txt","offset":10}`,
		4:  `{"pending_id":42,"tool":"Read","input":{"path":"fixture.txt"}}`,
		5:  `{"pending_id":42,"decision":"allow"}`,
		6:  "tool first line\n" + strings.Repeat("工具输出", 100) + "\ntool tail",
		7:  final,
		9:  final,
		10: "second human line\nsecond human tail",
		11: "provider failure\ncomplete error detail",
	}
	rows := []db.Activity{
		{ID: 1, Kind: "user", Summary: "human first line"},
		{ID: 2, Kind: "thinking", Summary: "thinking first line"},
		{ID: 3, Kind: "tool_use", Tool: "Read", ToolUseID: "paired-1", Summary: "Read"},
		{ID: 4, Kind: "intercept_request", Summary: "approval #42"},
		{ID: 5, Kind: "permission_decision", Summary: "approved"},
		{ID: 6, Kind: "tool_result", ToolUseID: "paired-1", Summary: "tool first line"},
		{ID: 7, Kind: "text", Summary: "final first line"},
		{ID: 8, Kind: "usage"},
		{ID: 9, Kind: "result", Summary: "final first line"},
		{ID: 10, Kind: "user", Summary: "second human line"},
		{ID: 11, Kind: "result", Summary: "provider failure", IsError: true},
		{ID: 12, Kind: "lifecycle"},
	}
	projectPages := func(pageSize int) []aguiEvent {
		p := aguiProjection{threadID: "task-1", runID: "run-1"}
		var events []aguiEvent
		loaded := make(map[int64]int)
		for start := 0; start < len(rows); start += pageSize {
			for _, row := range rows[start:min(start+pageSize, len(rows))] {
				events = append(events, p.activity(row, func(id int64) (string, error) {
					loaded[id]++
					return bodies[id], nil
				})...)
			}
		}
		if p.open || len(p.closeStep()) != 0 {
			t.Fatal("completed result left a step open")
		}
		for id := range bodies {
			if loaded[id] != 1 {
				t.Fatalf("detail %d loaded %d times, want 1", id, loaded[id])
			}
		}
		if loaded[8] != 0 || loaded[12] != 0 {
			t.Fatal("non-rendered activities loaded unnecessary bodies")
		}
		return events
	}
	replay := projectPages(len(rows))
	for _, pageSize := range []int{1, 4, 7, 8} {
		if live := projectPages(pageSize); !reflect.DeepEqual(live, replay) {
			t.Fatalf("page size %d changed replay/live projection:\nlive=%+v\nreplay=%+v", pageSize, live, replay)
		}
	}
	starts, finishes, finals := 0, 0, 0
	for _, event := range replay {
		switch event.Type {
		case "STEP_STARTED":
			starts++
		case "STEP_FINISHED":
			finishes++
			if event.Seq != 0 {
				t.Fatalf("synthetic step frame must not enter an activity's cursor batch: %+v", event)
			}
		case "TEXT_MESSAGE_CONTENT":
			if event.Delta != bodies[event.Seq] {
				t.Fatalf("truncated message: %+v", event)
			}
			if event.Delta == final {
				finals++
			}
		case "TOOL_CALL_RESULT":
			if event.CallID != "paired-1" || event.Content != bodies[6] {
				t.Fatalf("tool result did not hydrate/pair: %+v", event)
			}
		case "INTERCEPT_REQUEST", "PERMISSION_DECISION":
			var payload struct {
				PendingID int64 `json:"pending_id"`
			}
			if err := json.Unmarshal([]byte(event.Content), &payload); err != nil || payload.PendingID != 42 {
				t.Fatalf("approval lost pending_id: %+v error=%v", event, err)
			}
		}
	}
	if starts != 2 || finishes != 2 || finals != 1 {
		t.Fatalf("step/final counts: starts=%d finishes=%d finals=%d", starts, finishes, finals)
	}
	last := replay[len(replay)-1]
	if last.Type != "STEP_FINISHED" || last.Seq != 0 || replay[len(replay)-2].Type != "TEXT_MESSAGE_END" || replay[len(replay)-2].Seq != 11 {
		t.Fatalf("result closed step before completing its text: %+v", replay)
	}
}

func TestAguiProjectionResultWithoutTextClosesStep(t *testing.T) {
	p := aguiProjection{threadID: "task-1", runID: "run-1"}
	events := p.activity(db.Activity{ID: 17, Kind: "result", Summary: "short", Detail: "complete\nfinal answer"}, nil)
	var types []string
	for _, event := range events {
		types = append(types, event.Type)
	}
	if strings.Join(types, ",") != "STEP_STARTED,TEXT_MESSAGE_START,TEXT_MESSAGE_CONTENT,TEXT_MESSAGE_END,STEP_FINISHED" || p.open {
		t.Fatalf("result-only turn lost answer or step: %+v", events)
	}
	if events[2].Delta != "complete\nfinal answer" || events[3].Seq != 17 || events[4].Seq != 0 {
		t.Fatalf("result body/cursor changed: %+v", events)
	}
}

func TestAguiProjectionDetailFailureKeepsSummaryAndApprovalMetadata(t *testing.T) {
	p := aguiProjection{threadID: "task-1", runID: "run-1"}
	metadata := `{"pending_id":51,"decision":"deny"}`
	events := p.activity(db.Activity{ID: 3, Kind: "permission_decision", Summary: "denied", Metadata: []byte(metadata)}, func(int64) (string, error) {
		return "", errors.New("detail unavailable")
	})
	if len(events) != 2 || events[1].Type != "PERMISSION_DECISION" || events[1].Content != metadata {
		t.Fatalf("approval addressing was lost: %+v", events)
	}
	events = p.activity(db.Activity{ID: 4, Kind: "result", Summary: "legacy full answer"}, func(int64) (string, error) {
		return "", errors.New("detail unavailable")
	})
	if len(events) != 4 || events[1].Delta != "legacy full answer" || events[3].Type != "STEP_FINISHED" {
		t.Fatalf("summary fallback or step completion lost: %+v", events)
	}
}
