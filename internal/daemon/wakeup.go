// WebSocket wake-up channel for the daemon.
//
// The server pushes content-free hints over this connection; task bodies and
// claims always travel over HTTP. When the server does not expose the
// WebSocket route (Step 4 of the rollout) the daemon logs once and keeps
// polling over HTTP.
//
// Adapted from Multica (https://github.com/multica-ai/multica),
// internal/daemon/wakeup.go, Copyright Index Labs (Hong Kong) Limited.
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net/http"
	"net/url"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"nontica/internal/protocol"
	"nontica/internal/version"
)

const (
	taskWakeupMaxBackoff = 30 * time.Second
	taskWakeupReadLimit  = 64 << 20

	taskWakeupPongWait          = 60 * time.Second
	taskWakeupWriteWait         = 10 * time.Second
	taskWakeupBackoffResetAfter = 10 * time.Second
)

var errWakeupUnsupported = errors.New("daemon websocket endpoint unavailable")

// taskWakeup is a coalescing hint for the claim poller. A non-empty runtime ID
// is the runtime the server called out; the empty ID is a catch-up wakeup.
type taskWakeup struct {
	runtimeID string
}

// taskSignal is a per-task wake multiplexer. Subscribe(taskID) hands back a
// channel that is closed exactly once when Trigger(taskID) (a routed hint for
// one task) or Broadcast() (an unroutable hint: wake everyone and let the
// per-task poll converge) fires. Channels are single-use: a woken subscriber
// must re-subscribe for the next event. Used by the cancel watcher
// (daemon:task_cancelled) and the supplement poller (daemon:task_supplement_available).
type taskSignal struct {
	mu     sync.Mutex
	global map[chan struct{}]struct{}
	tasks  map[string]map[chan struct{}]struct{}
}

func newTaskSignal() *taskSignal {
	return &taskSignal{
		global: make(map[chan struct{}]struct{}),
		tasks:  make(map[string]map[chan struct{}]struct{}),
	}
}

func (b *taskSignal) subscribe(taskID string) (<-chan struct{}, func()) {
	ch := make(chan struct{})
	b.mu.Lock()
	b.global[ch] = struct{}{}
	if taskID != "" {
		subs := b.tasks[taskID]
		if subs == nil {
			subs = make(map[chan struct{}]struct{})
			b.tasks[taskID] = subs
		}
		subs[ch] = struct{}{}
	}
	b.mu.Unlock()

	var once sync.Once
	unsubscribe := func() {
		once.Do(func() {
			b.mu.Lock()
			delete(b.global, ch)
			if taskID != "" {
				if subs := b.tasks[taskID]; subs != nil {
					delete(subs, ch)
					if len(subs) == 0 {
						delete(b.tasks, taskID)
					}
				}
			}
			b.mu.Unlock()
		})
	}
	return ch, unsubscribe
}

// Broadcast wakes every subscription.
func (b *taskSignal) Broadcast() {
	b.mu.Lock()
	for ch := range b.global {
		close(ch)
	}
	b.global = make(map[chan struct{}]struct{})
	b.tasks = make(map[string]map[chan struct{}]struct{})
	b.mu.Unlock()
}

// Trigger wakes only the subscriptions watching taskID.
func (b *taskSignal) Trigger(taskID string) {
	if taskID == "" {
		return
	}
	b.mu.Lock()
	for ch := range b.tasks[taskID] {
		close(ch)
		delete(b.global, ch)
	}
	delete(b.tasks, taskID)
	b.mu.Unlock()
}

// taskWakeupLoop maintains the WebSocket connection with exponential backoff.
func (d *Daemon) taskWakeupLoop(ctx context.Context, taskWakeups chan<- taskWakeup) {
	backoff := time.Second
	unavailableLogged := false
	upgradeLogged := false

	for {
		// Subscribe only after registration. Drain stale notifications before
		// taking the snapshot, so changes during a dial still trigger a reconnect.
		select {
		case <-d.wsRuntimeChanged:
		default:
		}
		runtimeIDs := d.runtimeIDs()
		if len(runtimeIDs) == 0 {
			select {
			case <-ctx.Done():
				return
			case <-d.wsRuntimeChanged:
				continue
			}
		}
		connectedFor, err := d.runTaskWakeupConnection(ctx, runtimeIDs, taskWakeups)
		if ctx.Err() != nil {
			return
		}

		var up *upgradeRequiredError
		if errors.As(err, &up) {
			// 版本闸门拦了握手（R4.4）：打一次 Error 后沿用现有指数退避重拨 ——
			// 不 return：返回会结束 wakeup goroutine，虽然 HTTP 轮询仍在，但保持
			// 重拨可以在 server 放宽 min 后立刻恢复唤醒通道。等待期间 HTTP 轮询
			// 也会被 426 → pollLoop 升级等待，不会出现「静默无日志」。
			if !upgradeLogged {
				d.logger.Error("daemon version rejected by server; wakeup channel waiting for upgrade",
					"daemon_version", version.String(), "minimum", up.Version, "retry_after", up.RetryAfter,
					"hint", "upgrade with `make deploy-daemon`, or ask the server operator to lower NONTICA_MIN_DAEMON_VERSION")
				upgradeLogged = true
			}
			wait := up.RetryAfter
			if wait < backoff {
				wait = backoff
			}
			// sleepErr 而非 err：govet shadow（err 此时还持着 dial 结果）。
			if sleepErr := sleepWithContext(ctx, jitterDuration(wait)); sleepErr != nil {
				return
			}
			continue
		}
		if err == nil {
			// 一旦成功连上，下次 426 重新允许打一条（闸门中途拧紧的新场景）。
			upgradeLogged = false
			// The runtime set changed. Subscribe to the new IDs immediately.
			backoff = time.Second
			continue
		}

		if errors.Is(err, errWakeupUnsupported) {
			if !unavailableLogged {
				d.logger.Warn("daemon websocket unavailable; falling back to HTTP polling", "error", err)
				unavailableLogged = true
			}
			if err = sleepWithContext(ctx, jitterDuration(taskWakeupMaxBackoff)); err != nil {
				return
			}
			continue
		}
		unavailableLogged = false
		if shouldResetTaskWakeupBackoff(connectedFor) {
			backoff = time.Second
		}
		d.logger.Warn("task wakeup websocket disconnected", "error", err, "retry_in", backoff)
		if err := sleepWithContext(ctx, jitterDuration(backoff)); err != nil {
			return
		}
		if backoff < taskWakeupMaxBackoff {
			backoff *= 2
			if backoff > taskWakeupMaxBackoff {
				backoff = taskWakeupMaxBackoff
			}
		}
	}
}

func shouldResetTaskWakeupBackoff(connectedFor time.Duration) bool {
	return connectedFor >= taskWakeupBackoffResetAfter
}

func jitterDuration(d time.Duration) time.Duration {
	if d <= 0 {
		return d
	}
	spread := d / 5
	if spread <= 0 {
		return d
	}
	delta := time.Duration(rand.Int63n(int64(spread)*2+1)) - spread
	return d + delta
}

// runTaskWakeupConnection owns one WebSocket session. It returns how long the
// connection lived and why it ended.
func (d *Daemon) runTaskWakeupConnection(ctx context.Context, runtimeIDs []string, taskWakeups chan<- taskWakeup) (time.Duration, error) {
	wsURL, err := taskWakeupURL(d.cfg.ServerURL, runtimeIDs, d.daemonID)
	if err != nil {
		return 0, err
	}

	headers := http.Header{}
	if token := d.client.Token(); token != "" {
		headers.Set("Authorization", "Bearer "+token)
	}
	headers.Set("X-Client-Platform", clientPlatform)
	headers.Set("X-Client-Version", version.Version)
	headers.Set("X-Client-OS", normalizeGOOS(runtime.GOOS))
	headers.Set("X-Client-Capabilities", clientCapabilities)

	dialer := websocket.Dialer{
		HandshakeTimeout: 10 * time.Second,
		Proxy:            http.ProxyFromEnvironment,
	}
	conn, resp, err := dialer.DialContext(ctx, wsURL, headers)
	if err != nil {
		if resp != nil && resp.StatusCode == http.StatusUpgradeRequired {
			// 版本闸门拦了 WS 握手（R4.4 / design §6.4）：gorilla 对非 101 返回
			// err 但 resp 非 nil，可读状态码与响应头。转成与 HTTP 路径同一个
			// *upgradeRequiredError，让 taskWakeupLoop 走升级等待退避。
			return 0, newUpgradeRequiredError(resp, "websocket handshake rejected").(*upgradeRequiredError)
		}
		if resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusNotImplemented) {
			return 0, fmt.Errorf("%w: HTTP %d", errWakeupUnsupported, resp.StatusCode)
		}
		return 0, err
	}
	connectedAt := time.Now()
	uptime := func() time.Duration { return time.Since(connectedAt) }
	defer func() { _ = conn.Close() }()

	d.logger.Info("task wakeup websocket connected", "runtimes", len(runtimeIDs))
	d.signalTaskWakeup(taskWakeups, "")

	conn.SetReadLimit(taskWakeupReadLimit)
	_ = conn.SetReadDeadline(time.Now().Add(taskWakeupPongWait))
	conn.SetPongHandler(func(string) error {
		return conn.SetReadDeadline(time.Now().Add(taskWakeupPongWait))
	})
	conn.SetPingHandler(func(appData string) error {
		if err := conn.SetReadDeadline(time.Now().Add(taskWakeupPongWait)); err != nil {
			return err
		}
		return conn.WriteControl(websocket.PongMessage, []byte(appData), time.Now().Add(taskWakeupWriteWait))
	})

	var writeMu sync.Mutex
	writeJSON := func(v any) error {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		if err := conn.SetWriteDeadline(time.Now().Add(taskWakeupWriteWait)); err != nil {
			return err
		}
		return conn.WriteMessage(websocket.TextMessage, data)
	}

	// The MVP sends WS heartbeats and HTTP heartbeats in parallel on purpose.
	// The WS ack carries cancel_task_ids faster; suppressing the HTTP tick
	// (as Multica does) is left for when the hub has a proven uptime record.
	hbCtx, cancelHeartbeat := context.WithCancel(ctx)
	hbDone := make(chan struct{})
	go func() {
		defer close(hbDone)
		d.runWSHeartbeatSender(hbCtx, runtimeIDs, writeJSON)
	}()
	defer func() {
		cancelHeartbeat()
		<-hbDone
	}()

	errCh := make(chan error, 1)
	go func() {
		errCh <- d.readTaskWakeupMessages(conn, taskWakeups)
	}()

	select {
	case <-ctx.Done():
		return uptime(), ctx.Err()
	case <-d.wsRuntimeChanged:
		return uptime(), nil
	case err := <-errCh:
		// Wake the poller immediately so it restores the HTTP cadence while
		// the socket is down.
		d.signalTaskWakeup(taskWakeups, "")
		return uptime(), err
	}
}

func (d *Daemon) readTaskWakeupMessages(conn *websocket.Conn, taskWakeups chan<- taskWakeup) error {
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return err
		}
		if err := conn.SetReadDeadline(time.Now().Add(taskWakeupPongWait)); err != nil {
			return err
		}
		var msg protocol.Message
		if err := json.Unmarshal(raw, &msg); err != nil {
			d.logger.Debug("task wakeup websocket invalid message", "error", err)
			continue
		}
		switch msg.Type {
		case protocol.EventTaskAvailable:
			var payload protocol.TaskAvailablePayload
			if len(msg.Payload) > 0 {
				if err := json.Unmarshal(msg.Payload, &payload); err != nil {
					d.logger.Debug("task wakeup websocket invalid payload", "error", err)
					continue
				}
			}
			d.signalTaskWakeup(taskWakeups, payload.RuntimeID)
		case protocol.EventTaskCancelled:
			var payload protocol.TaskCancelledPayload
			if len(msg.Payload) > 0 {
				if err := json.Unmarshal(msg.Payload, &payload); err != nil {
					d.logger.Debug("task cancelled websocket invalid payload", "error", err)
					continue
				}
			}
			if payload.TaskID != "" {
				d.cancelSignal.Trigger(payload.TaskID)
				break
			}
			// A missing task id means the server could not route the hint;
			// wake every watcher so the status poll still converges quickly.
			d.cancelSignal.Broadcast()
		case protocol.EventTaskSupplementAvailable:
			var payload protocol.TaskSupplementAvailablePayload
			if len(msg.Payload) > 0 {
				if err := json.Unmarshal(msg.Payload, &payload); err != nil {
					d.logger.Debug("task supplement websocket invalid payload", "error", err)
					continue
				}
			}
			if payload.TaskID != "" {
				d.supplementSignal.Trigger(payload.TaskID)
				break
			}
			d.supplementSignal.Broadcast()
		case protocol.EventDaemonRequestCommands:
			var payload protocol.DaemonRequestCommandsPayload
			if len(msg.Payload) > 0 {
				if payloadErr := json.Unmarshal(msg.Payload, &payload); payloadErr != nil {
					d.logger.Debug("command request invalid payload", "error", payloadErr)
					continue
				}
			}
			// 只入队，不在这里探测：这是 WS reader goroutine，被一个 1–20s 的
			// pi 子进程阻塞会连带停掉心跳读取。串行探测与合并逻辑见 commands.go。
			d.enqueueCommandRequest(payload)
		case protocol.EventHeartbeatAck:
			var ack protocol.DaemonHeartbeatAckPayload
			if err := json.Unmarshal(msg.Payload, &ack); err != nil {
				d.logger.Debug("ws heartbeat ack invalid payload", "error", err)
				continue
			}
			d.handleHeartbeatAck(ack)
		}
	}
}

// handleHeartbeatAck reacts to both HTTP and WS heartbeat acks.
func (d *Daemon) handleHeartbeatAck(ack protocol.DaemonHeartbeatAckPayload) {
	if ack.RuntimeGone {
		d.requestReregister(ack.RuntimeID)
	}
	for _, taskID := range ack.CancelTaskIDs {
		d.cancelSignal.Trigger(taskID)
	}
	// 软提示（R4.5）：server 在 ack 里带 latest_daemon_version 时，与自身版本
	// 比较后打一次「有新版本」Info；双通道都会到这，去重在 noteUpgradeAvailable
	// 内统一处理。
	d.noteUpgradeAvailable(ack.LatestDaemonVersion)
}

// noteUpgradeAvailable logs "daemon update available" once per (self, latest)
// pair: repeated acks stay silent, a changed latest re-arms the log. dev
// builds and unparsable values never log (D7 / R4.5) — there is nothing to
// upgrade a dev build "to" in a meaningful sense.
func (d *Daemon) noteUpgradeAvailable(latest string) {
	if latest == "" {
		return
	}
	self, ok := version.Parse(version.Version)
	if !ok {
		return // dev build or unpacked version: no comparison possible
	}
	lv, ok := version.Parse(latest)
	if !ok || version.Compare(self, lv) >= 0 {
		return // server's value is garbage, or we are already up to date
	}
	key := version.Version + "→" + latest
	d.upgradeNoteMu.Lock()
	defer d.upgradeNoteMu.Unlock()
	if d.upgradeNoteKey == key {
		return
	}
	d.upgradeNoteKey = key
	d.logger.Info("daemon update available", "current", version.Version, "latest", latest)
}

func (d *Daemon) runWSHeartbeatSender(ctx context.Context, runtimeIDs []string, writeJSON func(any) error) {
	send := func() {
		for _, runtimeID := range runtimeIDs {
			if ctx.Err() != nil {
				return
			}
			payload, err := json.Marshal(protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID})
			if err != nil {
				continue
			}
			if err := writeJSON(protocol.Message{Type: protocol.EventHeartbeat, Payload: payload}); err != nil {
				d.logger.Debug("ws heartbeat send failed", "runtime_id", runtimeID, "error", err)
				return
			}
		}
	}
	send()

	interval := d.cfg.HeartbeatInterval
	if interval <= 0 {
		interval = DefaultHeartbeatInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			send()
		}
	}
}

// signalTaskWakeup delivers a coalescing wakeup to the claim poller.
func (d *Daemon) signalTaskWakeup(taskWakeups chan<- taskWakeup, runtimeID string) {
	select {
	case taskWakeups <- taskWakeup{runtimeID: runtimeID}:
	default:
	}
}

// taskWakeupURL builds the WS URL: http→ws, /api/daemon/ws, sorted runtime IDs
// and the daemon id the server uses to route hints.
func taskWakeupURL(baseURL string, runtimeIDs []string, daemonID string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return "", fmt.Errorf("invalid daemon server URL: %w", err)
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	case "ws", "wss":
	default:
		return "", fmt.Errorf("daemon server URL must use http, https, ws, or wss")
	}

	u.Path = strings.TrimRight(u.Path, "/") + "/api/daemon/ws"
	u.RawPath = ""
	q := u.Query()
	ids := append([]string(nil), runtimeIDs...)
	sort.Strings(ids)
	if len(ids) > 0 {
		q.Set("runtime_ids", strings.Join(ids, ","))
	}
	if daemonID != "" {
		q.Set("daemon_id", daemonID)
	}
	u.RawQuery = q.Encode()
	u.Fragment = ""
	return u.String(), nil
}
