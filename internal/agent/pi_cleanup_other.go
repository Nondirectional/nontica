//go:build !linux

// Adapted from multica server/pkg/agent/pi_cleanup_other.go and
// pi_cleanup_exit_other.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.

package agent

import (
	"errors"
	"os/exec"
	"syscall"
)

const piCanObserveRuntimeExit = false

func piRuntimeExited(*exec.Cmd) bool { return false }

func checkPiCleanupSupport() error { return nil }

type piGroupProcessTracker struct{ cmd *exec.Cmd }

func (*piGroupProcessTracker) unobservedTools() bool { return false }

func newPiProcessTracker(cmd *exec.Cmd) piProcessTracker {
	return &piGroupProcessTracker{cmd: cmd}
}

func (*piGroupProcessTracker) snapshot(bool) error { return nil }
func (*piGroupProcessTracker) close()              {}

func (p *piGroupProcessTracker) signal(sig syscall.Signal) error {
	signalProcessGroup(p.cmd, sig)
	return nil
}

func (p *piGroupProcessTracker) remaining() ([]int, error) {
	if waitProcessGroupGone(p.cmd, 0) {
		return nil, nil
	}
	return nil, errors.New("runtime process-tree cleanup could not be confirmed")
}
