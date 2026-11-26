//go:build windows

// Adapted from multica server/pkg/agent/pi_session_lock_windows.go
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.

package agent

import "os"

// tryLockPiSessionFile opens the transcript for the child process. Windows has
// no flock(2); the daemon allocates one session path per task and never runs
// two executions on the same path, so the advisory lock is a no-op here.
func tryLockPiSessionFile(path string) (*os.File, bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return nil, false, err
	}
	return f, true, nil
}

func releasePiSessionFileLock(f *os.File) {
	if f == nil {
		return
	}
	_ = f.Close()
}
