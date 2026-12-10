package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Storage deletion of a traffic entry must release the embedded recorder's
// handles first. On Windows the SQLite index (WAL) stays open, so RemoveAll
// reports "failed" even though the operator explicitly chose to delete storage.
func TestStorageDeleteTrafficReleasesRecorder(t *testing.T) {
	// Pick a concrete free port: the recorder is restarted on the same address
	// after the operation, and we must wait for the first listener to be up
	// before pausing (otherwise the start goroutine races the close).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	m, err := NewManager(t.TempDir(), addr)
	if err != nil {
		t.Skipf("postgres unavailable (%v)", err)
	}
	defer m.Close()
	if m.Traffic() == nil {
		t.Skip("traffic recorder disabled (proxy address or open failed)")
	}
	for i := 0; i < 100; i++ {
		c, derr := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if derr == nil {
			_ = c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	indexDir := filepath.Join(m.dir, "traffic", "_index")
	if _, err := os.Stat(indexDir); err != nil {
		t.Fatalf("index dir missing before delete: %v", err)
	}

	s := &Server{m: m}
	req := httptest.NewRequest("POST", "/api/storage/delete",
		strings.NewReader(`{"items":[{"category":"traffic","name":"_index"}]}`))
	rec := httptest.NewRecorder()
	s.storageDelete(rec, req)
	if rec.Code != 200 {
		t.Fatalf("storage delete=%d %s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Deleted int      `json:"deleted"`
		Failed  []string `json:"failed"`
		Warning string   `json:"warning"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Deleted != 1 || len(resp.Failed) != 0 {
		t.Fatalf("deleted=%d failed=%v (open handles were not released)", resp.Deleted, resp.Failed)
	}
	if resp.Warning != "" {
		t.Fatalf("recorder restart warning: %s", resp.Warning)
	}

	// The recorder must be back, with a working index and the directory recreated.
	tr := m.Traffic()
	if tr == nil {
		t.Fatal("traffic recorder was not restarted")
	}
	if err := tr.DB().PingContext(context.Background()); err != nil {
		t.Fatalf("restarted recorder DB: %v", err)
	}
	if _, err := os.Stat(indexDir); err != nil {
		t.Fatalf("index dir not recreated after resume: %v", err)
	}
}
