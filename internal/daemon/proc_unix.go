//go:build !windows

package daemon

import (
	"errors"
	"os/exec"
	"syscall"
)

// configureProbeProcessGroup puts the model probe child into its own process
// group so a ctx timeout kills the whole tree (pi plus anything it spawned)
// instead of only the direct child. Mirrors internal/agent's process handling.
func configureProbeProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killProbeProcessGroup force-kills the process group led by cmd. The child
// is a group leader (configureProbeProcessGroup), so the negative pid reaches
// pi and anything it spawned. ESRCH means it already exited.
func killProbeProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil && !errors.Is(err, syscall.ESRCH) {
		return cmd.Process.Kill()
	}
	return nil
}
