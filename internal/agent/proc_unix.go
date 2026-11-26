//go:build !windows

// Adapted from multica server/pkg/agent/proc_other.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.

package agent

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// configureProcessGroup puts the child into its own process group (it becomes
// the group leader, so the group id equals the child pid). This lets the
// daemon signal the entire tree — the Pi CLI plus any tool subprocess it
// spawns — in one call instead of killing only the direct child and leaking
// grandchildren after a task is cancelled.
func configureProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// releaseProcessGroup is a no-op on Unix: a process group needs no handle and
// is gone once its members are.
func releaseProcessGroup(cmd *exec.Cmd) {}

// signalProcessGroup sends sig to the whole process group led by the command
// (when it was started with configureProcessGroup), falling back to the single
// process if the group send fails. Targeting the group (negative pid) reaches
// the descendants the agent spawned, not just the leader.
func signalProcessGroup(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, sig); err != nil {
		_ = cmd.Process.Signal(sig)
	}
}

// KillProcessGroup force-kills the process group led by pid. Because the agent
// runs as a group leader (configureProcessGroup), a negative pid reaches the
// Pi CLI and every tool subprocess it spawned.
func KillProcessGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return err
	}
	return nil
}

// waitProcessGroupGone polls until the process group led by cmd has no
// members left or timeout elapses. A zero timeout performs a single check.
func waitProcessGroupGone(cmd *exec.Cmd, timeout time.Duration) bool { //nolint:unused // multica parity helper; the Linux cleanup tracker verifies groups via /proc
	if cmd == nil || cmd.Process == nil {
		return false
	}
	deadline := time.Now().Add(timeout)
	for {
		err := syscall.Kill(-cmd.Process.Pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(10 * time.Millisecond)
	}
}
