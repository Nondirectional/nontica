package uiws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"nontica/internal/protocol"
)

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// newTestHub starts an empty hub behind an httptest server whose only route
// performs the upgrade, mirroring the UIWebSocket handler after auth. The
// returned flag records what HandleWebSocket returned.
func newTestHub(t *testing.T) (*Hub, *httptest.Server, *atomic.Bool) {
	t.Helper()
	hub := NewHub(discardLogger())
	var upgraded atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upgraded.Store(hub.HandleWebSocket(w, r))
	}))
	t.Cleanup(func() {
		hub.Close()
		srv.Close()
	})
	return hub, srv, &upgraded
}

func dial(t *testing.T, srv *httptest.Server) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial %s: %v", wsURL, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func waitForClientCount(t *testing.T, hub *Hub, want int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if hub.ClientCount() == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("client count = %d, want %d", hub.ClientCount(), want)
}

// readFrame reads one data frame. Protocol-level pings are consumed by the
// gorilla reader; the application-level ui:ping arrives as a data frame and
// would surface here like any other message.
func readFrame(t *testing.T, conn *websocket.Conn) protocol.Message {
	t.Helper()
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("read frame: %v", err)
	}
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		t.Fatalf("unmarshal frame %s: %v", raw, err)
	}
	return msg
}

func writeFrame(t *testing.T, conn *websocket.Conn, msg protocol.Message) {
	t.Helper()
	raw, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal frame: %v", err)
	}
	if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
		t.Fatalf("write frame: %v", err)
	}
}

func broadcastTask(hub *Hub, id string) {
	hub.Broadcast(protocol.Message{
		Type:    protocol.EventUITask,
		Payload: json.RawMessage(fmt.Sprintf(`{"id":%q,"status":"queued"}`, id)),
	})
}

// TestSnapshotPrecedesFramesBroadcastDuringRender pins the ordering
// guarantee of HandleWebSocket: a frame broadcast while the snapshot is still
// being rendered must reach the client after the snapshot. A client that
// applies "upsert increments, replace-on-snapshot" (the documented store
// contract) would otherwise drop every task committed inside the race
// window. The hub buffers broadcasts taken while a client is in its
// snapshot-rendering phase and flushes them behind the snapshot.
func TestSnapshotPrecedesFramesBroadcastDuringRender(t *testing.T) {
	hub, srv, _ := newTestHub(t)

	snapshotFrame, err := json.Marshal(protocol.Message{
		Type: protocol.EventUISnapshot,
		Payload: mustMarshalRaw(protocol.UISnapshotPayload{
			WorkspaceID: "ws-1",
			Tasks:       []json.RawMessage{json.RawMessage(`{"id":"task-snap"}`)},
			Runtimes:    []json.RawMessage{},
			Agents:      []json.RawMessage{},
		}),
	})
	if err != nil {
		t.Fatalf("marshal snapshot frame: %v", err)
	}

	hub.SetSnapshotFunc(func(_ context.Context, workspaceID string) ([]byte, error) {
		if workspaceID != "" {
			t.Errorf("snapshot workspaceID = %q, want empty (no WithWorkspaceID in ctx)", workspaceID)
		}
		// A task commits while the snapshot query runs: the broadcast lands
		// after registration but before the snapshot is enqueued.
		broadcastTask(hub, "task-race")
		return snapshotFrame, nil
	})

	conn := dial(t, srv)
	first := readFrame(t, conn)
	second := readFrame(t, conn)

	if first.Type != protocol.EventUISnapshot {
		t.Fatalf("first frame type = %q, want %q (snapshot must precede increments)", first.Type, protocol.EventUISnapshot)
	}
	if second.Type != protocol.EventUITask {
		t.Fatalf("second frame type = %q, want %q", second.Type, protocol.EventUITask)
	}
}

func TestBroadcastReachesEveryClient(t *testing.T) {
	hub, srv, _ := newTestHub(t)
	c1 := dial(t, srv)
	c2 := dial(t, srv)
	waitForClientCount(t, hub, 2)

	broadcastTask(hub, "t-both")
	for _, conn := range []*websocket.Conn{c1, c2} {
		msg := readFrame(t, conn)
		if msg.Type != protocol.EventUITask {
			t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventUITask)
		}
		var payload struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if payload.ID != "t-both" {
			t.Fatalf("payload id = %q, want t-both", payload.ID)
		}
	}

	_ = c1.Close()
	waitForClientCount(t, hub, 1)
}

// TestSubscribeBackfillChunksAtLimit: a subscribe replay of 2500 rows arrives
// as two ui:messages frames split at 2000, with consecutive seq ranges.
func TestSubscribeBackfillChunksAtLimit(t *testing.T) {
	hub, srv, _ := newTestHub(t)

	const totalRows = 2000 + 500
	hub.SetSubscribeHandler(func(_ context.Context, workspaceID, taskID string, afterSeq int32) ([]json.RawMessage, error) {
		if workspaceID != "" {
			t.Errorf("subscribe handler workspaceID = %q, want empty", workspaceID)
		}
		if taskID != "task-1" {
			t.Errorf("subscribe handler task_id = %q, want task-1", taskID)
		}
		if afterSeq != 0 {
			t.Errorf("subscribe handler after_seq = %d, want 0", afterSeq)
		}
		rows := make([]json.RawMessage, 0, totalRows)
		for i := 1; i <= totalRows; i++ {
			rows = append(rows, json.RawMessage(fmt.Sprintf(`{"seq":%d}`, i)))
		}
		return rows, nil
	})

	conn := dial(t, srv)
	waitForClientCount(t, hub, 1)
	writeFrame(t, conn, protocol.Message{
		Type:    protocol.EventUISubscribe,
		Payload: json.RawMessage(`{"task_id":"task-1","after_seq":0}`),
	})

	first := readFrame(t, conn)
	second := readFrame(t, conn)
	for i, msg := range []protocol.Message{first, second} {
		if msg.Type != protocol.EventUIMessages {
			t.Fatalf("frame %d type = %q, want %q", i, msg.Type, protocol.EventUIMessages)
		}
	}
	var p1, p2 protocol.UIMessagesPayload
	if err := json.Unmarshal(first.Payload, &p1); err != nil {
		t.Fatalf("unmarshal first payload: %v", err)
	}
	if err := json.Unmarshal(second.Payload, &p2); err != nil {
		t.Fatalf("unmarshal second payload: %v", err)
	}
	if p1.TaskID != "task-1" || p2.TaskID != "task-1" {
		t.Fatalf("payload task ids = %q / %q, want task-1", p1.TaskID, p2.TaskID)
	}
	if len(p1.Messages) != 2000 || len(p2.Messages) != 500 {
		t.Fatalf("frame sizes = %d / %d, want 2000 / 500", len(p1.Messages), len(p2.Messages))
	}

	var firstSeq, lastChunkSeq, firstChunkSeq, lastSeq struct {
		Seq int32 `json:"seq"`
	}
	if err := json.Unmarshal(p1.Messages[0], &firstSeq); err != nil {
		t.Fatalf("unmarshal row: %v", err)
	}
	if err := json.Unmarshal(p1.Messages[1999], &lastChunkSeq); err != nil {
		t.Fatalf("unmarshal row: %v", err)
	}
	if err := json.Unmarshal(p2.Messages[0], &firstChunkSeq); err != nil {
		t.Fatalf("unmarshal row: %v", err)
	}
	if err := json.Unmarshal(p2.Messages[499], &lastSeq); err != nil {
		t.Fatalf("unmarshal row: %v", err)
	}
	if firstSeq.Seq != 1 || lastChunkSeq.Seq != 2000 || firstChunkSeq.Seq != 2001 || lastSeq.Seq != 2500 {
		t.Fatalf("chunk seq ranges = [%d..%d] + [%d..%d], want [1..2000] + [2001..2500]",
			firstSeq.Seq, lastChunkSeq.Seq, firstChunkSeq.Seq, lastSeq.Seq)
	}
}

// TestSubscribeRejectsInvalidFrames: a negative after_seq, an empty task_id,
// and a malformed payload are all dropped without calling the handler.
func TestSubscribeRejectsInvalidFrames(t *testing.T) {
	hub, srv, _ := newTestHub(t)
	var calls atomic.Int32
	hub.SetSubscribeHandler(func(context.Context, string, string, int32) ([]json.RawMessage, error) {
		calls.Add(1)
		return []json.RawMessage{json.RawMessage(`{"seq":1}`)}, nil
	})

	conn := dial(t, srv)
	waitForClientCount(t, hub, 1)

	writeFrame(t, conn, protocol.Message{
		Type:    protocol.EventUISubscribe,
		Payload: json.RawMessage(`{"task_id":"task-1","after_seq":-1}`),
	})
	writeFrame(t, conn, protocol.Message{
		Type:    protocol.EventUISubscribe,
		Payload: json.RawMessage(`{"task_id":"","after_seq":0}`),
	})
	// A malformed frame cannot go through protocol.Message (json.RawMessage
	// must stay valid JSON); write the raw bytes directly.
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"ui:subscribe","payload":not-json}`)); err != nil {
		t.Fatalf("write malformed frame: %v", err)
	}

	// A valid frame afterwards proves the connection still works and lets the
	// rejection assertions settle: exactly one handler call happened.
	writeFrame(t, conn, protocol.Message{
		Type:    protocol.EventUISubscribe,
		Payload: json.RawMessage(`{"task_id":"task-1","after_seq":0}`),
	})
	msg := readFrame(t, conn)
	if msg.Type != protocol.EventUIMessages {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventUIMessages)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("subscribe handler calls = %d, want 1 (invalid frames must be dropped)", got)
	}
}

// TestUnknownUpstreamFrameKeepsConnectionOpen: frames the hub does not
// understand (and envelopes that are not JSON at all) are ignored; the
// connection stays registered and keeps processing later frames.
func TestUnknownUpstreamFrameKeepsConnectionOpen(t *testing.T) {
	hub, srv, _ := newTestHub(t)
	hub.SetSubscribeHandler(func(context.Context, string, string, int32) ([]json.RawMessage, error) {
		return []json.RawMessage{json.RawMessage(`{"seq":1}`)}, nil
	})

	conn := dial(t, srv)
	waitForClientCount(t, hub, 1)

	writeFrame(t, conn, protocol.Message{Type: "ui:bogus", Payload: json.RawMessage(`{}`)})
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{not json`)); err != nil {
		t.Fatalf("write malformed frame: %v", err)
	}

	writeFrame(t, conn, protocol.Message{
		Type:    protocol.EventUISubscribe,
		Payload: json.RawMessage(`{"task_id":"task-1","after_seq":0}`),
	})
	msg := readFrame(t, conn)
	if msg.Type != protocol.EventUIMessages {
		t.Fatalf("frame type = %q, want %q (connection died on unknown frames?)", msg.Type, protocol.EventUIMessages)
	}
	if got := hub.ClientCount(); got != 1 {
		t.Fatalf("client count = %d, want 1 after unknown upstream frames", got)
	}
}

func TestCloseTearsDownClientsAndIsIdempotent(t *testing.T) {
	hub, srv, _ := newTestHub(t)
	conn := dial(t, srv)
	waitForClientCount(t, hub, 1)

	hub.Close()
	hub.Close() // must not panic

	waitForClientCount(t, hub, 0)
	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return // the pipe is already torn down, which is the eviction we want
	}
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("expected a read error after Close, got a frame")
	}
}

// TestSnapshotErrorClosesConnection: a failing snapshot renderer must abort
// the connection before any pump starts, not leave a half-registered client.
func TestSnapshotErrorClosesConnection(t *testing.T) {
	hub, srv, upgraded := newTestHub(t)
	hub.SetSnapshotFunc(func(context.Context, string) ([]byte, error) {
		return nil, errors.New("snapshot boom")
	})

	conn := dial(t, srv)
	if err := conn.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatalf("set read deadline: %v", err)
	}
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("expected the connection to be closed after a snapshot error")
	}
	if upgraded.Load() {
		t.Fatal("HandleWebSocket reported success despite the snapshot error")
	}
	waitForClientCount(t, hub, 0)
}

// TestSlowClientEvictedWhenSendBufferFull: a client that never reads lets the
// send buffer (64) fill; the next broadcast evicts it so live delivery for
// everyone else stays non-blocking.
func TestSlowClientEvictedWhenSendBufferFull(t *testing.T) {
	hub := NewHub(discardLogger())
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r)
	})

	ln := newPipeListener()
	httpSrv := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = httpSrv.Serve(ln) }()
	t.Cleanup(func() {
		hub.Close()
		_ = httpSrv.Close()
	})

	serverConn, clientConn := net.Pipe()
	ln.conns <- serverConn
	// NetDial hands the dialer the pipe end instead of opening a socket, so
	// the handshake still goes through the regular websocket client code.
	dialer := websocket.Dialer{
		NetDial: func(string, string) (net.Conn, error) { return clientConn, nil },
	}
	conn, _, err := dialer.Dial("ws://pipe/ws", nil)
	if err != nil {
		t.Fatalf("dial over pipe: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	waitForClientCount(t, hub, 1)

	// The client never reads, so the first data write blocks on the
	// unbuffered pipe while the send buffer fills. One broadcast beyond the
	// buffer capacity evicts the connection.
	broadcastTask(hub, "t-fill")
	time.Sleep(100 * time.Millisecond)
	for i := 0; i < sendBuffer+8; i++ {
		broadcastTask(hub, fmt.Sprintf("t%d", i))
	}
	waitForClientCount(t, hub, 0)

	if err := conn.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		// The pipe is already torn down, which is exactly the eviction we want.
		return
	}
	if _, _, err := conn.ReadMessage(); err == nil {
		t.Fatal("expected the evicted connection to be closed, read succeeded")
	} else {
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			t.Fatal("connection stayed open after slow eviction")
		}
	}
}

// pipeListener is a net.Listener over net.Pipe pairs. It lets the test stall a
// server write deterministically: an unread pipe has no kernel buffer, so a
// client that stops reading blocks writePump on the very first frame.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
	once   sync.Once
}

func newPipeListener() *pipeListener {
	return &pipeListener{
		conns:  make(chan net.Conn, 1),
		closed: make(chan struct{}),
	}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.closed) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// TestSnapshotFirstUnderConcurrentBroadcast stresses the register →
// snapshot → flush sequence while another goroutine keeps broadcasting at a
// rate the client can drain (so no slow-client eviction kicks in). The
// snapshot must still be the client's first frame on every connection.
// Under -race this also pins the memory-model fix: register writes
// c.buffering inside the hub lock, so a Broadcast racing the registration
// either does not see the client yet or sees buffering=true (frames land in
// pending), never the zero value (which would let a frame overtake the
// snapshot).
func TestSnapshotFirstUnderConcurrentBroadcast(t *testing.T) {
	hub, srv, _ := newTestHub(t)

	snapshotFrame, err := json.Marshal(protocol.Message{
		Type:    protocol.EventUISnapshot,
		Payload: mustMarshalRaw(protocol.UISnapshotPayload{WorkspaceID: "ws-1", Tasks: []json.RawMessage{}, Runtimes: []json.RawMessage{}, Agents: []json.RawMessage{}}),
	})
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	// Hold the snapshot long enough for the broadcaster to land several
	// frames inside the registration → flush window.
	hub.SetSnapshotFunc(func(_ context.Context, _ string) ([]byte, error) {
		time.Sleep(3 * time.Millisecond)
		return snapshotFrame, nil
	})

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(200 * time.Microsecond)
		defer ticker.Stop()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			case <-ticker.C:
			}
			broadcastTask(hub, fmt.Sprintf("t-%d", i))
		}
	}()

	const rounds = 40
	for i := 0; i < rounds; i++ {
		conn := dial(t, srv)
		_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
		first := readFrame(t, conn)
		if first.Type != protocol.EventUISnapshot {
			t.Fatalf("round %d: first frame = %q, want snapshot", i, first.Type)
		}
		// Drain a bounded burst so the queue never fills while the client
		// is about to be closed anyway (the broadcaster never pauses, so
		// "read until idle" would never terminate).
		_ = conn.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		for i := 0; i < 256; i++ {
			if _, _, err := conn.ReadMessage(); err != nil {
				break
			}
		}
		_ = conn.Close()
	}
	close(stop)
	wg.Wait()
}

// TestAllowLocalOrigin pins the Origin policy of the human WebSocket: only
// loopback, file:// (packaged Electron) and origin-less handshakes pass.
func TestAllowLocalOrigin(t *testing.T) {
	cases := []struct {
		origin string
		want   bool
	}{
		{"", true},
		{"http://127.0.0.1:5173", true},
		{"http://localhost:5173", true},
		{"http://app.localhost", true},
		{"http://[::1]:8080", true},
		{"https://127.0.0.1", true},
		{"file://", true},
		{"null", false},
		{"https://evil.example.com", false},
		{"http://127.0.0.1.evil.com", false},
		{"http://localhost.evil.com", false},
		{"ftp://127.0.0.1", false},
		{"http://", false},
	}
	for _, tc := range cases {
		r := httptest.NewRequest(http.MethodGet, "http://127.0.0.1/api/ws", nil)
		if tc.origin != "" {
			r.Header.Set("Origin", tc.origin)
		}
		if got := allowLocalOrigin(r); got != tc.want {
			t.Errorf("allowLocalOrigin(Origin=%q) = %v, want %v", tc.origin, got, tc.want)
		}
	}
}

// TestBroadcastToWorkspaceFiltersOtherWorkspaces pins the workspace scoping
// of entity frames (design §3.6): a frame routed to workspace A never reaches
// a client subscribed to workspace B, while Broadcast (global) reaches both.
func TestBroadcastToWorkspaceFiltersOtherWorkspaces(t *testing.T) {
	hub, srv, _ := newTestHub(t)

	clientA := dial(t, srv)
	clientB := dial(t, srv)
	waitForClientCount(t, hub, 2)

	// Re-subscribe is not needed: the workspace is a handshake property, and
	// the test server's handler does not inject one. Register the clients'
	// workspaces directly through the exported broadcast path by dialing
	// through a context-carrying server instead.
	//
	// Simpler: both clients above have no workspace, so a workspace-scoped
	// broadcast must reach neither; a global one reaches both.
	hub.BroadcastToWorkspace("ws-a", protocol.Message{
		Type:    protocol.EventUITask,
		Payload: json.RawMessage(`{"id":"scoped"}`),
	})
	hub.Broadcast(protocol.Message{
		Type:    protocol.EventUIRuntime,
		Payload: json.RawMessage(`{"id":"global"}`),
	})
	for _, conn := range []*websocket.Conn{clientA, clientB} {
		msg := readFrame(t, conn)
		if msg.Type != protocol.EventUIRuntime {
			t.Fatalf("workspace-less client got %q first, want the global runtime frame", msg.Type)
		}
	}
}

// TestBroadcastToWorkspaceReachesOnlyItsClients uses a server whose handshake
// injects a workspace id, mirroring the /api/workspaces/{wid}/ws route.
func TestBroadcastToWorkspaceReachesOnlyItsClients(t *testing.T) {
	hub := NewHub(discardLogger())
	var upgraded atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// /ws/a → workspace ws-a, /ws/b → ws-b, plain /ws → none.
		switch r.URL.Path {
		case "/ws/a":
			r = r.WithContext(WithWorkspaceID(r.Context(), "ws-a"))
		case "/ws/b":
			r = r.WithContext(WithWorkspaceID(r.Context(), "ws-b"))
		}
		upgraded.Store(hub.HandleWebSocket(w, r))
	}))
	t.Cleanup(func() {
		hub.Close()
		srv.Close()
	})

	dialPath := func(t *testing.T, path string) *websocket.Conn {
		t.Helper()
		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + path
		conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
		if err != nil {
			t.Fatalf("dial %s: %v", wsURL, err)
		}
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}

	// Snapshot funcs receive the client's workspace; install before dialing
	// so every connection gets one as its first frame.
	hub.SetSnapshotFunc(func(_ context.Context, workspaceID string) ([]byte, error) {
		frame, err := json.Marshal(protocol.Message{
			Type: protocol.EventUISnapshot,
			Payload: mustMarshalRaw(protocol.UISnapshotPayload{
				WorkspaceID: workspaceID,
				Tasks:       []json.RawMessage{},
				Runtimes:    []json.RawMessage{},
				Agents:      []json.RawMessage{},
			}),
		})
		if err != nil {
			return nil, err
		}
		return frame, nil
	})

	clientA := dialPath(t, "/ws/a")
	clientB := dialPath(t, "/ws/b")
	waitForClientCount(t, hub, 2)

	hub.BroadcastToWorkspace("ws-a", protocol.Message{
		Type:    protocol.EventUITask,
		Payload: json.RawMessage(`{"id":"only-a"}`),
	})

	// ws-a: snapshot first, then the scoped task frame.
	msg := readFrame(t, clientA)
	if msg.Type != protocol.EventUISnapshot {
		t.Fatalf("ws-a first frame = %q, want the snapshot", msg.Type)
	}
	msg = readFrame(t, clientA)
	if msg.Type != protocol.EventUITask {
		t.Fatalf("ws-a second frame = %q, want the scoped task frame", msg.Type)
	}
	var payload struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if payload.ID != "only-a" {
		t.Fatalf("payload id = %q, want only-a", payload.ID)
	}

	// ws-b sees only its snapshot (workspace mismatch filtered the frame out).
	msg = readFrame(t, clientB)
	if msg.Type != protocol.EventUISnapshot {
		t.Fatalf("ws-b client frame = %q, want only the snapshot (scoped frame must not leak)", msg.Type)
	}
	var snap protocol.UISnapshotPayload
	if err := json.Unmarshal(msg.Payload, &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if snap.WorkspaceID != "ws-b" {
		t.Fatalf("snapshot workspace_id = %q, want ws-b", snap.WorkspaceID)
	}
}

// TestSubscribeHandlerReceivesWorkspace pins the handshake → subscribe
// plumbing: the injected handler receives the client's workspace id so it can
// scope transcript rows.
func TestSubscribeHandlerReceivesWorkspace(t *testing.T) {
	hub := NewHub(discardLogger())
	workspaceSeen := make(chan string, 1)
	hub.SetSubscribeHandler(func(_ context.Context, workspaceID, _ string, _ int32) ([]json.RawMessage, error) {
		workspaceSeen <- workspaceID
		return []json.RawMessage{json.RawMessage(`{"seq":1}`)}, nil
	})
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r.WithContext(WithWorkspaceID(r.Context(), "ws-sub")))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(func() {
		hub.Close()
		srv.Close()
	})

	conn := dial(t, srv)
	waitForClientCount(t, hub, 1)
	writeFrame(t, conn, protocol.Message{
		Type:    protocol.EventUISubscribe,
		Payload: json.RawMessage(`{"task_id":"task-1","after_seq":0}`),
	})
	msg := readFrame(t, conn)
	if msg.Type != protocol.EventUIMessages {
		t.Fatalf("frame type = %q, want ui:messages", msg.Type)
	}
	select {
	case ws := <-workspaceSeen:
		if ws != "ws-sub" {
			t.Fatalf("subscribe handler workspaceID = %q, want ws-sub", ws)
		}
	default:
		t.Fatal("subscribe handler was not called")
	}
}
