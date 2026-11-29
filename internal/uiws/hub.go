// Package uiws implements the server side of the human-facing push channel
// (GET /api/ws). The desktop UI connects here instead of polling: task,
// message, runtime, and agent changes are broadcast as ui:* frames the moment
// they are committed.
//
// Delivery is at-most-once: a client whose send buffer stays full is evicted
// and heals itself by reconnecting (the snapshot frame re-aligns task/runtime
// state) and by ui:subscribe (which replays transcript rows after a seq).
// Writes still travel over HTTP; the socket is read-only for state.
package uiws

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"nontica/internal/protocol"
)

const (
	// writeWait bounds every single write, including pings, so a wedged peer
	// cannot pin a write pump forever.
	writeWait = 10 * time.Second
	// pongWait is the read-idle budget. A UI that stops answering pings is
	// reaped; the client reconnects with its own backoff.
	pongWait = 60 * time.Second
	// pingPeriod keeps a ping in flight well inside pongWait. The daemon hub
	// uses protocol-level pings; the browser WebSocket API cannot answer
	// those, so the UI client replies to ui:ping data frames with ui:pong
	// instead (both refresh the read deadline).
	pingPeriod = 20 * time.Second

	// sendBuffer bounds the per-connection outbound queue. A UI that cannot
	// drain this many frames is broken or gone; evicting it is cheaper than
	// buffering updates it will never read.
	sendBuffer = 64

	// maxFrameBytes bounds an inbound frame. The only upstream frame,
	// ui:subscribe, is tiny; the limit only guards against abuse.
	maxFrameBytes = 64 << 10
)

// SnapshotFunc renders the initial ui:snapshot frame for a freshly upgraded
// connection. The hub calls it after registering the client and before any
// pump starts, so every frame broadcast in between queues up behind the
// snapshot instead of being lost to the pre-registration gap. The second
// argument is the workspace the socket subscribed to (see WithWorkspaceID):
// the snapshot carries only that workspace's entities. It is injected by the
// handler layer so the hub stays free of database dependencies.
type SnapshotFunc func(ctx context.Context, workspaceID string) ([]byte, error)

// SubscribeHandler serves a ui:subscribe frame: load the transcript rows with
// seq > afterSeq for one task and return them in ascending seq order. The
// workspaceID is the subscribing client's: the handler must refuse rows of a
// task from another workspace (an empty result, never an error, so the
// client cannot distinguish "pruned transcript" from "not yours"). It is
// injected by the handler layer so the hub stays free of database
// dependencies. Returning an error drops the frame (the client can retry).
type SubscribeHandler func(ctx context.Context, workspaceID, taskID string, afterSeq int32) ([]json.RawMessage, error)

// wsIDCtxKey carries the workspace a UI socket is subscribed to. The HTTP
// handler stores it (from the {workspace_id} route parameter) before calling
// HandleWebSocket; the hub reads it once during the handshake.
type wsIDCtxKey struct{}

// WithWorkspaceID returns a context carrying the workspace subscription for
// a UI WebSocket handshake. An empty id means "no workspace": the client
// receives only global frames (runtime / workspace / project events).
func WithWorkspaceID(ctx context.Context, workspaceID string) context.Context {
	return context.WithValue(ctx, wsIDCtxKey{}, workspaceID)
}

// WorkspaceIDFromContext returns the workspace subscription stored by
// WithWorkspaceID, or "" when absent.
func WorkspaceIDFromContext(ctx context.Context) string {
	id, _ := ctx.Value(wsIDCtxKey{}).(string)
	return id
}

// Hub keeps UI WebSocket connections. Each client is subscribed to one
// workspace (set at handshake from the route parameter): entity frames are
// delivered only to that workspace's clients, global frames (runtime,
// workspace / project metadata) to everyone.
type Hub struct {
	upgrader websocket.Upgrader

	mu      sync.RWMutex
	clients map[*client]struct{}

	subMu       sync.RWMutex
	subscribeFn SubscribeHandler
	snapMu      sync.RWMutex
	snapshotFn  SnapshotFunc

	logger *slog.Logger

	closeOnce sync.Once
}

// NewHub builds an empty hub. A nil logger falls back to slog.Default.
func NewHub(logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	return &Hub{
		upgrader: websocket.Upgrader{
			// The desktop UI is a browser-context client: it cannot set an
			// Authorization header on the native WebSocket API and presents
			// no cookies (human auth is a static bearer token via ?token=).
			// With HUMAN_TOKEN empty (the default) the only thing standing
			// between an arbitrary web page and every task transcript is
			// the Origin check: a cross-site WebSocket handshake is not
			// subject to CORS, so a malicious page could otherwise read
			// ws://127.0.0.1:8080. Only loopback origins (dev server),
			// file:// (packaged Electron) and origin-less clients (CLI tools,
			// tests) may connect.
			CheckOrigin: allowLocalOrigin,
		},
		clients: make(map[*client]struct{}),
		logger:  logger,
	}
}

// allowLocalOrigin admits the handshakes that can legitimately reach a
// loopback-bound server: same-host loopback origins, the file:// origin of a
// packaged Electron renderer, and requests without an Origin header at all
// (non-browser clients such as CLI tools and tests).
func allowLocalOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme == "file" {
		return true
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := u.Hostname()
	return host == "127.0.0.1" || host == "localhost" || host == "::1" || strings.HasSuffix(host, ".localhost")
}

// SetSubscribeHandler installs the handler for inbound ui:subscribe frames.
func (h *Hub) SetSubscribeHandler(fn SubscribeHandler) {
	h.subMu.Lock()
	h.subscribeFn = fn
	h.subMu.Unlock()
}

// SetSnapshotFunc installs the renderer of the initial snapshot frame.
func (h *Hub) SetSnapshotFunc(fn SnapshotFunc) {
	h.snapMu.Lock()
	h.snapshotFn = fn
	h.snapMu.Unlock()
}

// snapshotFnLoad returns the installed snapshot renderer, or nil.
func (h *Hub) snapshotFnLoad() SnapshotFunc {
	h.snapMu.RLock()
	defer h.snapMu.RUnlock()
	return h.snapshotFn
}

func (h *Hub) subscribeHandler() SubscribeHandler {
	h.subMu.RLock()
	defer h.subMu.RUnlock()
	return h.subscribeFn
}

// client is one UI connection.
type client struct {
	hub  *Hub
	conn *websocket.Conn
	send chan []byte

	// workspaceID is the workspace this socket subscribed to (handshake
	// constant, read-only after creation; empty = global frames only).
	workspaceID string

	// done is closed exactly once by unregister. It wakes the write pump and
	// makes late trySend calls harmless without ever closing send.
	done chan struct{}

	// buffering is true from register until the snapshot has been queued.
	// Broadcasts arriving meanwhile are appended to pending instead of the
	// send queue, so the snapshot is always the client's first frame and the
	// increments committed during rendering follow it in order. Both fields
	// are guarded by hub.mu.
	buffering bool
	pending   [][]byte
}

// trySend queues a frame without blocking. A full buffer means the client is
// not keeping up; the frame is dropped and eviction (below) follows.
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

// HandleWebSocket upgrades the request and starts the connection's pumps.
// The caller must have authenticated the request (HumanAuthWS).
//
// Ordering matters: the client is registered first, then the snapshot is
// rendered and queued, and only then do the pumps start. A frame broadcast
// while the snapshot is being read therefore lands in the send queue behind
// it (the write pump has not drained anything yet), so the client sees
// snapshot followed by every incremental frame committed since — no gap.
func (h *Hub) HandleWebSocket(w http.ResponseWriter, r *http.Request) bool {
	conn, err := h.upgrader.Upgrade(w, r, nil)
	if err != nil {
		h.logger.Error("ui websocket upgrade failed", "err", err)
		return false
	}

	c := &client{
		hub:         h,
		conn:        conn,
		send:        make(chan []byte, sendBuffer),
		done:        make(chan struct{}),
		workspaceID: WorkspaceIDFromContext(r.Context()),
	}
	h.register(c)

	// The client is registered and buffering. Render the snapshot: frames
	// broadcast during this read accumulate in c.pending and are flushed
	// behind the snapshot below, so they can neither be lost nor overtake it.
	if snapshot := h.snapshotFnLoad(); snapshot != nil {
		frame, serr := snapshot(r.Context(), c.workspaceID)
		if serr != nil {
			h.logger.Warn("ui websocket snapshot failed; closing", "err", serr)
			h.unregister(c)
			_ = c.conn.Close()
			return false
		}
		if len(frame) > 0 && !c.trySend(frame) {
			h.logger.Warn("ui websocket snapshot enqueue failed; closing")
			h.unregister(c)
			_ = c.conn.Close()
			return false
		}
	}
	if !h.flushPending(c) {
		h.logger.Warn("ui websocket pending flush failed; closing")
		h.unregister(c)
		_ = c.conn.Close()
		return false
	}

	go c.writePump()
	go c.readPump()
	return true
}

// Broadcast queues a global frame for every connected UI client regardless
// of workspace, evicting any client whose buffer is full. Used for frames
// that are not workspace-scoped: runtime upserts and workspace / project
// metadata events (design §3.6).
func (h *Hub) Broadcast(msg protocol.Message) {
	h.broadcast(msg, nil)
}

// BroadcastToWorkspace queues a frame for every UI client subscribed to the
// given workspace and evicts any client whose buffer is full. An empty
// workspace id degrades to a global broadcast: a caller that could not
// resolve the row's workspace still gets its committed state out.
func (h *Hub) BroadcastToWorkspace(workspaceID string, msg protocol.Message) {
	if workspaceID == "" {
		h.Broadcast(msg)
		return
	}
	h.broadcast(msg, &workspaceID)
}

// broadcast is the shared fan-out; workspace == nil means every client.
func (h *Hub) broadcast(msg protocol.Message, workspace *string) {
	if h == nil {
		return
	}
	data, err := json.Marshal(msg)
	if err != nil {
		h.logger.Debug("ui websocket marshal frame", "err", err, "type", msg.Type)
		return
	}

	h.mu.RLock()
	clients := make([]*client, 0, len(h.clients))
	for c := range h.clients {
		if workspace != nil && c.workspaceID != *workspace {
			continue
		}
		clients = append(clients, c)
	}
	var slow []*client
	for _, c := range clients {
		if c.buffering {
			// Snapshot still being rendered: hold the frame so it cannot
			// overtake the snapshot in the FIFO. Flushed by HandleWebSocket.
			c.pending = append(c.pending, data)
			continue
		}
		select {
		case c.send <- data:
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
		h.logger.Debug("ui websocket slow clients evicted", "count", len(slow))
	}
}

// ClientCount reports the number of live connections.
func (h *Hub) ClientCount() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.clients)
}

// Close tears down every connection at least once. Server shutdown calls it
// so UI clients reconnect instead of hanging on a socket this process is
// dropping.
func (h *Hub) Close() {
	h.closeOnce.Do(func() {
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
	})
}

// flushPending ends the client's buffering phase and queues the frames held
// during snapshot rendering, in arrival order, behind the snapshot. It must
// run before the write pump starts: the queue holds nothing but the
// snapshot, so the pending set cannot overflow sendBuffer. Returns false if
// the client was already unregistered.
func (h *Hub) flushPending(c *client) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[c]; !ok {
		return false
	}
	c.buffering = false
	for _, frame := range c.pending {
		select {
		case c.send <- frame:
		default:
			// Unreachable while the pump has not started; kept so a future
			// caller cannot silently drop frames.
			return false
		}
	}
	c.pending = nil
	return true
}

func (h *Hub) register(c *client) {
	h.mu.Lock()
	// buffering is written only here and in flushPending, both under the
	// write lock, so Broadcast (reading it under RLock) can never observe
	// the zero value for a client already in the map.
	c.buffering = true
	h.clients[c] = struct{}{}
	total := len(h.clients)
	h.mu.Unlock()

	h.logger.Info("ui websocket connected", "total_clients", total)
}

// unregister removes c from the index and closes done. It is idempotent: the
// first caller wins, later calls see the client already gone.
func (h *Hub) unregister(c *client) {
	h.mu.Lock()
	if _, ok := h.clients[c]; !ok {
		h.mu.Unlock()
		return
	}
	delete(h.clients, c)
	close(c.done)
	total := len(h.clients)
	h.mu.Unlock()

	h.logger.Info("ui websocket disconnected", "total_clients", total)
}

func (c *client) readPump() {
	defer func() {
		c.hub.unregister(c)
		_ = c.conn.Close()
	}()

	c.conn.SetReadLimit(maxFrameBytes)
	_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	// Browser clients cannot answer protocol pings; ui:pong data frames keep
	// the read deadline alive instead.
	c.conn.SetPongHandler(func(string) error {
		return c.conn.SetReadDeadline(time.Now().Add(pongWait))
	})

	for {
		_, raw, err := c.conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				c.hub.logger.Debug("ui websocket read error", "err", err)
			}
			return
		}
		c.handleFrame(raw)
	}
}

// handleFrame dispatches an upstream frame. The UI may only subscribe; a
// malformed or unknown frame is dropped without closing the connection.
func (c *client) handleFrame(raw []byte) {
	var msg protocol.Message
	if err := json.Unmarshal(raw, &msg); err != nil {
		c.hub.logger.Debug("ui websocket invalid frame", "err", err)
		return
	}
	switch msg.Type {
	case protocol.EventUIPong:
		_ = c.conn.SetReadDeadline(time.Now().Add(pongWait))
	case protocol.EventUISubscribe:
		c.handleSubscribeFrame(msg.Payload)
	default:
		// Unknown upstream frames are ignored for forward compatibility.
	}
}

// handleSubscribeFrame replays transcript rows after afterSeq as ui:messages
// frames. Rows are read through the injected handler (never the hub itself)
// and split at maxBackfillRows per frame so one huge backlog cannot produce an
// unbounded single write.
func (c *client) handleSubscribeFrame(raw json.RawMessage) {
	handler := c.hub.subscribeHandler()
	if handler == nil {
		return
	}

	var payload protocol.UISubscribePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		c.hub.logger.Debug("ui websocket subscribe invalid payload", "err", err)
		return
	}
	if payload.TaskID == "" || payload.AfterSeq < 0 {
		c.hub.logger.Debug("ui websocket subscribe rejected", "task_id", payload.TaskID, "after_seq", payload.AfterSeq)
		return
	}

	// Deliberately not derived from the connection lifetime: cancelling a
	// committed read mid-flight would just waste work, but one slow query
	// must not wedge the read pump forever.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rows, err := handler(ctx, c.workspaceID, payload.TaskID, payload.AfterSeq)
	if err != nil {
		c.hub.logger.Warn("ui websocket subscribe failed", "err", err, "task_id", payload.TaskID)
		return
	}

	const maxBackfillRows = 2000
	for start := 0; start < len(rows); start += maxBackfillRows {
		end := start + maxBackfillRows
		if end > len(rows) {
			end = len(rows)
		}
		chunk := rows[start:end]
		frame, merr := json.Marshal(protocol.Message{
			Type: protocol.EventUIMessages,
			Payload: mustMarshalRaw(protocol.UIMessagesPayload{
				TaskID:   payload.TaskID,
				Messages: chunk,
			}),
		})
		if merr != nil {
			c.hub.logger.Debug("ui websocket subscribe marshal failed", "err", merr, "task_id", payload.TaskID)
			return
		}
		if !c.trySend(frame) {
			return
		}
	}
}

func mustMarshalRaw(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		// Callers pass slices of already-encoded JSON; a marshal failure here
		// is a programming error, not a runtime condition.
		panic(err)
	}
	return raw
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
				c.hub.logger.Debug("ui websocket write error", "err", err)
				return
			}
		case <-ticker.C:
			// Application-level ping: the browser WebSocket API exposes no
			// way to answer protocol pings, but it can reply with a ui:pong
			// data frame, and both refresh the read deadline.
			_ = c.conn.SetWriteDeadline(time.Now().Add(writeWait))
			frame, err := json.Marshal(protocol.Message{Type: protocol.EventUIPing})
			if err != nil {
				return
			}
			if err := c.conn.WriteMessage(websocket.TextMessage, frame); err != nil {
				return
			}
		}
	}
}
