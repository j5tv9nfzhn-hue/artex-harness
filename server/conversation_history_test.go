package server

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Autumn-27/artex/db"
	"github.com/j5tv9nfzhn-hue/norma/transcript"
)

// These integration tests require the existing explicitly isolated test database
// harness. Do not run the server suite against a user's live database.
func TestConversationArchiveAndForkHistory(t *testing.T) {
	s, _ := newRetestServer(t)
	source, err := s.m.pg.CreateConversation("auto", strings.Repeat("源", 200), nil)
	if err != nil {
		t.Fatal(err)
	}
	ids := []int64{source.ID}
	t.Cleanup(func() {
		for i := len(ids) - 1; i >= 0; i-- {
			_ = s.m.pg.DeleteConversation(ids[i])
		}
	})
	activityID, err := s.m.pg.AppendConvActivity(source.ID, db.Activity{Kind: "user", Summary: "short", Detail: "full history\nremember jade-482"})
	if err != nil {
		t.Fatal(err)
	}

	if !s.reserveConversation(source.ID) {
		t.Fatal("could not reserve source")
	}
	for _, operation := range []struct {
		handler http.HandlerFunc
		body    string
	}{
		{s.pgRenameConversation, `{"archived":true}`},
		{s.pgForkConversation, `{}`},
	} {
		w := retestRequest(operation.handler, http.MethodPost, source.ID, operation.body)
		if w.Code != http.StatusConflict {
			t.Fatalf("busy operation status=%d body=%s", w.Code, w.Body)
		}
	}
	s.releaseConversation(source.ID)

	w := retestRequest(s.pgRenameConversation, http.MethodPatch, source.ID, `{"archived":true,"pinned":true}`)
	var archived db.Conversation
	if err := json.Unmarshal(w.Body.Bytes(), &archived); err != nil || w.Code != 200 || !archived.Archived || archived.ArchivedAt == nil || !archived.Pinned {
		t.Fatalf("archive status=%d body=%s err=%v", w.Code, w.Body, err)
	}
	w = retestRequest(s.pgSendConversationMessage, http.MethodPost, source.ID, `{"message":"continue"}`)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "先恢复") {
		t.Fatalf("archived send status=%d body=%s", w.Code, w.Body)
	}
	w = retestRequest(s.pgListConversations, http.MethodGet, 0, "")
	var list struct {
		Conversations []conversationListItem `json:"conversations"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	foundArchived := false
	for _, c := range list.Conversations {
		if c.ID == source.ID && c.Archived {
			foundArchived = true
		}
	}
	if !foundArchived {
		t.Fatal("default list hid archived history")
	}

	w = retestRequest(s.pgForkConversation, http.MethodPost, source.ID, "")
	var child db.Conversation
	if err := json.Unmarshal(w.Body.Bytes(), &child); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("fork status=%d body=%s err=%v", w.Code, w.Body, err)
	}
	ids = append(ids, child.ID)
	if child.ParentConversationID == nil || *child.ParentConversationID != source.ID || child.AgentKey != source.AgentKey || child.Archived || child.Pinned || utf8.RuneCountInString(child.Title) != 200 || !strings.HasSuffix(child.Title, " · 分支") {
		t.Fatalf("fork metadata=%+v", child)
	}
	activities, _, err := s.m.pg.ConvActivityList(child.ID, 0, 100)
	if err != nil || len(activities) != 1 || activities[0].ID <= activityID {
		t.Fatalf("cloned history/cursor=%+v err=%v", activities, err)
	}
	detail, err := s.m.pg.ConvActivityDetail(child.ID, activities[0].ID)
	if err != nil || detail != "full history\nremember jade-482" {
		t.Fatalf("clone detail=%q err=%v", detail, err)
	}
	store := transcript.NewStore(filepath.Join(s.m.dir, "transcripts"))
	records, err := store.Load(store.MainPath(s.convBusyKey(child.ID)))
	if err != nil || len(records) == 0 || !strings.Contains(records[0].Message.Text(), "jade-482") {
		t.Fatalf("fork lost model context: %+v err=%v", records, err)
	}
	unchanged, err := s.m.pg.GetConversation(source.ID)
	if err != nil || !unchanged.Archived || !unchanged.Pinned || !unchanged.UpdatedAt.Equal(archived.UpdatedAt) {
		t.Fatalf("fork modified source=%+v err=%v", unchanged, err)
	}
	w = retestRequest(s.pgRenameConversation, http.MethodPatch, source.ID, `{"archived":false,"pinned":false,"title":"restored"}`)
	if w.Code != 200 {
		t.Fatalf("restore status=%d body=%s", w.Code, w.Body)
	}
	items, _, _ := s.m.pg.ConvActivityList(source.ID, 0, 100)
	if len(items) != 1 || items[0].ID != activityID {
		t.Fatal("archive/restore changed history")
	}
}

func TestConversationForkPrepareFailureRollsBack(t *testing.T) {
	s, _ := newRetestServer(t)
	source, err := s.m.pg.CreateConversation("auto", "source", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.m.pg.DeleteConversation(source.ID)
	var childID int64
	cleaned := false
	_, err = s.m.pg.ForkConversation(source.ID, "failed fork", func(child *db.Conversation, _ []db.Activity) (func(), error) {
		childID = child.ID
		return func() { cleaned = true }, errors.New("disk failure")
	})
	if err == nil || !cleaned {
		t.Fatalf("failed prepare did not clean up: err=%v cleaned=%v", err, cleaned)
	}
	child, err := s.m.pg.GetConversation(childID)
	if err != nil || child != nil {
		t.Fatalf("failed fork became visible: %+v err=%v", child, err)
	}
	logs := filepath.Join(s.m.dir, "transcripts")
	if err := os.MkdirAll(logs, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logs, s.convBusyKey(source.ID)+".jsonl"), []byte("{broken"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := retestRequest(s.pgForkConversation, http.MethodPost, source.ID, `{}`)
	if w.Code != 500 {
		t.Fatalf("corrupt transcript status=%d body=%s", w.Code, w.Body)
	}
	var count int
	if err := s.m.pg.QueryRow(`SELECT count(*) FROM conversations WHERE parent_id=$1`, source.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("file failure left visible fork: count=%d err=%v", count, err)
	}
	if !s.reserveConversation(source.ID) {
		t.Fatal("failed fork left source busy")
	}
	s.releaseConversation(source.ID)
}
