package server

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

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
