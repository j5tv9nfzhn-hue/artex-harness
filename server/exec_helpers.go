package server

// Shell execution helpers for the conversation workspace exec endpoint
// (extracted from the deleted task terminal handler in ADR-0007; the
// conversation workspace exec path is the surviving consumer).

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"time"
)

const (
	maxExecCommandRunes = 8000
	maxExecOutputBytes  = 64 << 10
	defaultExecTimeout  = 60 * time.Second
)

// harnessExec runs one shell command in the task workspace.

// runShellCommand executes cmdline with bash -lc inside dir, bounded by timeout and
// by an output cap so a runaway command cannot blow up the control plane.
func runShellCommand(parent context.Context, dir, cmdline string, timeout time.Duration) (string, int, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	c := exec.CommandContext(ctx, "bash", "-lc", cmdline)
	// Own process group + watchdog: without the group kill, a command that
	// backgrounds a child (`something &`) leaves it holding the output pipes and
	// CombinedOutput never returns even after the timeout killed bash.
	detachShell(c)
	c.Dir = dir
	watchDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			if c.Process != nil {
				killShellTree(c.Process)
			}
		case <-watchDone:
		}
	}()
	out, err := c.CombinedOutput()
	close(watchDone)
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		} else {
			code = -1
		}
	}
	if ctx.Err() == context.DeadlineExceeded {
		return string(clipBytes(out, maxExecOutputBytes)) + fmt.Sprintf("\n[超时：超过 %s 被终止]", timeout), 124, fmt.Errorf("timeout")
	}
	return string(clipBytes(out, maxExecOutputBytes)), code, err
}

// clipBytes cuts b to n bytes on a rune boundary.
func clipBytes(b []byte, n int) []byte {
	if len(b) <= n {
		return b
	}
	cut := n
	for cut > 0 && !utf8StartByte(b[cut]) {
		cut--
	}
	return append(b[:cut:cut], []byte("\n…(输出已截断)")...)
}

func utf8StartByte(b byte) bool { return b&0xC0 != 0x80 }

// clip4LLM bounds what gets handed to the model: the agent does not need 64 KB of
// terminal scrollback, and injecting it would burn the context window.
func clip4LLM(s string) string {
	const n = 6000
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "\n…(已截断)"
}
