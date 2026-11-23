//go:build windows

package server

import (
	"os"
	"os/exec"
)

// Windows has no process groups in the Unix sense: leave the command attached
// and kill only the direct process. A backgrounded grandchild outliving the
// command is still possible there; the timeout still bounds the request.
func detachShell(cmd *exec.Cmd) {}

func killShellTree(p *os.Process) { _ = p.Kill() }
