package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"nontica/internal/daemonws"
	"nontica/internal/protocol"
)

// DaemonWebSocket upgrades a daemon connection after authorizing every runtime
// it wants to watch.
//
// The route sits behind DaemonAuth, so the bearer token is already checked. The
// runtime set still needs the ownership check: a connection receives wake-ups
// for the runtimes named in runtime_ids, and only the daemon that registered a
// runtime may watch it. Authorization happens before the upgrade so a denied
// request gets a plain HTTP error instead of an upgraded socket.
func (h *Handler) DaemonWebSocket(w http.ResponseWriter, r *http.Request) {
	if h.Hub == nil {
		writeError(w, http.StatusServiceUnavailable, "websocket hub unavailable")
		return
	}

	daemonID := strings.TrimSpace(r.URL.Query().Get("daemon_id"))
	if daemonID == "" {
		writeError(w, http.StatusBadRequest, "daemon_id is required")
		return
	}

	runtimeIDs := parseRuntimeIDList(r.URL.Query().Get("runtime_ids"))
	for _, runtimeID := range runtimeIDs {
		id, err := parseUUID(runtimeID)
		if err != nil {
			writeError(w, http.StatusBadRequest, "runtime_ids must be UUIDs")
			return
		}
		rt, err := h.DB.GetAgentRuntime(r.Context(), id)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusForbidden, "runtime is not registered to this daemon")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load runtime")
			return
		}
		if rt.DaemonID != daemonID {
			writeError(w, http.StatusForbidden, "runtime is not registered to this daemon")
			return
		}
	}

	h.Hub.HandleWebSocket(w, r, daemonws.ClientIdentity{
		DaemonID:      daemonID,
		RuntimeIDs:    runtimeIDs,
		ClientVersion: r.Header.Get("X-Client-Version"),
		Capabilities:  r.Header.Get("X-Client-Capabilities"),
	})
}

// BindHub wires the wake-up hub to this handler: the hub delivers task hints
// and hands heartbeat frames back here. Called once at startup.
func (h *Handler) BindHub(hub *daemonws.Hub) {
	h.Hub = hub
	hub.SetHeartbeatHandler(h.handleWSHeartbeat)
}

// handleWSHeartbeat serves daemon:heartbeat frames carried over the socket. It
// performs the same work as the HTTP DaemonHeartbeat handler: touch the runtime
// row, report a deleted runtime, and piggy-back pending cancellations so the
// daemon needs no second poll.
func (h *Handler) handleWSHeartbeat(ctx context.Context, identity daemonws.ClientIdentity, runtimeID string) (*protocol.DaemonHeartbeatAckPayload, error) {
	id, err := parseUUID(runtimeID)
	if err != nil {
		return nil, err
	}

	rt, touchErr := h.DB.TouchRuntimeHeartbeat(ctx, id)
	if touchErr != nil {
		if errors.Is(touchErr, pgx.ErrNoRows) {
			slog.Info("ws heartbeat for deleted runtime",
				"daemon_id", identity.DaemonID,
				"runtime_id", runtimeID,
			)
			return &protocol.DaemonHeartbeatAckPayload{
				RuntimeID:   runtimeID,
				Status:      "runtime_gone",
				RuntimeGone: true,
			}, nil
		}
		return nil, touchErr
	}
	h.notifyRuntimeHeartbeat(rt)

	cancelTaskIDs := make([]string, 0)
	ids, err := h.DB.ListCancelRequestedTaskIDsByRuntime(ctx, id)
	if err != nil {
		// The heartbeat itself succeeded; per-task status polling on the daemon
		// side is the fallback, so this is not fatal.
		slog.Warn("list cancel-requested tasks", "err", err, "runtime_id", runtimeID)
	} else {
		for _, taskID := range ids {
			cancelTaskIDs = append(cancelTaskIDs, uuidString(taskID))
		}
	}

	return &protocol.DaemonHeartbeatAckPayload{
		RuntimeID:          runtimeID,
		Status:             "ok",
		ServerCapabilities: []string{protocol.ServerCapabilityRPCV1},
		CancelTaskIDs:      cancelTaskIDs,
		// 与 HTTP 心跳 ack 同源（R3.3）：双通道行为一致。runtime_gone 分支不填。
		LatestDaemonVersion: h.Cfg.LatestDaemonVersion,
	}, nil
}

// parseRuntimeIDList splits the comma-separated runtime_ids query value,
// dropping empty entries. An absent value yields nil (no runtimes watched).
func parseRuntimeIDList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	ids := make([]string, 0, len(parts))
	for _, part := range parts {
		if part = strings.TrimSpace(part); part != "" {
			ids = append(ids, part)
		}
	}
	return ids
}
