//go:build windows

package daemon

import "os/exec"

// configureProbeProcessGroup is a no-op on Windows: process groups are a
// Unix concept and the ctx cancellation already kills the direct child.
func configureProbeProcessGroup(cmd *exec.Cmd) {}

// killProbeProcessGroup falls back to killing the direct child; there is no
// process group to signal on Windows.
func killProbeProcessGroup(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
