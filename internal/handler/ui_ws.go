package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"nontica/internal/protocol"
	"nontica/internal/uiws"
	db "nontica/pkg/db/generated"
)

// snapshotTaskLimit bounds the task list embedded in the snapshot frame: a
// fresh UI rebuilds everything else through incremental frames, and the list
// endpoint already caps at the same number.
const snapshotTaskLimit = 500

// snapshotIssueLimit bounds the issue list in the snapshot frame; the UI
// shows the most recently updated ones.
const snapshotIssueLimit = 200

// UIWebSocket upgrades a human client after HumanAuthWS has authenticated the
// request. The hub registers the connection, then renders the snapshot (tasks,
// runtimes, agents) and queues it ahead of any incremental frame before the
// pumps start; see uiws.Hub.HandleWebSocket for the ordering guarantee.
//
// Push delivery is at-most-once; a client heals through reconnect + snapshot
// and ui:subscribe (transcript replay after a seq).
func (h *Handler) UIWebSocket(w http.ResponseWriter, r *http.Request) {
	if h.UIHub == nil {
		writeError(w, http.StatusServiceUnavailable, "websocket hub unavailable")
		return
	}

	h.UIHub.HandleWebSocket(w, r)
}

// buildSnapshot renders the current full state as one ui:snapshot frame.
func (h *Handler) buildSnapshot(ctx context.Context) ([]byte, error) {
	tasks, err := h.DB.ListTasks(ctx, db.ListTasksParams{Lim: snapshotTaskLimit, Off: 0})
	if err != nil {
		return nil, err
	}
	runtimes, err := h.DB.ListAgentRuntimes(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := h.DB.ListAgents(ctx)
	if err != nil {
		return nil, err
	}
	issues, err := h.DB.ListIssues(ctx, db.ListIssuesParams{Lim: snapshotIssueLimit, Off: 0})
	if err != nil {
		return nil, err
	}

	var raw json.RawMessage
	taskRows := make([]json.RawMessage, 0, len(tasks))
	for _, t := range tasks {
		if raw, err = json.Marshal(newTaskResponse(t)); err != nil {
			return nil, err
		}
		taskRows = append(taskRows, raw)
	}
	runtimeRows := make([]json.RawMessage, 0, len(runtimes))
	for _, rt := range runtimes {
		if raw, err = json.Marshal(newRuntimeResponse(rt)); err != nil {
			return nil, err
		}
		runtimeRows = append(runtimeRows, raw)
	}
	agentRows := make([]json.RawMessage, 0, len(agents))
	for _, a := range agents {
		if raw, err = json.Marshal(newAgentResponse(a)); err != nil {
			return nil, err
		}
		agentRows = append(agentRows, raw)
	}
	issueRows := make([]json.RawMessage, 0, len(issues))
	for _, i := range issues {
		if raw, err = json.Marshal(newIssueResponse(i)); err != nil {
			return nil, err
		}
		issueRows = append(issueRows, raw)
	}

	frame, err := json.Marshal(protocol.Message{
		Type: protocol.EventUISnapshot,
		Payload: mustMarshalRaw(protocol.UISnapshotPayload{
			Tasks:    taskRows,
			Runtimes: runtimeRows,
			Agents:   agentRows,
			Issues:   issueRows,
		}),
	})
	if err != nil {
		return nil, err
	}
	return frame, nil
}

// BindUIHub wires the UI push hub to this handler: broadcasts reach the hub,
// and ui:subscribe frames are answered with transcript rows read here (the
// hub itself never touches the database). Called once at startup.
func (h *Handler) BindUIHub(hub *uiws.Hub) {
	h.UIHub = hub
	hub.SetSubscribeHandler(h.handleUISubscribe)
	hub.SetSnapshotFunc(h.buildSnapshot)
}

// handleUISubscribe serves one ui:subscribe frame: load the transcript rows
// with seq > afterSeq for the task, ascending. Validation errors return an
// error (the hub drops the frame); missing tasks return no rows, matching the
// HTTP messages endpoint's empty-list behavior for a pruned transcript.
func (h *Handler) handleUISubscribe(ctx context.Context, rawTaskID string, afterSeq int32) ([]json.RawMessage, error) {
	taskID, err := parseUUID(rawTaskID)
	if err != nil {
		return nil, err
	}
	if afterSeq < 0 {
		return nil, ErrInvalidAfterSeq
	}

	messages, err := h.DB.ListTaskMessages(ctx, db.ListTaskMessagesParams{
		TaskID:   taskID,
		AfterSeq: afterSeq,
	})
	if err != nil {
		return nil, err
	}
	out := make([]json.RawMessage, 0, len(messages))
	for _, m := range messages {
		raw, err := json.Marshal(newMessageResponse(m))
		if err != nil {
			return nil, err
		}
		out = append(out, raw)
	}
	return out, nil
}

// mustMarshalRaw encodes payloads that are already JSON-ready (DTO slices,
// snapshot shapes); a failure is a programming error, not a runtime condition.
func mustMarshalRaw(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return raw
}

// ErrInvalidAfterSeq rejects a negative after_seq so callers can distinguish
// a caller error from a storage error.
var ErrInvalidAfterSeq = errors.New("after_seq must be non-negative")
