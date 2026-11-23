//go:build !windows

package server

import (
	"os"
	"os/exec"
	"syscall"
)

// detachShell puts the child in its own process group so a cancellation can kill
// the whole tree (see killShellTree). Without it, CommandContext only kills the
// shell itself and a backgrounded grandchild keeps holding the output pipes —
// CombinedOutput then waits for pipe EOF forever.
func detachShell(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killShellTree kills the child's process group, falling back to the lone process.
func killShellTree(p *os.Process) {
	if err := syscall.Kill(-p.Pid, syscall.SIGKILL); err != nil {
		_ = p.Kill()
	}
}
