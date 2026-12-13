package replay

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
)

type memoryConversation struct {
	exists                              bool
	acts                                []db.Activity
	revs                                []db.ConvRevision
	activityCursors, revisionCursors    []int64
	activityErr, revisionErr, existsErr error
	afterActivity                       func()
	badActivity, badRevision            bool
}

func (m *memoryConversation) ConversationExists(ctx context.Context, id int64) (bool, error) {
	return m.exists, m.existsErr
}
func (m *memoryConversation) ConvActivityRevisionsPage(ctx context.Context, id, from, to, after int64, limit int) ([]db.Activity, error) {
	m.activityCursors = append(m.activityCursors, after)
	if m.activityErr != nil {
		return nil, m.activityErr
	}
	if m.afterActivity != nil {
		m.afterActivity()
	}
	if m.badActivity {
		return []db.Activity{{ID: after, Revision: from}}, nil
	}
	var out []db.Activity
	for _, a := range m.acts {
		if a.ID > after && a.Revision >= from && (to <= 0 || a.Revision <= to) {
			out = append(out, a)
			if len(out) == limit {
				break
			}
		}
	}
	return out, ctx.Err()
}
func (m *memoryConversation) ListConvRevisionsPage(ctx context.Context, id, from, to, after int64, limit int) ([]db.ConvRevision, error) {
	m.revisionCursors = append(m.revisionCursors, after)
	if m.revisionErr != nil {
		return nil, m.revisionErr
	}
	if m.badRevision {
		return []db.ConvRevision{{Revision: after}}, nil
	}
	var out []db.ConvRevision
	for _, r := range m.revs {
		if r.Revision > after && r.Revision >= from && (to <= 0 || r.Revision <= to) {
			out = append(out, r)
			if len(out) == limit {
				break
			}
		}
	}
	return out, ctx.Err()
}

func TestLoadConversationAllPages(t *testing.T) {
	m := &memoryConversation{exists: true}
	at := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	in, out, read, write := 101, 17, 8, 3
	// More than 5000 rows in one revision catches the incorrect revision cursor.
	for i := int64(1); i <= 5007; i++ {
		m.acts = append(m.acts, db.Activity{ID: i * 2, Revision: 1, Kind: "future-kind", Worker: "main",
			Tool: "Read", ToolUseID: "call", Summary: "index", Detail: "full body", IsError: true,
			CreatedAt: at, InputTokens: &in, OutputTokens: &out, CacheReadTokens: &read, CacheWriteTokens: &write})
	}
	for i := int64(1); i <= 1007; i++ {
		m.revs = append(m.revs, db.ConvRevision{Revision: i, TurnKind: "user", TurnRef: fmt.Sprint(i), Summary: "boundary", CreatedAt: at.Format(time.RFC3339Nano)})
	}
	run, err := LoadConversation(context.Background(), m, 42, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if run.ItemCount() != 5007 || len(run.Turns) != 1007 || run.Truncated {
		t.Fatalf("items=%d turns=%d truncated=%v", run.ItemCount(), len(run.Turns), run.Truncated)
	}
	if !reflect.DeepEqual(m.activityCursors, []int64{0, 10000}) || !reflect.DeepEqual(m.revisionCursors, []int64{-1, 1000}) {
		t.Fatalf("cursors: activities=%v revisions=%v", m.activityCursors, m.revisionCursors)
	}
	last := run.Turns[1006]
	if last.Revision != 1007 || last.Summary != "boundary" || last.Ref != "1007" || !last.At.Equal(at) {
		t.Fatalf("last metadata=%+v", last)
	}
	e := run.Turns[0].Items[5006]
	if e.Kind != "future-kind" || e.Detail != "full body" || e.InputTokens != in || e.OutputTokens != out || e.CacheReadTokens != read || e.CacheWriteTokens != write || e.ToolUseID != "call" || !e.IsError {
		t.Fatalf("lost activity data: %+v", e)
	}
	if run.Task != "42" || run.ExplorationID != 0 || run.From != 0 || run.To != 0 {
		t.Fatalf("wire identity=%+v", run)
	}
}

func TestLoadConversationRangeAndEmpty(t *testing.T) {
	m := &memoryConversation{exists: true}
	for i := int64(0); i < 1010; i++ {
		m.acts = append(m.acts, db.Activity{ID: i + 1, Revision: i, Kind: "text"})
		m.revs = append(m.revs, db.ConvRevision{Revision: i, TurnKind: "user", CreatedAt: time.Unix(i, 0).UTC().Format(time.RFC3339Nano)})
	}
	for _, bounds := range [][2]int64{{0, 0}, {1001, 1005}, {1008, 0}, {2000, 2005}} {
		run, err := LoadConversation(context.Background(), m, 9, bounds[0], bounds[1])
		if err != nil {
			t.Fatal(err)
		}
		want := 0
		for i := int64(0); i < 1010; i++ {
			if i >= bounds[0] && (bounds[1] == 0 || i <= bounds[1]) {
				want++
			}
		}
		if run.ItemCount() != want || len(run.Turns) != want || run.From != bounds[0] || run.To != bounds[1] {
			t.Fatalf("bounds=%v count=%d turns=%d want=%d", bounds, run.ItemCount(), len(run.Turns), want)
		}
		if run.Turns == nil {
			t.Fatal("empty wire turns must remain [] rather than null")
		}
	}
}

func TestLoadConversationExactPages(t *testing.T) {
	m := &memoryConversation{exists: true}
	for i := int64(1); i <= 5000; i++ {
		m.acts = append(m.acts, db.Activity{ID: i, Revision: 1})
	}
	for i := int64(1); i <= 1000; i++ {
		m.revs = append(m.revs, db.ConvRevision{Revision: i, CreatedAt: time.Unix(i, 0).UTC().Format(time.RFC3339Nano)})
	}
	run, err := LoadConversation(context.Background(), m, 1, 0, 0)
	if err != nil || run.Truncated || len(m.activityCursors) != 2 || len(m.revisionCursors) != 2 {
		t.Fatalf("exact page completion: run=%v err=%v", run, err)
	}
}

func TestLoadConversationErrorsAndCancellation(t *testing.T) {
	fault := errors.New("read denied")
	for _, tc := range []struct {
		name   string
		source *memoryConversation
		want   error
	}{
		{"missing", &memoryConversation{}, ErrNoConversation},
		{"identity", &memoryConversation{existsErr: fault}, fault},
		{"activity", &memoryConversation{exists: true, activityErr: fault}, fault},
		{"revision", &memoryConversation{exists: true, revisionErr: fault}, fault},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if run, err := LoadConversation(context.Background(), tc.source, 1, 0, 0); run != nil || !errors.Is(err, tc.want) {
				t.Fatalf("run=%v err=%v", run, err)
			}
		})
	}
	for _, m := range []*memoryConversation{{exists: true, badActivity: true}, {exists: true, badRevision: true}, {exists: true, revs: []db.ConvRevision{{Revision: 1, CreatedAt: "broken"}}}} {
		if _, err := LoadConversation(context.Background(), m, 1, 0, 0); err == nil {
			t.Fatal("bad page must fail, never loop or silently omit")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := LoadConversation(ctx, &memoryConversation{exists: true}, 1, 0, 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	m := &memoryConversation{exists: true, afterActivity: cancel}
	if run, err := LoadConversation(ctx, m, 1, 0, 0); run != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-load cancellation: %v %v", run, err)
	}
	if _, err := LoadConversation(context.Background(), nil, 1, 0, 0); !errors.Is(err, ErrNoConversation) {
		t.Fatal(err)
	}
}
