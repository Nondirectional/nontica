//go:build windows

// Adapted from multica server/pkg/agent/proc_windows.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.

package agent

import (
	"os/exec"
	"syscall"
	"time"
)

// configureProcessGroup is a no-op on Windows. The MVP target is Linux; a
// job-object based process tree is out of scope for this port.
func configureProcessGroup(cmd *exec.Cmd) {}

// releaseProcessGroup is a no-op on Windows.
func releaseProcessGroup(cmd *exec.Cmd) {}

// signalProcessGroup degrades to signalling the direct child. SIGKILL maps to
// Process.Kill because os.Process.Signal does not support termination signals
// on Windows.
func signalProcessGroup(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if sig == syscall.SIGKILL {
		_ = cmd.Process.Kill()
		return
	}
	_ = cmd.Process.Signal(sig)
}

// KillProcessGroup is a no-op on Windows: process groups do not exist, and the
// MVP targets Linux. The caller logs the shutdown timeout either way.
func KillProcessGroup(pid int) error {
	return nil
}

// waitProcessGroupGone cannot observe a Unix process group on Windows. Report
// true so cleanup verification does not fail runs for a bound it cannot check.
func waitProcessGroupGone(cmd *exec.Cmd, timeout time.Duration) bool {
	return true
}
