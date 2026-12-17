//go:build !windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The helper owns a child that inherits stdout and ignores SIGTERM. Closing
// stdin or killing only the leader must not count as successful cleanup.
func TestCodexReapsProcessGroupWithBlockedWriter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codex")
	script := `#!/bin/sh
trap '' TERM
read -r init
id=$(printf '%s' "$init" | sed -n 's/.*"id":"\([^"]*\)".*/\1/p')
printf '{"id":"%s","result":{"userAgent":"test"}}\n' "$id"
read -r ready
sleep 30 &
echo $! > child.pid
wait
`
	if err := os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	rpc, err := startCodexRPC(t.Context(), path, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rpc.Close() }()
	ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	defer cancel()
	if err = rpc.Call(ctx, "blocked", strings.Repeat("x", 1<<20), nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked writer: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "child.pid"))
	if err != nil {
		t.Fatal(err)
	}
	var child int
	if _, err = fmt.Sscan(string(data), &child); err != nil || child <= 0 {
		t.Fatalf("child pid %q", data)
	}
	start := time.Now()
	if err = rpc.Close(); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 7*time.Second {
		t.Fatal("cleanup exceeded grace period")
	}
	for _, pid := range []int{rpc.PID(), child} {
		if err = syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Fatalf("pid %d remains after Close: %v", pid, err)
		}
	}
}
