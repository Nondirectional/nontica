package daemonws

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
	"net/url"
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

// newTestHub starts a hub behind an httptest server. The test handler builds the
// same identity DaemonWebSocket builds after authorization.
func newTestHub(t *testing.T) (*Hub, *httptest.Server) {
	t.Helper()
	hub := NewHub(discardLogger())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{
			DaemonID:   "daemon-1",
			RuntimeIDs: strings.Split(r.URL.Query().Get("runtime_ids"), ","),
		})
	}))
	t.Cleanup(func() {
		hub.Close()
		srv.Close()
	})
	return hub, srv
}

func dial(t *testing.T, srv *httptest.Server, runtimeIDs string) *websocket.Conn {
	t.Helper()
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws?runtime_ids=" + url.QueryEscape(runtimeIDs)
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

// readFrame reads one data frame. Control frames (pings) are consumed by the
// gorilla reader itself and never surface here.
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

func decodeTaskAvailable(t *testing.T, msg protocol.Message) protocol.TaskAvailablePayload {
	t.Helper()
	if msg.Type != protocol.EventTaskAvailable {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventTaskAvailable)
	}
	var payload protocol.TaskAvailablePayload
	if err := json.Unmarshal(msg.Payload, &payload); err != nil {
		t.Fatalf("unmarshal task_available payload: %v", err)
	}
	return payload
}

func TestNotifyTaskAvailableRoutesByRuntime(t *testing.T) {
	hub, srv := newTestHub(t)

	// client1 watches a+b, client2 watches b+c.
	c1 := dial(t, srv, "a,b")
	c2 := dial(t, srv, "b,c")
	waitForClientCount(t, hub, 2)

	hub.NotifyTaskAvailable("a", "t1")
	if got := decodeTaskAvailable(t, readFrame(t, c1)); got.RuntimeID != "a" || got.TaskID != "t1" {
		t.Fatalf("client1 t1 payload = %+v", got)
	}

	// A frame for "b" reaches both. Reading client2's first frame here also
	// proves t1 was never delivered to it.
	hub.NotifyTaskAvailable("b", "t2")
	if got := decodeTaskAvailable(t, readFrame(t, c1)); got.RuntimeID != "b" || got.TaskID != "t2" {
		t.Fatalf("client1 t2 payload = %+v", got)
	}
	if got := decodeTaskAvailable(t, readFrame(t, c2)); got.RuntimeID != "b" || got.TaskID != "t2" {
		t.Fatalf("client2 t2 payload = %+v (t1 leaked to the wrong runtime?)", got)
	}

	// An empty runtime ID broadcasts to every connected daemon.
	hub.NotifyTaskAvailable("", "t3")
	if got := decodeTaskAvailable(t, readFrame(t, c1)); got.RuntimeID != "" || got.TaskID != "t3" {
		t.Fatalf("client1 broadcast payload = %+v", got)
	}
	if got := decodeTaskAvailable(t, readFrame(t, c2)); got.RuntimeID != "" || got.TaskID != "t3" {
		t.Fatalf("client2 broadcast payload = %+v", got)
	}
}

func TestHeartbeatAck(t *testing.T) {
	hub, srv := newTestHub(t)

	var calls atomic.Int32
	hub.SetHeartbeatHandler(func(_ context.Context, _ ClientIdentity, runtimeID string) (*protocol.DaemonHeartbeatAckPayload, error) {
		calls.Add(1)
		return &protocol.DaemonHeartbeatAckPayload{
			RuntimeID:          runtimeID,
			Status:             "ok",
			ServerCapabilities: []string{protocol.ServerCapabilityRPCV1},
		}, nil
	})

	conn := dial(t, srv, "a,b")
	waitForClientCount(t, hub, 1)

	writeFrame := func(runtimeID string) {
		t.Helper()
		raw, err := json.Marshal(protocol.Message{
			Type:    protocol.EventHeartbeat,
			Payload: json.RawMessage(fmt.Sprintf(`{"runtime_id":%q}`, runtimeID)),
		})
		if err != nil {
			t.Fatalf("marshal heartbeat: %v", err)
		}
		if err := conn.WriteMessage(websocket.TextMessage, raw); err != nil {
			t.Fatalf("write heartbeat: %v", err)
		}
	}

	writeFrame("a")
	msg := readFrame(t, conn)
	if msg.Type != protocol.EventHeartbeatAck {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventHeartbeatAck)
	}
	var ack protocol.DaemonHeartbeatAckPayload
	if err := json.Unmarshal(msg.Payload, &ack); err != nil {
		t.Fatalf("unmarshal ack: %v", err)
	}
	if ack.RuntimeID != "a" || ack.Status != "ok" {
		t.Fatalf("ack = %+v", ack)
	}
	if len(ack.ServerCapabilities) != 1 || ack.ServerCapabilities[0] != protocol.ServerCapabilityRPCV1 {
		t.Fatalf("server capabilities = %v", ack.ServerCapabilities)
	}

	// A runtime outside the connection's authorized set is dropped without a
	// reply. The following valid heartbeat proves the read pump saw the frame
	// and still only invoked the handler twice (a + b, never "zzz").
	writeFrame("zzz")
	writeFrame("b")
	msg = readFrame(t, conn)
	if msg.Type != protocol.EventHeartbeatAck {
		t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventHeartbeatAck)
	}
	if err := json.Unmarshal(msg.Payload, &ack); err != nil {
		t.Fatalf("unmarshal ack: %v", err)
	}
	if ack.RuntimeID != "b" {
		t.Fatalf("ack runtime_id = %q, want b", ack.RuntimeID)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("heartbeat handler calls = %d, want 2", got)
	}
}

func TestSlowClientEvicted(t *testing.T) {
	hub := NewHub(discardLogger())
	mux := http.NewServeMux()
	mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, ClientIdentity{DaemonID: "daemon-slow", RuntimeIDs: []string{"slow"}})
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
	// NetDial hands the dialer the pipe end instead of opening a socket, so the
	// handshake still goes through the regular websocket client code.
	dialer := websocket.Dialer{
		NetDial: func(string, string) (net.Conn, error) { return clientConn, nil },
	}
	conn, _, err := dialer.Dial("ws://pipe/ws", nil)
	if err != nil {
		t.Fatalf("dial over pipe: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	waitForClientCount(t, hub, 1)

	// The client never reads again, so the first data write blocks on the
	// unbuffered pipe. The 16-frame send buffer fills and the next frame evicts
	// the connection.
	for i := 0; i < 20; i++ {
		hub.NotifyTaskAvailable("slow", fmt.Sprintf("t%d", i))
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
// daemon that stops reading blocks writePump on the very first frame.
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

// TestNotifyRequestCommandsRoutesAndBroadcasts pins the daemon-side routing of
// 12-13-composer-slash-commands: a refresh aimed at one runtime reaches only the
// daemon watching it, while an empty runtime id (agent unbound / runtime
// offline) reaches every connected daemon so any of them can answer.
func TestNotifyRequestCommandsRoutesAndBroadcasts(t *testing.T) {
	hub, srv := newTestHub(t)

	c1 := dial(t, srv, "a")
	c2 := dial(t, srv, "b")
	waitForClientCount(t, hub, 2)

	decodeRequest := func(msg protocol.Message) protocol.DaemonRequestCommandsPayload {
		t.Helper()
		if msg.Type != protocol.EventDaemonRequestCommands {
			t.Fatalf("frame type = %q, want %q", msg.Type, protocol.EventDaemonRequestCommands)
		}
		var payload protocol.DaemonRequestCommandsPayload
		if err := json.Unmarshal(msg.Payload, &payload); err != nil {
			t.Fatalf("unmarshal request payload: %v", err)
		}
		return payload
	}

	hub.NotifyRequestCommands("a", protocol.DaemonRequestCommandsPayload{
		RequestID: "r1",
		RuntimeID: "a",
		AgentID:   "agent-1",
		Cwd:       "/repo",
		Agent:     protocol.CommandAgentSnapshot{Skills: []string{"/skills/a"}},
	})
	if got := decodeRequest(readFrame(t, c1)); got.RequestID != "r1" || got.AgentID != "agent-1" || got.Cwd != "/repo" {
		t.Fatalf("client1 payload = %+v", got)
	}

	// Empty runtime id = broadcast; reading both frames also proves r1 never
	// reached client2.
	hub.NotifyRequestCommands("", protocol.DaemonRequestCommandsPayload{RequestID: "r2", AgentID: "agent-2"})
	if got := decodeRequest(readFrame(t, c1)); got.RequestID != "r2" {
		t.Fatalf("client1 broadcast payload = %+v", got)
	}
	if got := decodeRequest(readFrame(t, c2)); got.RequestID != "r2" {
		t.Fatalf("client2 broadcast payload = %+v (r1 leaked to the wrong runtime?)", got)
	}
}
