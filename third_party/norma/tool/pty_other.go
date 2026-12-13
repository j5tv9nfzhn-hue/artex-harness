//go:build windows

// Modified for the independent artex-harness Norma core (2026-12-12).
// Original Norma portions: Apache-2.0; derived distribution: AGPL-3.0. See NOTICE.

package tool

import (
	"errors"
	"os"
	"os/exec"
)

// startPTY is unsupported on Windows (no ConPTY integration yet). Interactive
// shell sessions degrade to an explicit error there.
func startPTY(_ *exec.Cmd, _, _ int) (*os.File, error) {
	return nil, errors.New("interactive shell (PTY) is not supported on this platform")
}

func ptySupported() bool { return false }
