package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/daemonws"
	"nontica/internal/protocol"
	"nontica/internal/uiws"
	db "nontica/pkg/db/generated"
)

// Notifier decouples HTTP handlers from the WebSocket hubs. The daemon-side
// methods wake pollers; the UI-side methods push committed state to human
// clients. UI notifications are best-effort: a failure is logged and never
// changes the HTTP response.
//
// Since 11-29-workspace-project the entity frames (task / messages / agent /
// issue) are workspace-scoped: only subscribers of the owning workspace see
// them. Runtime and workspace / project frames are broadcast globally
// (design §3.6): runtimes are server-wide, and the workspace / project lists
// are cross-workspace metadata every switcher needs.
type Notifier interface {
	NotifyTaskAvailable(runtimeID, taskID string)
	NotifyTaskCancelled(taskID, runtimeID string)
	NotifyTaskSupplement(taskID, runtimeID string)
	// RequestCommands asks a daemon to probe pi's command catalog
	// (12-13-composer-slash-commands). An empty runtimeID means "any online
	// daemon": the agent is unbound or its runtime is offline.
	RequestCommands(runtimeID string, payload protocol.DaemonRequestCommandsPayload)

	NotifyTaskUpserted(workspaceID string, task taskResponse)
	NotifyTaskMessages(workspaceID, taskID string, msgs []messageResponse)
	NotifyRuntimeUpserted(rt runtimeResponse)
	NotifyAgentUpserted(workspaceID string, a agentResponse)
	NotifyAgentDeleted(workspaceID, id string)
	NotifyIssueUpserted(workspaceID string, issue issueResponse)
	NotifyIssueDeleted(workspaceID, id string)
	NotifyIssueComment(workspaceID, issueID string, comment commentResponse)
	NotifyConversationUpserted(workspaceID string, c conversationResponse)
	NotifyFollowupSuggestions(workspaceID, taskID string, suggestions []protocol.FollowupSuggestion)
	NotifyContextUsage(workspaceID string, payload protocol.UIContextUsagePayload)
	// NotifyCommands broadcasts the stored pi command catalog for one
	// (agent, project) pair.
	NotifyCommands(workspaceID string, payload protocol.UICommandsPayload)
	NotifyWorkspaceUpserted(ws workspaceResponse)
	NotifyWorkspaceDeleted(id string)
	NotifyProjectUpserted(p projectResponse)
	NotifyProjectDeleted(id, workspaceID string)
}

type noopNotifier struct{}

func (noopNotifier) NotifyTaskAvailable(string, string)                      {}
func (noopNotifier) NotifyTaskCancelled(string, string)                      {}
func (noopNotifier) NotifyTaskSupplement(string, string)                     {}
func (noopNotifier) NotifyTaskUpserted(string, taskResponse)                 {}
func (noopNotifier) NotifyTaskMessages(string, string, []messageResponse)    {}
func (noopNotifier) NotifyRuntimeUpserted(runtimeResponse)                   {}
func (noopNotifier) NotifyAgentUpserted(string, agentResponse)               {}
func (noopNotifier) NotifyAgentDeleted(string, string)                       {}
func (noopNotifier) NotifyIssueUpserted(string, issueResponse)               {}
func (noopNotifier) NotifyIssueDeleted(string, string)                       {}
func (noopNotifier) NotifyIssueComment(string, string, commentResponse)      {}
func (noopNotifier) NotifyConversationUpserted(string, conversationResponse) {}
func (noopNotifier) NotifyWorkspaceUpserted(workspaceResponse)               {}
func (noopNotifier) NotifyWorkspaceDeleted(string)                           {}
func (noopNotifier) NotifyProjectUpserted(projectResponse)                   {}
func (noopNotifier) NotifyProjectDeleted(string, string)                     {}
func (noopNotifier) NotifyFollowupSuggestions(string, string, []protocol.FollowupSuggestion) {
}

func (noopNotifier) NotifyContextUsage(string, protocol.UIContextUsagePayload) {}

func (noopNotifier) RequestCommands(string, protocol.DaemonRequestCommandsPayload) {}
func (noopNotifier) NotifyCommands(string, protocol.UICommandsPayload)             {}

func orNoop(n Notifier) Notifier {
	if n == nil {
		return noopNotifier{}
	}
	return n
}

// notifyRuntime wakes one runtime that work may be waiting. An empty runtime ID
// means the task is not bound to a runtime yet: every online runtime is woken
// so any of them can claim it.
func (h *Handler) notifyRuntime(runtimeID, taskID string) {
	if runtimeID == "" {
		return
	}
	slog.Debug("wake runtime", "runtime_id", runtimeID, "task_id", taskID)
	h.Notifier.NotifyTaskAvailable(runtimeID, taskID)
}

// NotifyRetryQueued wakes the runtime that can serve a retry enqueued outside
// an HTTP request (the runtime sweeper). agentID is the retried task's agent;
// an unbound agent falls back to every online runtime.
func (h *Handler) NotifyRetryQueued(ctx context.Context, agentID pgtype.UUID, taskID string) {
	agentRuntimeID := ""
	if agentID.Valid {
		agent, err := h.DB.GetAgent(ctx, agentID)
		switch {
		case err == nil:
			agentRuntimeID = uuidString(agent.RuntimeID)
		case !errors.Is(err, pgx.ErrNoRows):
			slog.Warn("load agent for retry wake-up", "err", err, "agent_id", uuidString(agentID))
		}
	}
	h.notifyTaskQueued(ctx, agentRuntimeID, taskID)
}

// notifyTaskQueued wakes the runtime that can serve a freshly queued task,
// falling back to every online runtime for unbound agents.
func (h *Handler) notifyTaskQueued(ctx context.Context, agentRuntimeID, taskID string) {
	if agentRuntimeID != "" {
		h.notifyRuntime(agentRuntimeID, taskID)
		return
	}
	runtimes, err := h.DB.ListAgentRuntimes(ctx)
	if err != nil {
		slog.Warn("list runtimes for wake-up", "err", err)
		return
	}
	for _, rt := range runtimes {
		if rt.Status == "online" {
			h.notifyRuntime(uuidString(rt.ID), taskID)
		}
	}
}

// --- UI-side pushes (best-effort, after commit) ------------------------------
//
// Entity rows carry their workspace_id; every helper below routes the frame
// to that workspace's subscribers only. Callers pass the row's workspace id —
// task / issue / agent responses all carry it as WorkspaceID.

// notifyTaskUpserted broadcasts a task row change to the task's workspace.
func (h *Handler) notifyTaskUpserted(task taskResponse) {
	h.Notifier.NotifyTaskUpserted(task.WorkspaceID, task)
}

// notifyTaskUpsertedByID reloads one task and broadcasts it. DB errors are
// logged and swallowed: the push is best-effort and must never break the
// request that just committed the change.
func (h *Handler) notifyTaskUpsertedByID(ctx context.Context, id pgtype.UUID) {
	task, err := h.DB.GetTask(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("reload task for ui push", "err", err, "task_id", uuidString(id))
		}
		return
	}
	h.notifyTaskUpserted(newTaskResponse(task))
}

// runtimeHeartbeatPushInterval bounds how often an unchanged runtime is
// re-pushed on heartbeat. Status flips are pushed immediately; a steady
// online row otherwise refreshes last_seen_at in the UI at this cadence
// instead of once per heartbeat (every few seconds for every client).
//
// This interval must stay well below the runtime stale threshold
// (RUNTIME_STALE_SECONDS, default 150s): a runtime that comes back online
// is pushed at once by the status flip, but a client that connected while it
// was stale sees the refreshed row only on the next throttled push.
const runtimeHeartbeatPushInterval = 30 * time.Second

// notifyRuntimeHeartbeat pushes a runtime touched by a heartbeat (HTTP or
// WS). The row is pushed at once when its status changed since the last push
// (offline → online is the case the UI cares about) and otherwise at most
// every runtimeHeartbeatPushInterval, so heartbeats do not become a steady
// broadcast stream. The throttle lives on the Handler so both heartbeat
// paths share it; a zero-value Handler initialises it lazily.
func (h *Handler) notifyRuntimeHeartbeat(rt db.AgentRuntime) {
	h.notifyRuntimeThrottled(rt, false)
}

// notifyRuntimeUpserted broadcasts a runtime frame immediately and resets the
// heartbeat throttle for that runtime, so a heartbeat that follows right
// after does not repeat the frame.
func (h *Handler) notifyRuntimeUpserted(rt db.AgentRuntime) {
	h.notifyRuntimeThrottled(rt, true)
}

func (h *Handler) notifyRuntimeThrottled(rt db.AgentRuntime, force bool) {
	h.runtimePushMu.Lock()
	if h.runtimePush == nil {
		h.runtimePush = make(map[pgtype.UUID]runtimePushState)
	}
	prev, seen := h.runtimePush[rt.ID]
	due := force || !seen || prev.status != rt.Status || time.Since(prev.at) >= runtimeHeartbeatPushInterval
	if due {
		h.runtimePush[rt.ID] = runtimePushState{status: rt.Status, at: time.Now()}
	}
	h.runtimePushMu.Unlock()

	if due {
		h.Notifier.NotifyRuntimeUpserted(newRuntimeResponse(rt))
	}
}

// notifyRuntimeUpsertedByID reloads one runtime and broadcasts it.
func (h *Handler) notifyRuntimeUpsertedByID(ctx context.Context, id pgtype.UUID) {
	rt, err := h.DB.GetAgentRuntime(ctx, id)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			slog.Warn("reload runtime for ui push", "err", err, "runtime_id", uuidString(id))
		}
		return
	}
	h.Notifier.NotifyRuntimeUpserted(newRuntimeResponse(rt))
}

// AdvanceIssuesForTasks applies the terminal issue rule to each task's issue
// and pushes the fresh rows. For background paths (the sweeper) that fail
// tasks with single statements, outside FailTaskWithRetry's transaction.
func (h *Handler) AdvanceIssuesForTasks(ctx context.Context, tasks []db.Task) {
	for _, t := range tasks {
		h.advanceIssueAndNotify(ctx, t)
	}
}

// TouchConversationsForTasks bumps updated_at + broadcasts ui:conversation for
// every conversation turn in the list (terminal transitions reached outside
// the daemon report path: runtime sweeper, RecoverOrphans). Plain tasks are
// skipped; failures only log.
func (h *Handler) TouchConversationsForTasks(ctx context.Context, tasks []db.Task) {
	for _, t := range tasks {
		h.touchConversationByTask(ctx, t)
	}
}

// NotifyTasksChanged broadcasts the named task rows (reloaded fresh) to every
// UI client. Missing ids are skipped. Called by the runtime sweeper, which
// only knows ids; callers already holding a fresh row use notifyTaskUpserted.
func (h *Handler) NotifyTasksChanged(ctx context.Context, ids ...pgtype.UUID) {
	if h.UIHub == nil || len(ids) == 0 {
		return
	}
	for _, id := range ids {
		if !id.Valid {
			continue
		}
		h.notifyTaskUpsertedByID(ctx, id)
	}
}

// NotifyRuntimesChanged broadcasts the named runtime rows (reloaded fresh) to
// every UI client. Missing ids are skipped.
func (h *Handler) NotifyRuntimesChanged(ctx context.Context, ids ...pgtype.UUID) {
	if h.UIHub == nil || len(ids) == 0 {
		return
	}
	for _, id := range ids {
		if !id.Valid {
			continue
		}
		h.notifyRuntimeUpsertedByID(ctx, id)
	}
}

// HubNotifier fans notifications out to both WebSocket hubs: daemon wake-ups
// go to the daemon hub, committed-state frames go to the UI hub. The hubs
// never reference each other (design §2.6); this adapter is the only place
// that knows about both. Either hub may be nil, then that side stays silent.
type HubNotifier struct {
	daemon *daemonws.Hub
	ui     *uiws.Hub
}

// NewHubNotifier wires the two hubs into one Notifier.
func NewHubNotifier(daemon *daemonws.Hub, ui *uiws.Hub) *HubNotifier {
	return &HubNotifier{daemon: daemon, ui: ui}
}

func (n *HubNotifier) NotifyTaskAvailable(runtimeID, taskID string) {
	if n.daemon != nil {
		n.daemon.NotifyTaskAvailable(runtimeID, taskID)
	}
}

func (n *HubNotifier) NotifyTaskCancelled(taskID, runtimeID string) {
	if n.daemon != nil {
		n.daemon.NotifyTaskCancelled(taskID, runtimeID)
	}
}

func (n *HubNotifier) NotifyTaskSupplement(taskID, runtimeID string) {
	if n.daemon != nil {
		n.daemon.NotifyTaskSupplement(taskID, runtimeID)
	}
}

// RequestCommands asks the daemon watching runtimeID (every connected daemon
// when runtimeID is empty) to probe its command catalog. Best-effort: the
// datagram is a hint, and the desktop falls back to its cached catalog when no
// answer arrives.
func (n *HubNotifier) RequestCommands(runtimeID string, payload protocol.DaemonRequestCommandsPayload) {
	if n.daemon == nil {
		return
	}
	n.daemon.NotifyRequestCommands(runtimeID, payload)
}

func (n *HubNotifier) NotifyTaskUpserted(workspaceID string, task taskResponse) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUITask, task); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

func (n *HubNotifier) NotifyTaskMessages(workspaceID, taskID string, msgs []messageResponse) {
	if n.ui == nil || len(msgs) == 0 {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIMessages, protocol.UIMessagesPayload{
		TaskID:   taskID,
		Messages: rawMessages(msgs),
	}); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

func (n *HubNotifier) NotifyRuntimeUpserted(rt runtimeResponse) {
	if n.ui == nil {
		return
	}
	// Runtimes are server-wide (W3): every subscriber sees every runtime.
	if frame, ok := uiFrame(protocol.EventUIRuntime, rt); ok {
		n.ui.Broadcast(frame)
	}
}

func (n *HubNotifier) NotifyAgentUpserted(workspaceID string, a agentResponse) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIAgent, a); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

func (n *HubNotifier) NotifyAgentDeleted(workspaceID, id string) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIAgentDel, protocol.AgentDeletedPayload{ID: id}); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

func (n *HubNotifier) NotifyIssueUpserted(workspaceID string, issue issueResponse) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIIssue, issue); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

// NotifyIssueComment pushes one timeline row (12-03-issue-as-thread). The
// payload is the protocol struct, never the bare DTO, so the frame shape is
// pinned by the hub test.
func (n *HubNotifier) NotifyIssueComment(workspaceID, issueID string, comment commentResponse) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIComment, protocol.UICommentPayload{
		WorkspaceID: workspaceID,
		IssueID:     issueID,
		Comment:     mustMarshalRaw(comment),
	}); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

func (n *HubNotifier) NotifyIssueDeleted(workspaceID, id string) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIIssueDel, protocol.IssueDeletedPayload{ID: id}); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

func (n *HubNotifier) NotifyConversationUpserted(workspaceID string, c conversationResponse) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIConversation, protocol.UIConversationPayload{
		Conversation: mustMarshalRaw(c),
	}); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

// NotifyFollowupSuggestions pushes the suggestions generated for one completed
// conversation turn to the turn's workspace; called after the storing UPDATE
// committed so a client that refetches on receipt sees them in replay too.
func (n *HubNotifier) NotifyFollowupSuggestions(workspaceID, taskID string, suggestions []protocol.FollowupSuggestion) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIFollowupSuggestions, protocol.UIFollowupSuggestionsPayload{
		TaskID:              taskID,
		FollowupSuggestions: suggestions,
	}); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

// NotifyContextUsage pushes one stored context-window sample to the owning
// workspace (12-13-context-usage-ring). Percent is not part of the frame: the
// renderer derives it from tokens / context_window so every surface rounds the
// same way.
func (n *HubNotifier) NotifyContextUsage(workspaceID string, payload protocol.UIContextUsagePayload) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIContextUsage, payload); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

// NotifyCommands pushes one stored command catalog to the owning workspace
// (12-13-composer-slash-commands). The payload is the protocol envelope struct,
// never the bare REST DTO: shared/protocol.ts mirrors it field by field and
// TestNotifyCommandsFrameShape pins the wire shape.
func (n *HubNotifier) NotifyCommands(workspaceID string, payload protocol.UICommandsPayload) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUICommands, payload); ok {
		n.ui.BroadcastToWorkspace(workspaceID, frame)
	}
}

func (n *HubNotifier) NotifyWorkspaceUpserted(ws workspaceResponse) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIWorkspace, protocol.UIWorkspacePayload{Workspace: mustMarshalRaw(ws)}); ok {
		n.ui.Broadcast(frame)
	}
}

func (n *HubNotifier) NotifyWorkspaceDeleted(id string) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIWorkspaceDel, protocol.UIWorkspaceDeletedPayload{ID: id}); ok {
		n.ui.Broadcast(frame)
	}
}

func (n *HubNotifier) NotifyProjectUpserted(p projectResponse) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIProject, protocol.UIProjectPayload{Project: mustMarshalRaw(p)}); ok {
		n.ui.Broadcast(frame)
	}
}

func (n *HubNotifier) NotifyProjectDeleted(id, workspaceID string) {
	if n.ui == nil {
		return
	}
	if frame, ok := uiFrame(protocol.EventUIProjectDel, protocol.UIProjectDeletedPayload{ID: id, WorkspaceID: workspaceID}); ok {
		n.ui.Broadcast(frame)
	}
}

// rawMessages pre-encodes DTOs so a broadcast frame carries them as
// json.RawMessage, matching the snapshot payload shape.
func rawMessages(msgs []messageResponse) []json.RawMessage {
	out := make([]json.RawMessage, 0, len(msgs))
	for _, m := range msgs {
		raw, err := json.Marshal(m)
		if err != nil {
			continue
		}
		out = append(out, raw)
	}
	return out
}

// uiFrame marshals a typed payload into the ui:* envelope for the hub.
func uiFrame(msgType string, payload any) (protocol.Message, bool) {
	raw, err := json.Marshal(payload)
	if err != nil {
		slog.Debug("marshal ui payload", "err", err, "type", msgType)
		return protocol.Message{}, false
	}
	return protocol.Message{Type: msgType, Payload: raw}, true
}
