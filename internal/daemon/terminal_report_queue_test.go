package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testTerminalReportStore(t *testing.T) *terminalReportStore {
	t.Helper()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	return newTerminalReportStore(Config{
		ServerURL:      "http://localhost:8080",
		WorkspacesRoot: t.TempDir(),
	}, "test-daemon", logger)
}

func TestTerminalReportEnqueueWritesFile(t *testing.T) {
	store := testTerminalReportStore(t)
	record, err := store.enqueue(terminalReportKindComplete, "task-1", map[string]string{"output": "ok"})
	if err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	if record.Version != terminalReportRecordVersion || record.Kind != terminalReportKindComplete {
		t.Fatalf("unexpected record: %+v", record)
	}

	path := filepath.Join(store.dir, terminalReportFileName("task-1"))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat pending record: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("record mode = %o, want 600", info.Mode().Perm())
	}

	// A second identical enqueue must be a no-op.
	if _, err := store.enqueue(terminalReportKindComplete, "task-1", map[string]string{"output": "ok"}); err != nil {
		t.Fatalf("idempotent enqueue: %v", err)
	}
	// A conflicting payload must be rejected.
	if _, err := store.enqueue(terminalReportKindComplete, "task-1", map[string]string{"output": "changed"}); err == nil {
		t.Fatal("conflicting enqueue succeeded, want error")
	}
}

func TestTerminalReportReplayDeliversAndRemoves(t *testing.T) {
	store := testTerminalReportStore(t)
	if _, err := store.enqueue(terminalReportKindFail, "task-2", map[string]string{"error": "boom"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	delivered := 0
	deliver := func(context.Context, terminalReportRecord) error {
		delivered++
		return nil
	}
	pending, count := store.replayOnce(context.Background(), deliver)
	if pending != 0 || count != 1 || delivered != 1 {
		t.Fatalf("replayOnce = pending %d delivered %d (deliver calls %d), want 0/1/1", pending, count, delivered)
	}
	path := filepath.Join(store.dir, terminalReportFileName("task-2"))
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending record still exists: %v", err)
	}
}

func TestTerminalReportPermanentRejectionQuarantines(t *testing.T) {
	store := testTerminalReportStore(t)
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	store.now = func() time.Time { return now }

	if _, err := store.enqueue(terminalReportKindComplete, "task-3", map[string]string{"output": "ok"}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}

	deliver := func(context.Context, terminalReportRecord) error {
		return &requestError{Method: http.MethodPost, Path: "/complete", StatusCode: http.StatusBadRequest, Body: "bad request"}
	}

	// First rejection: counted, stays pending.
	if pending, _ := store.replayOnce(context.Background(), deliver); pending != 1 {
		t.Fatalf("after first rejection pending = %d, want 1", pending)
	}
	// Second rejection ten minutes later: count 2, still pending.
	now = now.Add(10 * time.Minute)
	if pending, _ := store.replayOnce(context.Background(), deliver); pending != 1 {
		t.Fatalf("after second rejection pending = %d, want 1", pending)
	}
	// Third rejection: count 3 + age 10m -> quarantine.
	if pending, _ := store.replayOnce(context.Background(), deliver); pending != 0 {
		t.Fatalf("after third rejection pending = %d, want 0", pending)
	}

	name := terminalReportFileName("task-3")
	if _, err := os.Stat(filepath.Join(store.dir, name)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pending record still exists: %v", err)
	}
	failedPath := filepath.Join(store.failedDir(), name)
	if _, err := os.Stat(failedPath); err != nil {
		t.Fatalf("quarantined record missing: %v", err)
	}
}

func TestPermanentRejectionClassification(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		permanent bool
	}{
		{"bad request", &requestError{StatusCode: http.StatusBadRequest}, true},
		{"forbidden", &requestError{StatusCode: http.StatusForbidden}, true},
		{"task not found", &requestError{StatusCode: http.StatusNotFound, Body: "task not found"}, true},
		{"generic 404", &requestError{StatusCode: http.StatusNotFound, Body: "404 page not found"}, false},
		{"unauthorized", &requestError{StatusCode: http.StatusUnauthorized}, false},
		{"timeout", &requestError{StatusCode: http.StatusRequestTimeout}, false},
		{"rate limit", &requestError{StatusCode: http.StatusTooManyRequests}, false},
		{"server error", &requestError{StatusCode: http.StatusInternalServerError}, false},
		{"network", &requestError{Err: errors.New("connection refused")}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, permanent := permanentRejection(tc.err)
			if permanent != tc.permanent {
				t.Fatalf("permanent = %v, want %v", permanent, tc.permanent)
			}
			if permanent && status == 0 {
				t.Fatal("permanent rejection without status code")
			}
		})
	}
}
