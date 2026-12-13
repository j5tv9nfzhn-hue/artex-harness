package delegation

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type failedJournal struct {
	writeErr, closeErr error
	short              bool
}

func (f failedJournal) Write(p []byte) (int, error) {
	if f.writeErr != nil {
		return 0, f.writeErr
	}
	if f.short {
		return len(p) - 1, nil
	}
	return len(p), nil
}
func (f failedJournal) Close() error { return f.closeErr }

func TestJournalFailuresAreVisibleWithoutStoppingExecution(t *testing.T) {
	boom := errors.New("injected I/O failure")
	for _, tc := range []struct {
		name    string
		file    failedJournal
		openErr error
		want    string
	}{
		{name: "open", openErr: boom, want: "open"},
		{name: "write", file: failedJournal{writeErr: boom}, want: "write"},
		{name: "short write", file: failedJournal{short: true}, want: "write"},
		{name: "close", file: failedJournal{closeErr: boom}, want: "close"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := New(t.TempDir())
			var diagnostics []string
			reg.journalError = func(op string, err error) {
				if err == nil {
					t.Fatal("empty journal diagnostic")
				}
				diagnostics = append(diagnostics, op)
			}
			reg.openJournal = func(string) (io.WriteCloser, error) {
				if tc.openErr != nil {
					return nil, tc.openErr
				}
				return tc.file, nil
			}
			id := reg.Start("general", "private prompt not in diagnostic", "test", "", true, time.Now())
			if id == "" {
				t.Fatal("journal failure stopped execution")
			}
			if strings.Join(diagnostics, ",") != tc.want {
				t.Fatalf("diagnostics=%v want %s", diagnostics, tc.want)
			}
			restored := New(reg.dir)
			n, err := restored.Restore()
			if err != nil || n != 0 {
				t.Fatalf("failure invented durable record: n=%d err=%v", n, err)
			}
		})
	}
}

func TestJournalMkdirFailureIsVisible(t *testing.T) {
	parent := t.TempDir()
	block := filepath.Join(parent, "file")
	if err := os.WriteFile(block, []byte("not a directory"), 0600); err != nil {
		t.Fatal(err)
	}
	reg := New(filepath.Join(block, "journal"))
	var operation string
	reg.journalError = func(op string, _ error) { operation = op }
	reg.Start("general", "test", "test", "", true, time.Now())
	if operation != "mkdir" {
		t.Fatalf("operation=%q", operation)
	}
}
