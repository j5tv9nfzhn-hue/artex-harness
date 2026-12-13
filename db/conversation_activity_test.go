package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"
)

// An in-memory database/sql fixture verifies the production query/Scan contract
// without a PostgreSQL connection or a schema reset in the test itself.
type convActivityConnector struct {
	query func(string, []driver.NamedValue) (driver.Rows, error)
}

func (c *convActivityConnector) Connect(context.Context) (driver.Conn, error) {
	return &convActivityConn{c}, nil
}
func (c *convActivityConnector) Driver() driver.Driver { return convActivityDriver{} }

type convActivityDriver struct{}

func (convActivityDriver) Open(string) (driver.Conn, error) {
	return nil, errors.New("fixture requires connector")
}

type convActivityConn struct{ *convActivityConnector }

func (*convActivityConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (*convActivityConn) Close() error              { return nil }
func (*convActivityConn) Begin() (driver.Tx, error) { return nil, errors.New("unexpected transaction") }
func (c *convActivityConn) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	return c.query(query, args)
}

type convActivityRows struct {
	cols []string
	rows [][]driver.Value
}

func (r *convActivityRows) Columns() []string { return r.cols }
func (*convActivityRows) Close() error        { return nil }
func (r *convActivityRows) Next(dest []driver.Value) error {
	if len(r.rows) == 0 {
		return io.EOF
	}
	copy(dest, r.rows[0])
	r.rows = r.rows[1:]
	return nil
}

func TestConversationActivityAppendMetadataContract(t *testing.T) {
	for _, tc := range []struct {
		name        string
		activity    Activity
		explicitRev int64
		wantRev     int64
		metadata    string
	}{
		{"legacy defaults", Activity{Kind: "user"}, 0, 0, `{}`},
		{"activity revision", Activity{Kind: "text", Revision: 7, Metadata: json.RawMessage(`{"item_id":"stable","origin":"human"}`)}, 0, 7, `{"item_id":"stable","origin":"human"}`},
		{"explicit revision", Activity{Kind: "result", Revision: 7, Metadata: json.RawMessage(`{"status":"completed"}`)}, 12, 12, `{"status":"completed"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connector := &convActivityConnector{query: func(query string, args []driver.NamedValue) (driver.Rows, error) {
				if !strings.Contains(query, "metadata)") || !strings.Contains(query, "$14)") || len(args) != 14 {
					t.Fatalf("metadata missing from INSERT: %s args=%v", query, args)
				}
				if args[0].Value != int64(73) || args[1].Value != tc.wantRev {
					t.Fatalf("wrong conversation/revision arguments: %v", args[:2])
				}
				if got, ok := args[13].Value.([]byte); !ok || string(got) != tc.metadata {
					t.Fatalf("metadata=%v want=%s", args[13].Value, tc.metadata)
				}
				return &convActivityRows{cols: []string{"id"}, rows: [][]driver.Value{{int64(81)}}}, nil
			}}
			pg := &DB{sql.OpenDB(connector)}
			t.Cleanup(func() { _ = pg.Close() })
			var id int64
			var err error
			if tc.explicitRev > 0 {
				id, err = pg.AppendConvActivityRev(73, tc.explicitRev, tc.activity)
			} else {
				id, err = pg.AppendConvActivity(73, tc.activity)
			}
			if err != nil || id != 81 {
				t.Fatalf("append id=%d err=%v", id, err)
			}
		})
	}
}

func TestConversationActivityReadersRevisionMetadataAndEmpty(t *testing.T) {
	meta := `{"item_id":"stable","origin":"delegation","status":"completed","source_activity_ids":[41]}`
	for _, reader := range []string{"incremental", "page", "revisions"} {
		for _, empty := range []bool{false, true} {
			t.Run(reader+map[bool]string{false: "/row", true: "/empty"}[empty], func(t *testing.T) {
				connector := &convActivityConnector{query: func(query string, args []driver.NamedValue) (driver.Rows, error) {
					if !strings.Contains(query, "revision") || !strings.Contains(query, "metadata") || args[0].Value != int64(73) {
						t.Fatalf("reader lost metadata/revision: %s args=%v", query, args)
					}
					row := []driver.Value{int64(81), "harness", "result", "", "", false, "short", time.Now(), int64(11), int64(7), nil, nil, int64(12), []byte(meta)}
					if reader == "revisions" {
						row = []driver.Value{int64(81), int64(12), "harness", "result", "", "", false, "short", "full body", time.Now(), int64(11), int64(7), nil, nil, []byte(meta)}
					}
					cols := make([]string, len(row))
					for i := range cols {
						cols[i] = "fixture"
					}
					rows := &convActivityRows{cols: cols}
					if !empty {
						rows.rows = [][]driver.Value{row}
					}
					return rows, nil
				}}
				pg := &DB{sql.OpenDB(connector)}
				t.Cleanup(func() { _ = pg.Close() })
				var rows []Activity
				var err error
				switch reader {
				case "incremental":
					var cursor int64
					rows, cursor, err = pg.ConvActivityList(73, 80, 200)
					want := int64(81)
					if empty {
						want = 80
					}
					if cursor != want {
						t.Fatalf("since cursor=%d want=%d", cursor, want)
					}
				case "page":
					var hasMore bool
					rows, hasMore, err = pg.ConvActivityPage(73, 0, 200)
					if hasMore {
						t.Fatal("single/empty page hasMore=true")
					}
				case "revisions":
					rows, err = pg.ConvActivityRevisions(73, 1, 12, 200)
				}
				if err != nil {
					t.Fatal(err)
				}
				if empty {
					if rows == nil || len(rows) != 0 {
						t.Fatalf("empty rows=%+v", rows)
					}
					return
				}
				if len(rows) != 1 || rows[0].Revision != 12 || string(rows[0].Metadata) != meta || !reflect.DeepEqual(rows[0].InputTokens, intPtr(11)) {
					t.Fatalf("reader contract mismatch: %+v", rows)
				}
				if reader == "revisions" && rows[0].Detail != "full body" {
					t.Fatalf("revision detail=%q", rows[0].Detail)
				}
			})
		}
	}
}
