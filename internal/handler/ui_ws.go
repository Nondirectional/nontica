package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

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
// request. The workspace comes from the {workspace_id} route parameter via
// the requireWorkspace middleware: the connection receives only that
// workspace's entity frames (plus the global runtime / workspace / project
// events). The hub registers the connection, then renders the snapshot (the
// workspace's tasks, projects, agents, issues; runtimes global) and queues it
// ahead of any incremental frame before the pumps start; see
// uiws.Hub.HandleWebSocket for the ordering guarantee.
//
// Push delivery is at-most-once; a client heals through reconnect + snapshot
// and ui:subscribe (transcript replay after a seq).
func (h *Handler) UIWebSocket(w http.ResponseWriter, r *http.Request) {
	if h.UIHub == nil {
		writeError(w, http.StatusServiceUnavailable, "websocket hub unavailable")
		return
	}
	ws, ok := h.requireWorkspaceValue(w, r)
	if !ok {
		return
	}

	h.UIHub.HandleWebSocket(w, r.WithContext(uiws.WithWorkspaceID(r.Context(), uuidString(ws.ID))))
}

// buildSnapshot renders the current state of one workspace as a ui:snapshot
// frame. Runtimes stay global (W3); tasks / agents / issues / projects are
// the workspace's rows only, so a workspace B client never receives
// workspace A data — not even in the first frame.
func (h *Handler) buildSnapshot(ctx context.Context, workspaceID string) ([]byte, error) {
	workspaceUUID, err := parseUUID(workspaceID)
	if err != nil {
		return nil, errors.New("snapshot requires a workspace id")
	}

	// The regular task list excludes conversations. Restore only their
	// active turns separately so a reconnect can resume subscriptions.
	tasks, err := h.DB.ListTasks(ctx, db.ListTasksParams{
		WorkspaceID:       workspaceUUID,
		Lim:               snapshotTaskLimit,
		Off:               0,
		HideConversations: pgtype.Bool{Bool: true, Valid: true},
		// Active rows only (PRD D4): archived tasks stay behind their lazy
		// REST list instead of riding every snapshot.
		Archived: pgtype.Bool{Bool: false, Valid: true},
	})
	if err != nil {
		return nil, err
	}
	turns, err := h.DB.ListActiveConversationTurns(ctx, workspaceUUID)
	if err != nil {
		return nil, err
	}
	runtimes, err := h.DB.ListAgentRuntimes(ctx)
	if err != nil {
		return nil, err
	}
	agents, err := h.DB.ListAgents(ctx, workspaceUUID)
	if err != nil {
		return nil, err
	}
	issues, err := h.DB.ListIssues(ctx, db.ListIssuesParams{WorkspaceID: workspaceUUID, Lim: snapshotIssueLimit, Off: 0})
	if err != nil {
		return nil, err
	}
	projects, err := h.DB.ListProjects(ctx, workspaceUUID)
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
	activeTurns := make([]json.RawMessage, 0, len(turns))
	for _, t := range turns {
		active := db.Task{
			ID: t.ID, AgentID: t.AgentID, WorkspaceID: t.WorkspaceID, ProjectID: t.ProjectID,
			ConversationID: t.ConversationID, Provider: t.Provider, RuntimeID: t.RuntimeID,
			TargetRuntimeID: t.TargetRuntimeID, SessionGeneration: t.SessionGeneration,
			Status: t.Status, Source: t.Source, Prompt: t.Prompt, Cwd: t.Cwd, Priority: t.Priority,
			Model: t.Model, ThinkingLevel: t.ThinkingLevel, Attempt: t.Attempt, MaxAttempts: t.MaxAttempts,
			CreatedAt: t.CreatedAt, DispatchedAt: t.DispatchedAt, StartedAt: t.StartedAt, CancelRequestedAt: t.CancelRequestedAt,
		}
		if raw, err = json.Marshal(newTaskResponse(active)); err != nil {
			return nil, err
		}
		activeTurns = append(activeTurns, raw)
	}
	runtimeRows := make([]json.RawMessage, 0, len(runtimes))
	for _, rt := range runtimes {
		if raw, err = json.Marshal(h.runtimeView(rt)); err != nil {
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
	projectRows := make([]json.RawMessage, 0, len(projects))
	for _, p := range projects {
		if raw, err = json.Marshal(newProjectResponse(p)); err != nil {
			return nil, err
		}
		projectRows = append(projectRows, raw)
	}

	frame, err := json.Marshal(protocol.Message{
		Type: protocol.EventUISnapshot,
		Payload: mustMarshalRaw(protocol.UISnapshotPayload{
			WorkspaceID: workspaceID,
			Tasks:       taskRows,
			ActiveTurns: activeTurns,
			Runtimes:    runtimeRows,
			Agents:      agentRows,
			Issues:      issueRows,
			Projects:    projectRows,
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
// with seq > afterSeq for the task, ascending. The task must belong to the
// subscribing client's workspace — anything else returns no rows exactly
// like a pruned transcript, never an error (no existence leak). Validation
// errors on the frame itself return an error (the hub drops the frame).
func (h *Handler) handleUISubscribe(ctx context.Context, workspaceID, rawTaskID string, afterSeq int32) ([]json.RawMessage, error) {
	taskID, err := parseUUID(rawTaskID)
	if err != nil {
		return nil, err
	}
	if afterSeq < 0 {
		return nil, ErrInvalidAfterSeq
	}
	workspaceUUID, err := parseUUID(workspaceID)
	if err != nil {
		// A workspace-less socket gets no entity rows at all.
		return []json.RawMessage{}, nil
	}
	_, err = h.DB.GetTaskInWorkspace(ctx, db.GetTaskInWorkspaceParams{
		ID:          taskID,
		WorkspaceID: workspaceUUID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// "No such task" and "another workspace's task" are the same
		// "no rows" answer (design §3.6.4) — never an error, no leak.
		return []json.RawMessage{}, nil
	}
	if err != nil {
		return nil, err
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
