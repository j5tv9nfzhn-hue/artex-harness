package server

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Autumn-27/artex/db"
	"github.com/Autumn-27/artex/harness/replay"
)

// A database/sql connector exercises the real DB paging methods without opening
// PostgreSQL, applying schema, or requiring credentials. It rejects old capped
// queries so a handler accidentally returning to the legacy path fails the test.
type observeConnector struct{ fixture *observeFixture }
type observeFixture struct {
	activities, revisions        int64
	missing                      bool
	pageError                    error
	activityPages, revisionPages int
}

func (c observeConnector) Connect(context.Context) (driver.Conn, error) {
	return &observeConn{fixture: c.fixture}, nil
}
func (c observeConnector) Driver() driver.Driver { return observeDriver{} }

type observeDriver struct{}

func (observeDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("unexpected network connection")
}

type observeConn struct{ fixture *observeFixture }

func (*observeConn) Close() error              { return nil }
func (*observeConn) Begin() (driver.Tx, error) { return nil, errors.New("unexpected transaction") }
func (*observeConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepared query")
}

type observeRows struct {
	columns int
	values  [][]driver.Value
}

func (r *observeRows) Columns() []string {
	out := make([]string, r.columns)
	for i := range out {
		out[i] = fmt.Sprint(i)
	}
	return out
}
func (*observeRows) Close() error { return nil }
func (r *observeRows) Next(dst []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dst, r.values[0])
	r.values = r.values[1:]
	return nil
}
func (c *observeConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f := c.fixture
	at := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	if strings.Contains(query, "SELECT EXISTS") {
		return &observeRows{1, [][]driver.Value{{!f.missing}}}, nil
	}
	if strings.Contains(query, "FROM conversations WHERE id=$1") {
		r := &observeRows{columns: 11}
		if !f.missing {
			r.values = [][]driver.Value{{int64(1), "harness", "observe", nil, nil, nil, nil, "", "", at, at}}
		}
		return r, nil
	}
	if f.pageError != nil {
		return nil, f.pageError
	}
	if len(args) != 5 || !strings.Contains(query, "revision >= $2") || !strings.Contains(query, "revision <= $3") {
		return nil, fmt.Errorf("not a ranged cursor query: %s", query)
	}
	from, to, after, limit := args[1].Value.(int64), args[2].Value.(int64), args[3].Value.(int64), args[4].Value.(int64)
	if strings.Contains(query, "FROM conversation_activities") {
		if !strings.Contains(query, "id > $4") || !strings.Contains(query, "ORDER BY id ASC") {
			return nil, errors.New("missing activity id cursor")
		}
		f.activityPages++
		r := &observeRows{columns: 15}
		for id := after + 1; id <= f.activities && int64(len(r.values)) < limit; id++ {
			// Every activity belongs to the same revision: a revision cursor would
			// silently lose the second page even though 1000+ empty turns exist.
			if 1 < from || (to > 0 && to < 1) {
				continue
			}
			r.values = append(r.values, []driver.Value{id, int64(1), "main", "future-kind", "Read", "call", false, "index", "full detail", at, int64(12), int64(3), int64(2), int64(1), []byte(`{}`)})
		}
		return r, nil
	}
	if strings.Contains(query, "FROM conversation_revisions") {
		if !strings.Contains(query, "revision > $4") || !strings.Contains(query, "ORDER BY revision ASC") {
			return nil, errors.New("missing revision cursor")
		}
		f.revisionPages++
		r := &observeRows{columns: 5}
		for rev := after + 1; rev <= f.revisions && int64(len(r.values)) < limit; rev++ {
			if rev < 1 || rev < from || (to > 0 && rev > to) {
				continue
			}
			r.values = append(r.values, []driver.Value{rev, "user", fmt.Sprint(rev), "turn boundary", at})
		}
		return r, nil
	}
	return nil, fmt.Errorf("unexpected SQL: %s", query)
}

func newObserveServer(t *testing.T, f *observeFixture) *Server {
	t.Helper()
	pool := sql.OpenDB(observeConnector{f})
	t.Cleanup(func() { _ = pool.Close() })
	return &Server{m: &Manager{dir: t.TempDir(), pg: &db.DB{DB: pool}}}
}
func observeRequest(s *Server, endpoint, query string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/api/conversations/1/"+endpoint+query, nil)
	r.SetPathValue("id", "1")
	w := httptest.NewRecorder()
	if endpoint == "replay" {
		s.conversationReplay(w, r)
	} else {
		s.conversationTrajectory(w, r)
	}
	return w
}

func TestConversationObserveCompletePagedReplay(t *testing.T) {
	f := &observeFixture{activities: 5007, revisions: 1007}
	s := newObserveServer(t, f)
	w := observeRequest(s, "replay", "")
	if w.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", w.Code, w.Body)
	}
	var body struct {
		Run      replay.Run `json:"run"`
		Markdown string     `json:"markdown"`
		Hash     string     `json:"hash"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Run.ItemCount() != 5007 || len(body.Run.Turns) != 1007 || body.Run.Truncated || f.activityPages != 2 || f.revisionPages != 2 {
		t.Fatalf("items=%d turns=%d pages=%d/%d", body.Run.ItemCount(), len(body.Run.Turns), f.activityPages, f.revisionPages)
	}
	if body.Run.From != 0 || body.Run.To != 0 || body.Run.Task != "1" || body.Run.ExplorationID != 0 || body.Hash != body.Run.Hash() || body.Markdown != replay.RenderMarkdown(&body.Run) {
		t.Fatal("replay response contract changed")
	}
	last := body.Run.Turns[1006]
	if last.Ref != "1007" || last.At.IsZero() {
		t.Fatalf("last boundary lost: %+v", last)
	}
	if body.Run.Turns[0].Items[5006].Detail != "full detail" {
		t.Fatal("full detail lost")
	}
	w = observeRequest(s, "replay", "?from=1001&to=1005")
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Run.From != 1001 || body.Run.To != 1005 || len(body.Run.Turns) != 5 || body.Run.ItemCount() != 0 {
		t.Fatalf("range not preserved: %+v", body.Run)
	}
	// The changed row cap must not widen a caller's earlier bounded request.
	fBounded := &observeFixture{activities: 8, revisions: 3}
	wBounded := observeRequest(newObserveServer(t, fBounded), "replay", "?from=2&to=3")
	var bounded struct {
		Run replay.Run `json:"run"`
	}
	if err := json.Unmarshal(wBounded.Body.Bytes(), &bounded); err != nil {
		t.Fatal(err)
	}
	if bounded.Run.ItemCount() != 0 || len(bounded.Run.Turns) != 2 || bounded.Run.From != 2 || bounded.Run.To != 3 {
		t.Fatalf("bounded result expanded: %+v", bounded.Run)
	}
	w = observeRequest(s, "replay", "?from=1&to=1&format=md")
	if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/markdown") || !strings.Contains(w.Body.String(), "5007 items") {
		t.Fatalf("md response=%d %s", w.Code, w.Header())
	}
}

func TestConversationObserveEmptyAndErrors(t *testing.T) {
	for _, endpoint := range []string{"replay", "trajectory"} {
		t.Run(endpoint, func(t *testing.T) {
			s := newObserveServer(t, &observeFixture{})
			w := observeRequest(s, endpoint, "")
			if w.Code != 200 {
				t.Fatalf("empty status=%d body=%s", w.Code, w.Body)
			}
			var body map[string]json.RawMessage
			if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if endpoint == "replay" {
				var run replay.Run
				if err := json.Unmarshal(body["run"], &run); err != nil || run.ItemCount() != 0 || run.Turns == nil {
					t.Fatalf("empty run=%+v err=%v", run, err)
				}
			} else {
				for _, key := range []string{"view", "system_versions", "subagents", "note"} {
					if _, ok := body[key]; !ok {
						t.Fatalf("missing %s", key)
					}
				}
			}
			missing := newObserveServer(t, &observeFixture{missing: true})
			if got := observeRequest(missing, endpoint, ""); got.Code != 404 {
				t.Fatalf("missing status=%d", got.Code)
			}
			broken := newObserveServer(t, &observeFixture{pageError: errors.New("read denied")})
			if got := observeRequest(broken, endpoint, ""); got.Code != 500 || !strings.Contains(got.Body.String(), "read denied") {
				t.Fatalf("failure=%d %s", got.Code, got.Body)
			}
		})
	}
	s := newObserveServer(t, &observeFixture{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if run, err := s.conversationRun(ctx, &db.Conversation{ID: 1}, 0, 0); run != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation=%v %v", run, err)
	}
}

func TestConversationObserveRequiresAuth(t *testing.T) {
	t.Setenv("ARTEX_DEV_NO_AUTH", "")
	// No Manager: unauthorized requests must never reach the data loader.
	s := &Server{}
	for _, handler := range []http.HandlerFunc{s.conversationReplay, s.conversationTrajectory} {
		w := httptest.NewRecorder()
		s.requireAuth(handler).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/conversations/1/replay", nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("status=%d body=%s", w.Code, w.Body)
		}
	}
}
