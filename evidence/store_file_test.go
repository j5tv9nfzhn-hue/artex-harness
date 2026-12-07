package evidence

import (
	"os"
	"strings"
	"testing"
)

func TestWriteBodyFlushesAndPreservesContent(t *testing.T) {
	store := &Store{Dir: t.TempDir()}
	body := "release evidence\n完整正文"
	hash, err := store.writeBody(strings.NewReader(body), int64(len(body)), "")
	if err != nil {
		t.Fatalf("write evidence body: %v", err)
	}
	bodyPath, err := hashPath(store.Dir, hash)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(bodyPath)
	if err != nil || string(data) != body {
		t.Fatalf("stored evidence differs: read=%v body=%q", err, data)
	}
	if duplicate, err := store.writeBody(strings.NewReader(body), int64(len(body)), hash); err != nil || duplicate != hash {
		t.Fatalf("repeated evidence write: hash=%q err=%v", duplicate, err)
	}
	if _, err := store.writeBody(strings.NewReader(body), int64(len(body)+1), ""); err == nil {
		t.Fatal("incomplete body must still fail")
	}
}
