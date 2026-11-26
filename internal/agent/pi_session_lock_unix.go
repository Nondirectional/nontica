//go:build !windows

// Adapted from multica server/pkg/agent/pi_session_lock_unix.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.
//
// Deviation from multica: the lock uses syscall.Flock instead of
// golang.org/x/sys/unix so the package stays on the standard library.

package agent

import (
	"errors"
	"os"
	"syscall"
)

// tryLockPiSessionFile takes a non-blocking exclusive lock on the transcript.
// The daemon can launch more than one task at a time, and Pi appends directly
// to this JSONL, so the lock must cover the complete child-process lifetime.
// The kernel releases it if the daemon dies.
func tryLockPiSessionFile(path string) (*os.File, bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, false, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return f, true, nil
}

func releasePiSessionFileLock(f *os.File) {
	if f == nil {
		return
	}
	_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	_ = f.Close()
}
