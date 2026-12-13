package server

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/agent"
	"github.com/Autumn-27/artex/db"
)

type conversationReleaseDetails struct {
	bodies map[int64]string
	errors map[int64]error
	reads  [][2]int64
}

func (r *conversationReleaseDetails) ConvActivityDetail(convID, id int64) (string, error) {
	r.reads = append(r.reads, [2]int64{convID, id})
	return r.bodies[id], r.errors[id]
}

func TestConversationDetailsPreserveUserToolsAndApprovalAddressing(t *testing.T) {
	bodies := map[int64]string{
		1: "human first line\n" + strings.Repeat("完整人工消息", 100) + "\nhuman tail",
		2: `{"file_path":"fixture.txt","content":"full input body"}`,
		3: "tool first line\n" + strings.Repeat("完整工具输出", 100) + "\ntool tail",
		4: `{"pending_id":42,"tool":"Write","input":{"file_path":"fixture.txt","content":"full input body"}}`,
		5: "assistant first line\ncomplete assistant text",
		6: "thinking first line\ncomplete thinking text",
		7: "result first line\ncomplete final answer",
		8: `{"pending_id":42,"decision":"allow"}`,
	}
	items := []db.Activity{
		{ID: 1, Kind: "user", Summary: "human first line"},
		{ID: 2, Kind: "tool_use", Tool: "Write", ToolUseID: "call-42", Summary: "Write fixture.txt"},
		{ID: 3, Kind: "tool_result", ToolUseID: "call-42", Summary: "tool first line"},
		{ID: 4, Kind: "intercept_request", Summary: "approval #42"},
		{ID: 5, Kind: "text", Summary: "assistant first line"},
		{ID: 6, Kind: "thinking", Summary: "thinking first line"},
		{ID: 7, Kind: "result", Summary: "result first line"},
		{ID: 8, Kind: "permission_decision", Summary: "approved"},
		{ID: 9, Kind: "usage"},
		{ID: 10, Kind: "lifecycle"},
	}
	reader := &conversationReleaseDetails{bodies: bodies}
	fillConvDetails(reader, 73, items)
	encoded, err := json.Marshal(activityDTOs(items))
	if err != nil {
		t.Fatal(err)
	}
	var response []ActivityDTO
	if err := json.Unmarshal(encoded, &response); err != nil {
		t.Fatal(err)
	}
	for _, item := range response {
		if want, ok := bodies[item.Seq]; ok && item.Detail != want {
			t.Fatalf("wire body truncated for %s: %+v", item.Kind, item)
		}
	}
	if response[0].Kind != "user" || response[1].ToolUseID != "call-42" || response[2].ToolUseID != response[1].ToolUseID {
		t.Fatalf("user role or tool pairing lost: %+v", response)
	}
	for _, index := range []int{3, 7} {
		var approval struct {
			PendingID int64 `json:"pending_id"`
		}
		if err := json.Unmarshal([]byte(response[index].Detail), &approval); err != nil || approval.PendingID != 42 {
			t.Fatalf("approval card cannot address its request: %+v error=%v", response[index], err)
		}
	}
	wantReads := [][2]int64{{73, 1}, {73, 2}, {73, 3}, {73, 4}, {73, 5}, {73, 6}, {73, 7}, {73, 8}}
	if !reflect.DeepEqual(reader.reads, wantReads) {
		t.Fatalf("wrong conversation/detail rows loaded: got=%v want=%v", reader.reads, wantReads)
	}
}

func TestConversationDetailsKeepLoadedBodiesAndSummaryFallback(t *testing.T) {
	items := []db.Activity{
		{ID: 1, Kind: "user", Summary: "short", Detail: "already loaded\nfull user message"},
		{ID: 2, Kind: "tool_result", Summary: "legacy tool output"},
		{ID: 3, Kind: "result", Summary: "legacy result"},
	}
	reader := &conversationReleaseDetails{
		bodies: map[int64]string{1: "must not replace loaded body", 2: "must not accept a failed read", 3: "  "},
		errors: map[int64]error{2: errors.New("fixture read failed")},
	}
	fillConvDetails(reader, 73, items)
	if items[0].Detail != "already loaded\nfull user message" || items[1].Detail != "" || items[2].Detail != "" {
		t.Fatalf("loaded body or fallback changed: %+v", items)
	}
	if items[1].Summary != "legacy tool output" || items[2].Summary != "legacy result" {
		t.Fatal("failed/empty detail read lost the summary fallback")
	}
	if !reflect.DeepEqual(reader.reads, [][2]int64{{73, 2}, {73, 3}}) {
		t.Fatalf("already loaded body was queried again: %v", reader.reads)
	}
}

func TestConversationActivityDTORevisionMetadataAndEmptyList(t *testing.T) {
	meta := json.RawMessage(`{"item_id":"fragment-7","origin":"steer","status":"cancelled","reason":"aborted_streaming","source_activity_ids":[42]}`)
	a := db.Activity{ID: 73, Revision: 9, Kind: "result", Summary: "short", Detail: "full\nanswer", Metadata: meta}
	got := activityDTO(a)
	if got.Revision != 9 || string(got.Metadata) != string(meta) || got.Detail != a.Detail {
		t.Fatalf("DTO lost stream identity/provenance: %+v", got)
	}
	data, err := json.Marshal(activityDTOs([]db.Activity{a, {Kind: "intercept_request"}}))
	if err != nil {
		t.Fatal(err)
	}
	var wire []map[string]json.RawMessage
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if string(wire[0]["revision"]) != "9" || string(wire[0]["metadata"]) != string(meta) || string(wire[1]["revision"]) != "0" {
		t.Fatalf("incorrect wire revision/metadata: %s", data)
	}
	for _, empty := range [][]db.Activity{nil, {}} {
		data, err := json.Marshal(activityDTOs(empty))
		if err != nil || string(data) != "[]" {
			t.Fatalf("empty list must be [], got %s err=%v", data, err)
		}
	}
}

func TestConversationDraftFencesRunAndClearVersions(t *testing.T) {
	s := &Server{}
	run := s.beginConvPreview(73, 9)
	at := time.Now()
	s.setConvDraft(73, run, agent.StreamPreview{Kind: "text", Text: "partial", ItemID: "item-a", Version: 1, StartedAt: at})
	if d := s.convDraftFor(73); d.Revision != 9 || d.ItemID != "item-a" || d.Version != 1 || d.StartedAt == nil {
		t.Fatalf("preview identity missing: %+v", d)
	}
	s.setConvDraft(73, run, agent.StreamPreview{Kind: "text", ItemID: "item-a", Version: 3})
	s.setConvDraft(73, run, agent.StreamPreview{Kind: "text", Text: "late", ItemID: "item-a", Version: 2})
	s.setConvDraft(73, run, agent.StreamPreview{Kind: "text", Text: "duplicate", ItemID: "item-a", Version: 3})
	if d := s.convDraftFor(73); d.Text != "" || d.Version != 3 || d.ItemID != "item-a" {
		t.Fatalf("clear tombstone lost: %+v", d)
	}
	// A rollback can reuse the revision, and a failed allocator can reuse zero.
	// Neither case permits an old run's newer version to overwrite the new run.
	for _, rev := range []int64{9, 0, 0} {
		old := run
		run = s.beginConvPreview(73, rev)
		s.setConvDraft(73, run, agent.StreamPreview{Kind: "thinking", Text: "new", ItemID: "item-b", Version: 1})
		s.setConvDraft(73, old, agent.StreamPreview{Kind: "text", Text: "stale run", ItemID: "item-a", Version: 100})
		if d := s.convDraftFor(73); d.Text != "new" || d.Revision != rev || d.Version != 1 {
			t.Fatalf("old run overwrote the new draft: %+v", d)
		}
	}
	s.releaseConversation(73)
	s.setConvDraft(73, run, agent.StreamPreview{Kind: "text", Text: "after finish", Version: 101})
	if d := s.convDraftFor(73); d.Text != "" || s.activeConvRevision(73) != 0 {
		t.Fatalf("finished run resurrected draft: %+v", d)
	}
}

func TestConversationPollSnapshotsPreviewBeforeDurableRead(t *testing.T) {
	for _, durableVisible := range []bool{false, true} {
		t.Run(map[bool]string{false: "DB snapshot before commit", true: "DB snapshot after commit"}[durableVisible], func(t *testing.T) {
			s := &Server{}
			s.reserveConversation(73)
			run := s.beginConvPreview(73, 9)
			s.setConvDraft(73, run, agent.StreamPreview{Kind: "text", Text: "answer", ItemID: "item-1", Version: 1})
			items, running, draft, err := s.readConvMessageSnapshot(73, func() ([]db.Activity, error) {
				// Simulate commit+clear after the SELECT snapshot was acquired.
				s.setConvDraft(73, run, agent.StreamPreview{Kind: "text", ItemID: "item-1", Version: 2})
				if durableVisible {
					return []db.Activity{{ID: 74, Revision: 9, Kind: "result", Metadata: json.RawMessage(`{"item_id":"item-1"}`)}}, nil
				}
				return []db.Activity{}, nil
			})
			if err != nil || !running || draft.ItemID != "item-1" {
				t.Fatalf("poll identity/state lost: draft=%+v running=%v err=%v", draft, running, err)
			}
			if durableVisible && (len(items) != 1 || draft.Text != "") {
				t.Fatalf("durable and preview duplicated: items=%+v draft=%+v", items, draft)
			}
			if !durableVisible && draft.Text != "answer" {
				t.Fatalf("preview-to-durable gap: %+v", draft)
			}
		})
	}
	p := convDraft{Kind: "text", Text: "same text", ItemID: "new-item", Revision: 9}
	if got := convDraftAfterActivities(p, []db.Activity{{Revision: 9, Metadata: json.RawMessage(`{"item_id":"old-item"}`)}}); got.Text == "" {
		t.Fatal("different item with identical content retired a preview")
	}
}

type conversationTurnFixture struct {
	revision int64
	err      error
	calls    []string
	rows     []db.Activity
	links    []int64
}

func (f *conversationTurnFixture) NextConversationRevision(_ context.Context, _ int64, _, _, _ string) (int64, error) {
	f.calls = append(f.calls, "allocate")
	return f.revision, f.err
}
func (f *conversationTurnFixture) LinkConvActivitySources(_ int64, rev int64, ids []int64) error {
	f.calls = append(f.calls, "link")
	if rev != f.revision {
		return errors.New("wrong source revision")
	}
	f.links = append([]int64(nil), ids...)
	return nil
}
func (f *conversationTurnFixture) AppendConvActivityRev(_ int64, rev int64, a db.Activity) (int64, error) {
	f.calls = append(f.calls, a.Kind)
	if a.Revision != rev || rev != f.revision {
		return 0, errors.New("wrong activity revision")
	}
	f.rows = append(f.rows, a)
	return int64(len(f.rows)), nil
}

func TestConversationTurnSourcesAndNewRevisionAck(t *testing.T) {
	for _, src := range []convTurnSource{
		{Origin: "human", SourceActivityIDs: []int64{41}},
		steerSource([]convSteer{{Text: "insert", UserActivityID: 42, Mode: "steer"}, {Text: "interrupt", UserActivityID: 43, Mode: "interrupt"}}),
		{Origin: "delegation", SourceActivityIDs: []int64{44, 45}},
		{Origin: "system", Reason: "resume", SourceActivityIDs: []int64{46}},
		{Origin: "trigger", SourceActivityIDs: []int64{47}},
		{Origin: "system", Reason: "retest", SourceActivityIDs: []int64{48}},
		{Origin: "human", Reason: "terminal_injection", SourceActivityIDs: []int64{49}},
	} {
		t.Run(src.Origin+"/"+src.Reason, func(t *testing.T) {
			store := &conversationTurnFixture{revision: 12}
			rev, err := recordConversationTurn(t.Context(), store, 73, "prompt", src)
			if err != nil || rev != 12 || len(store.rows) == 0 || !reflect.DeepEqual(store.links, src.SourceActivityIDs) {
				t.Fatalf("source/turn recording failed: rev=%d err=%v fixture=%+v", rev, err, store)
			}
			started := store.rows[0]
			if started.Kind != "turn_started" || started.Revision != 12 {
				t.Fatalf("wrong boundary: %+v", started)
			}
			var meta struct {
				Origin string  `json:"origin"`
				IDs    []int64 `json:"source_activity_ids"`
				Reason string  `json:"reason"`
			}
			if err := json.Unmarshal(started.Metadata, &meta); err != nil || meta.Origin != src.Origin || meta.Reason != src.Reason || !reflect.DeepEqual(meta.IDs, src.SourceActivityIDs) {
				t.Fatalf("wrong source metadata: %s err=%v", started.Metadata, err)
			}
			wantCalls := []string{"allocate", "link", "turn_started"}
			if len(src.Steers) > 0 {
				wantCalls = append(wantCalls, "steer_ack")
				ack := store.rows[1]
				var ackMeta struct {
					Revision int64   `json:"revision"`
					Boundary string  `json:"boundary"`
					IDs      []int64 `json:"source_activity_ids"`
				}
				if err := json.Unmarshal(ack.Metadata, &ackMeta); err != nil || ack.Revision != rev || ackMeta.Revision != rev || ackMeta.Boundary != "new-turn" || !reflect.DeepEqual(ackMeta.IDs, src.SourceActivityIDs) {
					t.Fatalf("new-turn ack bound to wrong revision/inputs: %+v metadata=%s", ack, ack.Metadata)
				}
			}
			if !reflect.DeepEqual(store.calls, wantCalls) {
				t.Fatalf("ack occurred before the new revision: %v", store.calls)
			}
		})
	}
	for _, failed := range []*conversationTurnFixture{{revision: 0}, {err: errors.New("allocation failed")}} {
		_, _ = recordConversationTurn(t.Context(), failed, 73, "prompt", steerSource([]convSteer{{UserActivityID: 42}}))
		if !reflect.DeepEqual(failed.calls, []string{"allocate"}) {
			t.Fatalf("ack emitted without a new revision: %+v", failed)
		}
	}
}

func TestConversationNoticeSourceIDsSurviveDrain(t *testing.T) {
	s := &Server{convNotes: map[int64][]convNotice{73: {{Text: "first", ActivityID: 41}, {Text: "second", ActivityID: 42}, {Text: "write failed"}}}}
	text, ids := joinConvNotices(s.takeConvNotes(73))
	if text != "first\nsecond\nwrite failed" || !reflect.DeepEqual(ids, []int64{41, 42}) || len(s.takeConvNotes(73)) != 0 {
		t.Fatalf("notice text/source IDs lost: text=%q ids=%v", text, ids)
	}
	var meta map[string]any
	if err := json.Unmarshal((convTurnSource{Origin: "system", SourceActivityIDs: []int64{0, 42, 42, -1}}).metadata(), &meta); err != nil {
		t.Fatal(err)
	}
	if got := meta["source_activity_ids"].([]any); len(got) != 1 || got[0] != float64(42) {
		t.Fatalf("invalid/duplicate source IDs leaked: %v", got)
	}
}
