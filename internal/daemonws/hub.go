// Package daemonws implements the server side of the daemon wake-up channel.
//
// The WebSocket is a best-effort hint channel: it carries wake-ups so a daemon
// claims work immediately instead of waiting for its poll tick. Task bodies,
// claims, and results always travel over HTTP, so losing a frame only costs
// latency. Cancel and steering hints likewise remain visible through the HTTP
// heartbeat ack and the task status endpoint.
//
// Derived from Multica (https://github.com/multica-ai/multica),
// internal/daemonws/hub.go.
package daemonws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"nontica/internal/protocol"
)

const (
	// writeWait bounds every single write, including pings, so a wedged peer
	// cannot pin a write pump forever.
	writeWait = 10 * time.Second
	// pongWait is the read-idle budget. A daemon that stops answering pings is
	// reaped and reconnects with its own backoff.
	pongWait = 60 * time.Second
	// pingPeriod keeps a ping in flight well inside pongWait.
	pingPeriod = (pongWait * 9) / 10

	// sendBuffer bounds the per-connection outbound queue. A daemon that cannot
	// drain this many frames is broken or gone; evicting it is cheaper than
	// buffering wake-ups it will never read.
	sendBuffer = 16

	// maxFrameBytes bounds an inbound frame. Heartbeats are tiny; the limit only
	// guards against abuse.
	maxFrameBytes = 64 << 10
)

// ClientIdentity captures the already-authenticated daemon connection scope.
// Authorization happens before the upgrade; the hub never queries the database.
type ClientIdentity struct {
	DaemonID      string
	RuntimeIDs    []string
	ClientVersion string
	Capabilities  string
}

// HeartbeatHandler answers an inbound daemon:heartbeat frame. It is injected by
// the HTTP handler layer so the hub stays free of database dependencies. A nil
// ack means "no reply" (the daemon's HTTP heartbeat remains the fallback).
type HeartbeatHandler func(ctx context.Context, identity ClientIdentity, runtimeID string) (ack *protocol.DaemonHeartbeatAckPayload, err error)

// Hub keeps daemon WebSocket connections indexed by runtime ID.
type Hub struct {
	upgrader websocket.Upgrader

	mu        sync.RWMutex
	clients   map[*client]struct{}
	byRuntime map[string]map[*client]struct{}

	hbMu sync.RWMutex
	hb   HeartbeatHandler

	logger *slog.Logger
}

// NewHub builds an empty hub. A nil logger falls back to slog.Default.
func NewHub(logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		upgrader: websocket.Upgrader{
			// Daemon clients authenticate with an Authorization header before
			// the upgrade; browsers cannot set that header through the native
			// WebSocket API and DaemonAuth accepts no cookies, so cookie-based
			// cross-site WebSocket hijacking does not apply.
			CheckOrigin: func(*http.Request) bool { return true },
		},
		clients:   make(map[*client]struct{}),
		byRuntime: make(map[string]map[*client]struct{}),
		logger:    logger,
	}
}

// SetHeartbeatHandler installs the handler for inbound heartbeat frames.
func (h *Hub) SetHeartbeatHandler(fn HeartbeatHandler) {
	h.hbMu.Lock()
	h.hb = fn
	h.hbMu.Unlock()
}

func (h *Hub) heartbeatHandler() HeartbeatHandler {
	h.hbMu.RLock()
	defer h.hbMu.RUnlock()
	return h.hb
}

// client is one daemon connection.
type client struct {
	hub *Hub

	conn     *websocket.Conn
	send     chan []byte
	identity ClientIdentity

	// runtimes is the connection's heartbeat scope, fixed at connect time. A
	// frame naming any other runtime is dropped.
	runtimes map[string]struct{}

	// done is closed exactly once by unregister. It wakes the write pump and
	// makes late trySend calls harmless without ever closing send.
	done chan struct{}
}

// trySend queues a frame without blocking. A full buffer means the daemon is
// not keeping up; the frame is dropped and the HTTP path remains authoritative.
func (c *client) trySend(frame []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- frame:
		return true
	case <-c.done:
		return false
	default:
		return false
	}
}

func (c *client) allowsRuntime(runtimeID string) bool {
	_, ok := c.runtimes[runtimeID]
	return ok
}

// HandleWebSocket upgrades the request and starts the connection's pumps. The
// caller must have authenticated the daemon and authorized every runtime in
// identity before calling.
func (h *Hub) HandleWebSocket(w http.ResponseWriter, r *http.Request, identity ClientIdentity) {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.logger.Error("daemon websocket upgrade failed", "err", err, "daemon_id", identity.DaemonID)
		return
	}

	runtimes := make(map[string]struct{}, len(identity.RuntimeIDs))
	for _, runtimeID := range identity.RuntimeIDs {
		if runtimeID != "" {
			runtimes[runtimeID] = struct{}{}
		}
	}

	c := &client{
		hub:      h,
		conn:     conn,
		send:     make(chan []byte, sendBuffer),
		identity: identity,
		runtimes: runtimes,
		done:     make(chan struct{}),
	}
	h.register(c)

	go c.writePump()
	go c.readPump()
}

// NotifyTaskAvailable sends a best-effort wake-up to daemons watching
// runtimeID. An empty runtimeID broadcasts to every connected daemon.
func (h *Hub) NotifyTaskAvailable(runtimeID, taskID string) {
	h.notifyEvent(protocol.EventTaskAvailable, runtimeID, protocol.TaskAvailablePayload{
		RuntimeID: runtimeID,
		TaskID:    taskID,
	})
}

// NotifyTaskCancelled tells the daemon running taskID to interrupt it.
func (h *Hub) NotifyTaskCancelled(taskID, runtimeID string) {
	h.notifyEvent(protocol.EventTaskCancelled, runtimeID, protocol.TaskCancelledPayload{
		TaskID: taskID,
	})
}

// NotifyTaskSupplement tells the daemon running taskID that a steering message
// is waiting to be claimed.
func (h *Hub) NotifyTaskSupplement(taskID, runtimeID string) {
	h.notifyEvent(protocol.EventTaskSupplementAvailable, runtimeID, protocol.TaskSupplementAvailablePayload{
		TaskID: taskID,
	})
}

// NotifyRequestCommands asks the daemon watching runtimeID to probe pi for its
// command catalog (12-13-composer-slash-commands). An empty runtimeID
// broadcasts to every connected daemon, which is how a refresh reaches an agent
// whose runtime is unbound or offline. The answer comes back over HTTP, never
// on this socket — the channel stays a hint channel.
func (h *Hub) NotifyRequestCommands(runtimeID string, payload protocol.DaemonRequestCommandsPayload) {
	h.notifyEvent(protocol.EventDaemonRequestCommands, runtimeID, payload)
}

// notifyEvent marshals payload into a daemon:* frame and queues it for the
// clients watching runtimeID (every client when runtimeID is empty).
func (h *Hub) notifyEvent(eventType, runtimeID string, payload any) {
	if h == nil {
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		h.logger.Debug("daemon websocket marshal payload", "err", err, "type", eventType)
		return
	}
	data, err := json.Marshal(protocol.Message{Type: eventType, Payload: raw})
	if err != nil {
		h.logger.Debug("daemon websocket marshal frame", "err", err, "type", eventType)
		return
	}
	h.notifyFrame(runtimeID, data)
}

// notifyFrame queues data for every client watching runtimeID (all clients when
// runtimeID is empty) and evicts any client whose buffer is full. Eviction
// mirrors Multica hub.go: slow clients are unregistered and their connection
// closed, because a daemon that cannot drain wake-ups will also fail to claim.
func (h *Hub) notifyFrame(runtimeID string, data []byte) (delivered int) {
	h.mu.RLock()
	clients := h.clients
	if runtimeID != "" {
		clients = h.byRuntime[runtimeID]
	}
	var slow []*client
	for c := range clients {
		select {
		case c.send <- data:
			delivered++
		default:
			slow = append(slow, c)
		}
	}
	h.mu.RUnlock()

	for _, c := range slow {
		h.unregister(c)
		_ = c.conn.Close()
	}
	if len(slow) > 0 {
		h.logger.Debug("daemon websocket slow clients evicted", "count", len(slow), "runtime_id", runtimeID)
	}
	return delivered
}

// ClientCount reports the number of live connections.
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// Close tears down every connection. Server shutdown calls it so daemons
// reconnect (and re-register) instead of hanging on a socket this process is
// dropping.
func (h *Hub) Close() {
	h.mu.Lock()
	clients := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		clients = append(clients, c)
	}
	h.mu.Unlock()

	for _, c := range clients {
		h.unregister(c)
		_ = c.conn.Close()
	}
}

func (h *Hub) register(c *client) {
	h.mu.Lock()
	h.clients[c] = struct{}{}
	for runtimeID := range c.runtimes {
		conns := h.byRuntime[runtimeID]
		if conns == nil {
			conns = make(map[*client]struct{})
			h.byRuntime[runtimeID] = conns
		}
		conns[c] = struct{}{}
	}
	total := len(h.clients)
	h.mu.Unlock()

	h.logger.Info("daemon websocket connected",
		"daemon_id", c.identity.DaemonID,
		"runtimes", len(c.runtimes),
		"client_version", c.identity.ClientVersion,
		"total_clients", total,
	)
}

// unregister removes c from both indexes and closes done. It is idempotent: the
// first caller wins, later calls see the client already gone.
func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	if _, ok := h.clients[c]; !ok {
		h.mu.Unlock()
		return
	}
	delete(h.clients, c)
	for runtimeID := range c.runtimes {
		if conns := h.byRuntime[runtimeID]; conns != nil {
			delete(conns, c)
			if len(conns) == 0 {
				delete(h.byRuntime, runtimeID)
			}
		}
	}
	close(c.done)
	total := len(h.clients)
	h.mu.Unlock()

	h.logger.Info("daemon websocket disconnected",
		"daemon_id", c.identity.DaemonID,
		"runtimes", len(c.runtimes),
		"total_clients", total,
	)
}

func (c *client) readPump() {
	defer func() {
		c.hub.unregister(c)
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(maxFrameBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				c.hub.logger.Debug("daemon websocket read error", "err", err, "daemon_id", c.identity.DaemonID)
			}
			return
		}
		c.handleFrame(raw)
	}
}

func (c *client) handleFrame(raw []byte) {
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		c.hub.logger.Debug("daemon websocket invalid frame", "err", err, "daemon_id", c.identity.DaemonID)
		return
	}
	switch msg.Type {
	case protocol.EventHeartbeat:
		c.handleHeartbeatFrame(msg.Payload)
	default:
		// Unknown daemon-to-server frames are ignored for forward compatibility.
	}
}

// handleHeartbeatFrame answers a daemon:heartbeat over the socket so a daemon
// can fold cancellation polling into the connection. Drops are acceptable: the
// HTTP heartbeat is the correctness path.
func (c *client) handleHeartbeatFrame(raw json.RawMessage) {
	handler := c.hub.heartbeatHandler()
	if handler == nil {
		return
	}

	var payload protocol.DaemonHeartbeatRequestPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		c.hub.logger.Debug("daemon websocket heartbeat invalid payload", "err", err, "daemon_id", c.identity.DaemonID)
		return
	}
	if payload.RuntimeID == "" {
		c.hub.logger.Debug("daemon websocket heartbeat missing runtime_id", "daemon_id", c.identity.DaemonID)
		return
	}
	if !c.allowsRuntime(payload.RuntimeID) {
		c.hub.logger.Warn("daemon websocket heartbeat for unauthorized runtime",
			"daemon_id", c.identity.DaemonID,
			"runtime_id", payload.RuntimeID,
		)
		return
	}

	// Deliberately not derived from the connection lifetime: the handler writes
	// last_seen_at, and cancelling a committed write mid-flight would hide a
	// live runtime from the sweeper. A per-frame timeout still bounds a stuck
	// database call so one slow heartbeat cannot wedge the read pump forever.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ack, err := handler(ctx, c.identity, payload.RuntimeID)
	if err != nil {
		c.hub.logger.Warn("daemon websocket heartbeat handler failed",
			"err", err,
			"daemon_id", c.identity.DaemonID,
			"runtime_id", payload.RuntimeID,
		)
		return
	}
	if ack == nil {
		return
	}

	ackRaw, err := json.Marshal(ack)
	if err != nil {
		c.hub.logger.Debug("daemon websocket heartbeat ack marshal failed", "err", err)
		return
	}
	frame, err := json.Marshal(protocol.Message{Type: protocol.EventHeartbeatAck, Payload: ackRaw})
	if err != nil {
		c.hub.logger.Debug("daemon websocket heartbeat frame marshal failed", "err", err)
		return
	}
	if !c.trySend(frame) {
		c.hub.logger.Debug("daemon websocket heartbeat ack dropped",
			"daemon_id", c.identity.DaemonID,
			"runtime_id", payload.RuntimeID,
		)
	}
}

func (c *client) writePump() {
	ticker := time.NewTicker(pingPeriod)
	defer func() {
		ticker.Stop()
		c.hub.unregister(c)
		_ = c.conn.Close()
	}()

	for {
		select {
		case <-c.done:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			_ = c.conn.WriteMessage(websocket.CloseMessage, []byte{})
			return
		case message := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.TextMessage, message); err != nil {
				c.hub.logger.Debug("daemon websocket write error", "err", err, "daemon_id", c.identity.DaemonID)
				return
			}
		case <-ticker.C:
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			if err := c.conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
