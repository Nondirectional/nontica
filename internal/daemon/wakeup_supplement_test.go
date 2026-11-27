package daemon

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

func newWakeupTestDaemon(t *testing.T, serverURL string) *Daemon {
	t.Helper()
	cfg := Config{
		ServerURL:          serverURL,
		DaemonToken:        "t",
		WorkspacesRoot:     t.TempDir(),
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		CancelPollInterval: time.Hour,
		PiExecutable:       "/nonexistent/pi",
		DeviceName:         "test",
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(cfg, logger, refusingBackend{})
	d.client = NewClient(cfg, "d1", &http.Client{})
	d.reports = newTerminalReportStore(cfg, "d1", logger)
	return d
}

func supplementFrame(taskID string) protocol.Message {
	payload, _ := json.Marshal(protocol.TaskSupplementAvailablePayload{TaskID: taskID})
	return protocol.Message{Type: protocol.EventTaskSupplementAvailable, Payload: payload}
}

func wsConn(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// The wakeup reader must route daemon:task_supplement_available to the
// supplement signal of exactly one task, and fall back to waking every task
// when the server could not supply a task id.
func TestReadTaskWakeupMessagesSupplement(t *testing.T) {
	// One real websocket pair so readTaskWakeupMessages runs on a genuine conn.
	serverSide := make(chan *websocket.Conn, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverSide <- conn
	}))
	defer srv.Close()

	d := newWakeupTestDaemon(t, srv.URL)
	wakeups := make(chan taskWakeup, 1)
	done := make(chan error, 1)
	go func() {
		done <- d.readTaskWakeupMessages(wsConn(t, "ws"+strings.TrimPrefix(srv.URL, "http")), wakeups)
	}()
	srvConn := <-serverSide

	wakeA, _ := d.supplementSignal.subscribe("task-a")
	wakeB, unsubB := d.supplementSignal.subscribe("task-b")
	defer unsubB()

	if err := srvConn.WriteJSON(supplementFrame("task-a")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wakeA:
	case <-time.After(2 * time.Second):
		t.Fatal("task-a was not woken by its supplement hint")
	}
	// task-b must stay asleep: the hint was routed.
	select {
	case <-wakeB:
		t.Fatal("task-b must not be woken by a hint for task-a")
	default:
	}

	// Unroutable hint (no task id) → broadcast.
	if err := srvConn.WriteJSON(supplementFrame("")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-wakeB:
	case <-time.After(2 * time.Second):
		t.Fatal("task-b was not woken by the broadcast fallback")
	}

	_ = srvConn.Close()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("reader returned nil error after the socket closed")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reader did not return after the socket closed")
	}
}

// supplementLoop must poll within a few ms of a routed hint instead of
// waiting for the fallback ticker (30s).
func TestSupplementLoopWakesOnSignal(t *testing.T) {
	var claims atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/supplements/claim") {
			claims.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"supplements":[]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	d := newWakeupTestDaemon(t, srv.URL)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.supplementLoop(ctx, "task-x", &agent.Session{}, slog.New(slog.NewTextHandler(io.Discard, nil)))

	// Initial poll.
	waitFor(t, func() bool { return claims.Load() >= 1 })

	d.supplementSignal.Trigger("task-x")
	waitFor(t, func() bool { return claims.Load() >= 2 })
	time.Sleep(50 * time.Millisecond)
	if got := claims.Load(); got != 2 {
		t.Fatalf("claims = %d, want exactly 2 (one initial + one per hint)", got)
	}

	// A hint for another task must not poll.
	d.supplementSignal.Trigger("task-unknown")
	time.Sleep(50 * time.Millisecond)
	if got := claims.Load(); got != 2 {
		t.Fatalf("claims = %d after unrelated hint, want 2", got)
	}

	cancel()
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met within 2s")
}
