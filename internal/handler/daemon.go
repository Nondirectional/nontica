package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// DaemonRegister upserts one runtime row per (daemon_id, provider).
func (h *Handler) DaemonRegister(w http.ResponseWriter, r *http.Request) {
	var req protocol.DaemonRegisterRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	daemonID := strings.TrimSpace(req.DaemonID)
	if daemonID == "" {
		writeError(w, http.StatusBadRequest, "daemon_id is required")
		return
	}
	if len(req.Runtimes) == 0 {
		writeError(w, http.StatusBadRequest, "at least one runtime is required")
		return
	}

	// Validate the full request before changing any of its runtime rows.
	seen := make(map[string]bool, len(req.Runtimes))
	for i := range req.Runtimes {
		rt := &req.Runtimes[i]
		if rt.Provider == "" {
			rt.Provider = protocol.ProviderPi
		}
		if !protocol.ValidProvider(rt.Provider) || seen[rt.Provider] {
			writeError(w, http.StatusBadRequest, "unsupported or duplicate provider: "+rt.Provider)
			return
		}
		if rt.Provider == protocol.ProviderCodex && !slices.Contains(rt.Capabilities, protocol.CapabilityCodex) {
			writeError(w, http.StatusBadRequest, "codex runtime requires "+protocol.CapabilityCodex)
			return
		}
		seen[rt.Provider] = true
	}
	out := make([]protocol.RegisteredRuntime, 0, len(req.Runtimes))
	for _, rt := range req.Runtimes {
		provider := rt.Provider
		cliVersion := rt.CLIVersion
		if cliVersion == "" {
			cliVersion = req.CLIVersion
		}
		maxConcurrent := int32(rt.MaxConcurrentTasks)
		if maxConcurrent <= 0 {
			maxConcurrent = 4
		}

		row, err := h.DB.UpsertAgentRuntime(r.Context(), db.UpsertAgentRuntimeParams{
			DaemonID:   daemonID,
			Provider:   provider,
			DeviceName: pgtype.Text{String: req.DeviceName, Valid: req.DeviceName != ""},
			CliVersion: pgtype.Text{String: cliVersion, Valid: cliVersion != ""},
			// DaemonVersion 是 nontica 自身版本（12-09-release-version-foundation）。
			// 旧 daemon 不发该字段 → Valid=false → NULL，与「未知」语义一致。
			DaemonVersion:      pgtype.Text{String: req.DaemonVersion, Valid: req.DaemonVersion != ""},
			MaxConcurrentTasks: maxConcurrent,
			CodexAuto:          provider == protocol.ProviderCodex && slices.Contains(rt.Capabilities, protocol.CapabilityCodexSessions) && slices.Contains(rt.Capabilities, protocol.CapabilityCodexAuto),
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to register runtime")
			return
		}
		out = append(out, protocol.RegisteredRuntime{
			ID:                 uuidString(row.ID),
			Provider:           row.Provider,
			Status:             row.Status,
			DeviceName:         row.DeviceName.String,
			MaxConcurrentTasks: row.MaxConcurrentTasks,
		})
		h.notifyRuntimeUpsertedByID(r.Context(), row.ID)
	}

	writeJSON(w, http.StatusOK, protocol.DaemonRegisterResponse{Runtimes: out})
}

// DaemonHeartbeat refreshes last_seen_at and piggybacks pending cancellations.
// RuntimeGone tells the daemon to re-register after the row disappeared.
func (h *Handler) DaemonHeartbeat(w http.ResponseWriter, r *http.Request) {
	var req protocol.DaemonHeartbeatRequestPayload
	if !decodeJSON(w, r, &req) {
		return
	}
	runtimeID, err := parseUUID(req.RuntimeID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "runtime_id must be a UUID")
		return
	}

	capabilities := []string{protocol.ServerCapabilityRPCV1}
	ctx := r.Context()

	row, touchErr := h.DB.TouchRuntimeHeartbeat(ctx, runtimeID)
	if touchErr != nil {
		if errors.Is(touchErr, pgx.ErrNoRows) {
			writeJSON(w, http.StatusOK, protocol.DaemonHeartbeatAckPayload{
				RuntimeID:          req.RuntimeID,
				Status:             "gone",
				ServerCapabilities: capabilities,
				RuntimeGone:        true,
			})
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to record heartbeat")
		return
	}

	// Never acknowledge a failed write: the daemon retries pending snapshots
	// until an HTTP heartbeat accepts the exact list it sent.
	if req.ModelsChanged || len(req.Models) > 0 {
		if req.Models == nil {
			req.Models = []protocol.RuntimeModel{}
		}
		raw, marshalErr := json.Marshal(req.Models)
		if marshalErr != nil {
			writeError(w, http.StatusBadRequest, "invalid models")
			return
		}
		if updateErr := h.DB.UpdateRuntimeModels(ctx, db.UpdateRuntimeModelsParams{Models: raw, ID: row.ID}); updateErr != nil {
			slog.Warn("update runtime models", "err", updateErr, "runtime_id", req.RuntimeID)
			writeError(w, http.StatusInternalServerError, "failed to update runtime models")
			return
		}
		row.Models = raw
		h.notifyRuntimeUpserted(row)
	} else {
		h.notifyRuntimeHeartbeat(row)
	}

	cancelTaskIDs := make([]string, 0)
	ids, err := h.DB.ListCancelRequestedTaskIDsByRuntime(ctx, runtimeID)
	if err != nil {
		// The heartbeat still succeeded; cancellation polling on the daemon
		// side is the fallback, so this is not fatal.
		slog.Warn("list cancel-requested tasks", "err", err, "runtime_id", req.RuntimeID)
	} else {
		for _, id := range ids {
			cancelTaskIDs = append(cancelTaskIDs, uuidString(id))
		}
	}

	writeJSON(w, http.StatusOK, protocol.DaemonHeartbeatAckPayload{
		RuntimeID:          req.RuntimeID,
		Status:             "ok",
		ServerCapabilities: capabilities,
		CancelTaskIDs:      cancelTaskIDs,
		// 软提示（R3.3）：server 配置了 NONTICA_LATEST_DAEMON_VERSION 时随每次
		// 心跳回给 daemon，由 daemon 去重打升级提示。gone 分支不填：runtime 已
		// 删，提示升级无意义。
		LatestDaemonVersion: h.Cfg.LatestDaemonVersion,
	})
}

// RecoverRuntimeOrphans fails tasks that a previous daemon process left in
// flight on this runtime. The daemon calls it once after registering: anything
// still dispatched/running there cannot be running anywhere else, so failing it
// is what releases the concurrency slot and lets the retry path take over
// instead of waiting for the stale-heartbeat sweeper.
func (h *Handler) RecoverRuntimeOrphans(w http.ResponseWriter, r *http.Request) {
	runtimeID, ok := pathUUID(w, r, "runtime_id")
	if !ok {
		return
	}

	var req protocol.RecoverOrphansRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.DaemonID) == "" {
		writeError(w, http.StatusBadRequest, "daemon_id is required")
		return
	}

	ctx := r.Context()
	runtime, err := h.DB.GetAgentRuntime(ctx, runtimeID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "runtime not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load runtime")
		return
	}
	if runtime.DaemonID != req.DaemonID {
		writeError(w, http.StatusForbidden, "runtime is not registered to this daemon")
		return
	}

	failed, err := h.DB.FailActiveTasksForRuntime(ctx, runtimeID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to recover orphaned tasks")
		return
	}

	retried := 0
	for _, task := range failed {
		slog.Warn("recovered orphaned task",
			"task_id", uuidString(task.ID),
			"runtime_id", uuidString(task.RuntimeID),
			"attempt", task.Attempt,
			"max_attempts", task.MaxAttempts,
		)
		retry, retryErr := h.Svc.RetryFailedTask(ctx, task)
		if retryErr != nil {
			slog.Warn("enqueue orphan retry", "err", retryErr, "task_id", uuidString(task.ID))
			continue
		}
		if retry == nil {
			continue
		}
		retried++
		h.NotifyRetryQueued(ctx, *retry)
	}
	// Orphaned runs are terminal; let their issues and conversations reflect that.
	for _, task := range failed {
		h.advanceIssueAndNotify(ctx, task)
	}
	h.TouchConversationsForTasks(ctx, failed)

	writeJSON(w, http.StatusOK, protocol.RecoverOrphansResponse{Recovered: len(failed), Retried: retried})
}

// GetTaskStatus is the daemon's authoritative view for cancellation polling.
func (h *Handler) GetTaskStatus(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	ctx := r.Context()
	task, err := h.DB.GetTask(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}

	pending, err := h.DB.CountPendingSupplements(ctx, taskID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to count supplements")
		return
	}

	writeJSON(w, http.StatusOK, protocol.TaskStatusResponse{
		TaskID:             uuidString(task.ID),
		Status:             task.Status,
		CancelRequested:    task.CancelRequestedAt.Valid,
		SupplementsPending: pending,
	})
}

// ClaimTasks claims a batch of queued tasks for the daemon's runtimes.
//
// Runtime ids that do not belong to the daemon are silently dropped: the caller
// only learns about tasks it is actually allowed to run.
func (h *Handler) ClaimTasks(w http.ResponseWriter, r *http.Request) {
	var req protocol.ClaimTasksRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.DaemonID) == "" {
		writeError(w, http.StatusBadRequest, "daemon_id is required")
		return
	}
	if req.MaxTasks <= 0 {
		writeJSON(w, http.StatusOK, protocol.ClaimTasksResponse{Tasks: []protocol.ClaimedTask{}})
		return
	}

	ctx := r.Context()
	owned, err := h.DB.ListRuntimesByDaemon(ctx, req.DaemonID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load runtimes")
		return
	}
	allowed := make(map[string]struct{}, len(owned))
	for _, rt := range owned {
		// A downgraded daemon may still own a Codex row. Runtime ownership
		// alone does not imply that the claimant can execute its tasks.
		// On an open loopback human API, an unattended Pi process can submit
		// a task labelled api. Do not grant YOLO based on that label alone.
		if rt.Provider == protocol.ProviderPi || (rt.Provider == protocol.ProviderCodex && h.Cfg.HasSeparateCredentials() && slices.Contains(req.Capabilities, protocol.CapabilityCodex)) {
			allowed[uuidString(rt.ID)] = struct{}{}
		}
	}

	runtimeIDs := make([]string, 0, len(req.RuntimeIDs))
	for _, id := range req.RuntimeIDs {
		if _, ok := allowed[id]; ok {
			runtimeIDs = append(runtimeIDs, id)
		}
	}
	if len(runtimeIDs) == 0 {
		writeJSON(w, http.StatusOK, protocol.ClaimTasksResponse{Tasks: []protocol.ClaimedTask{}})
		return
	}

	tasks, claimErr := h.Svc.ClaimTasksWithCapabilities(ctx, runtimeIDs, req.MaxTasks, h.Cfg.RuntimeStaleSeconds,
		slices.Contains(req.Capabilities, protocol.CapabilityCodexSessions), slices.Contains(req.Capabilities, protocol.CapabilityCodexSkills), slices.Contains(req.Capabilities, protocol.CapabilityCodexAuto))
	if claimErr != nil {
		slog.Warn("claim partially failed", "err", claimErr, "claimed", len(tasks))
		if len(tasks) == 0 {
			writeError(w, http.StatusInternalServerError, "failed to claim tasks")
			return
		}
	}

	claimed, err := h.buildClaimedTasks(ctx, tasks)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build claim response")
		return
	}
	for i, task := range claimed {
		slog.Info("task transitioned", "task_id", task.ID, "runtime_id", task.RuntimeID, "status", task.Status)
		if i < len(tasks) {
			h.notifyTaskUpserted(newTaskResponse(tasks[i]))
		}
	}
	writeJSON(w, http.StatusOK, protocol.ClaimTasksResponse{Tasks: claimed})
}

// buildClaimedTasks uses the frozen Codex model or resolves the Pi model,
// applies thinking overrides, serializes the claim generation, and
// attaches the project-level instruction / context files (design §3.7): one
// batched query for every distinct project among the claimed tasks.
func (h *Handler) buildClaimedTasks(ctx context.Context, tasks []db.Task) ([]protocol.ClaimedTask, error) {
	agents := make(map[string]db.Agent, len(tasks))
	projects := make(map[string]db.Project, len(tasks))
	out := make([]protocol.ClaimedTask, 0, len(tasks))

	// Collect distinct project ids first so the claim path stays at one
	// project query regardless of batch size.
	projectIDs := make([]pgtype.UUID, 0, len(tasks))
	seen := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		if !task.ProjectID.Valid {
			continue
		}
		key := uuidString(task.ProjectID)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		projectIDs = append(projectIDs, task.ProjectID)
	}
	if len(projectIDs) > 0 {
		rows, err := h.DB.ListProjectsByIDs(ctx, projectIDs)
		if err != nil {
			return nil, err
		}
		for _, p := range rows {
			projects[uuidString(p.ID)] = p
		}
	}

	// Session-title candidates (12-11 §3.2): only the FIRST turn of a
	// conversation whose title is still pending can ask for a model title.
	// Two batched queries when any claimed task is a conversation turn, none
	// otherwise, so the claim path keeps one query per entity kind.
	conversationIDs := make([]pgtype.UUID, 0, len(tasks))
	seenConversations := make(map[string]struct{}, len(tasks))
	for _, task := range tasks {
		if !task.ConversationID.Valid {
			continue
		}
		idKey := uuidString(task.ConversationID)
		if _, dup := seenConversations[idKey]; dup {
			continue
		}
		seenConversations[idKey] = struct{}{}
		conversationIDs = append(conversationIDs, task.ConversationID)
	}
	// conv id → workspace id, only for pending conversations; conv id → its
	// first task id.
	pendingConversations := make(map[string]pgtype.UUID, len(conversationIDs))
	firstTaskOf := make(map[string]string, len(conversationIDs))
	if len(conversationIDs) > 0 {
		pending, err := h.DB.ListConversationsTitlePending(ctx, conversationIDs)
		if err != nil {
			return nil, err
		}
		if len(pending) > 0 {
			pendingIDs := make([]pgtype.UUID, 0, len(pending))
			for _, conv := range pending {
				pendingIDs = append(pendingIDs, conv.ID)
				pendingConversations[uuidString(conv.ID)] = conv.WorkspaceID
			}
			firstRows, err := h.DB.ListFirstTaskIDsByConversation(ctx, pendingIDs)
			if err != nil {
				return nil, err
			}
			for _, row := range firstRows {
				firstTaskOf[uuidString(row.ConversationID)] = uuidString(row.ID)
			}
		}
	}
	// Read each workspace at most once, even in batches containing both engines.
	workspaces := make(map[pgtype.UUID]db.Workspace)
	toolModelOf := func(wsID pgtype.UUID, provider string) (string, error) {
		ws, ok := workspaces[wsID]
		if !ok {
			var err error
			ws, err = h.DB.GetWorkspace(ctx, wsID)
			if err != nil {
				return "", err
			}
			workspaces[wsID] = ws
		}
		if provider == protocol.ProviderCodex {
			return ws.CodexToolModel.String, nil
		}
		return ws.ToolModel.String, nil
	}

	for _, task := range tasks {
		key := uuidString(task.AgentID)
		agent, ok := agents[key]
		if !ok {
			loaded, err := h.DB.GetAgent(ctx, task.AgentID)
			if err != nil {
				return nil, err
			}
			agent = loaded
			agents[key] = loaded
		}

		// A Nino switch cannot change a task already enqueued. Even a
		// blank selector is meaningful and belongs to the frozen engine.
		model, thinking := task.Model.String, task.ThinkingLevel.String
		var threadID, threadState string
		if task.Provider == protocol.ProviderCodex && task.ExecutionSessionID.Valid {
			owner, loadErr := h.DB.GetExecutionSession(ctx, task.ExecutionSessionID)
			if loadErr != nil {
				return nil, loadErr
			}
			if owner.Generation != task.SessionGeneration || owner.RuntimeID != task.RuntimeID || owner.Provider != task.Provider {
				return nil, errors.New("stale execution session")
			}
			threadID, threadState = owner.ThreadID.String, owner.ThreadState
		}

		var projectInstruction string
		var projectContextFiles []protocol.TaskContextFile
		if project, ok := projects[uuidString(task.ProjectID)]; ok {
			projectInstruction = project.Instruction
			projectContextFiles = decodeContextFiles(project.ContextFiles)
		}

		// Title generation (12-11 §3.2): first turn of a pending conversation
		// in a workspace that has a tool model. Everything else gets neither
		// field, and a second turn can never re-trigger it.
		toolModel := ""
		needsTitle := false
		if task.ConversationID.Valid {
			convKey := uuidString(task.ConversationID)
			if wsID, ok := pendingConversations[convKey]; ok && firstTaskOf[convKey] == uuidString(task.ID) {
				loadedModel, loadErr := toolModelOf(wsID, task.Provider)
				if loadErr != nil {
					// The title is optional: one unreadable workspace must not
					// fail the whole claim batch (every other task in it would
					// stay undispatched). This turn simply carries no title.
					slog.Warn("load workspace tool model", "err", loadErr,
						"workspace_id", uuidString(wsID), "task_id", uuidString(task.ID))
				} else {
					toolModel = loadedModel
					needsTitle = toolModel != ""
				}
			}
		}

		// (agent, issue) session pointer (12-03 §4.1): written only by terminal
		// reports, and this run just became the only active one on its
		// (issue, agent), so reading it off the pool is as good as inside the
		// claim transaction.
		issueSessionPath := ""
		if task.Provider == protocol.ProviderPi && task.IssueID.Valid {
			if ref, err := h.DB.GetIssueSessionRef(ctx, task.IssueID); err == nil {
				issueSessionPath = sessionRefLookup(ref, key)
			} else if !errors.Is(err, pgx.ErrNoRows) {
				return nil, err
			}
		}

		var skill *protocol.CodexSkill
		if len(task.CodexSkill) != 0 {
			if err := json.Unmarshal(task.CodexSkill, &skill); err != nil {
				return nil, err
			}
		}
		var snapshot protocol.CommandAgentSnapshot
		if task.Provider == protocol.ProviderPi {
			snapshot = agentMCPSnapshot(agent.Skills)
		}
		out = append(out, protocol.ClaimedTask{
			RunMCP:                   h.Cfg.HasSeparateCredentials() && task.ExecutionSessionID.Valid,
			SessionGeneration:        task.SessionGeneration,
			CodexThreadID:            threadID,
			CodexThreadState:         threadState,
			Provider:                 task.Provider,
			ID:                       uuidString(task.ID),
			AgentID:                  key,
			RuntimeID:                uuidString(task.RuntimeID),
			Status:                   task.Status,
			Priority:                 task.Priority,
			Prompt:                   task.Prompt,
			Cwd:                      task.Cwd,
			Model:                    model,
			ThinkingLevel:            thinking,
			AgentInstruction:         agent.Instruction.String,
			ProjectInstruction:       projectInstruction,
			ConversationID:           uuidString(task.ConversationID),
			WorkspaceID:              uuidString(task.WorkspaceID),
			ProjectID:                uuidString(task.ProjectID),
			Source:                   task.Source,
			ContextFiles:             decodeContextFiles(task.ContextFiles),
			ProjectContextFiles:      projectContextFiles,
			AgentSkills:              snapshot.Skills,
			AgentMCPServers:          snapshot.MCPServers,
			AgentMCPEnabled:          snapshot.MCPEnabled,
			AgentMCPInheritPi:        snapshot.MCPInheritPi,
			AgentExtensionsInheritPi: snapshot.ExtensionsInheritPi,
			AgentFollowupSuggestions: agent.FollowupSuggestions,
			CodexSkill:               skill,
			ToolModel:                toolModel,
			ConversationNeedsTitle:   needsTitle,
			IssueID:                  uuidString(task.IssueID),
			IssueSessionPath:         issueSessionPath,
			DispatchedAt:             timestamp(task.DispatchedAt),
		})
	}
	return out, nil
}

// sessionRefLookup reads one agent's session file name out of issue.session_ref
// (a JSON object keyed by agent id). Malformed JSON yields "" rather than a
// failed claim: a bad pointer must never block the queue.
func sessionRefLookup(ref []byte, agentID string) string {
	if len(ref) == 0 {
		return ""
	}
	var m map[string]string
	if err := json.Unmarshal(ref, &m); err != nil {
		return ""
	}
	return strings.TrimSpace(m[agentID])
}

// StartTask acknowledges a claim. runtime_id + dispatched_at form the claim
// generation: a mismatch means the task was reclaimed, so the daemon must drop
// it rather than run it twice.
func (h *Handler) StartTask(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	var req protocol.StartTaskRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	runtimeID, err := parseUUID(req.RuntimeID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "runtime_id must be a UUID")
		return
	}
	generation, err := time.Parse(time.RFC3339Nano, req.DispatchedAt)
	if err != nil || generation.Nanosecond()%1000 != 0 {
		writeError(w, http.StatusBadRequest, "dispatched_at must be a PostgreSQL claim timestamp")
		return
	}

	if !h.allowDaemonTaskInput(w, r, taskID) {
		return
	}
	task, err := h.DB.StartTaskForClaim(r.Context(), db.StartTaskForClaimParams{
		ID:           taskID,
		RuntimeID:    runtimeID,
		DispatchedAt: pgtype.Timestamptz{Time: generation.UTC(), Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		// The claim generation CAS can miss for two reasons: the task was
		// reclaimed, or it was cancelled before the daemon started it.
		current, getErr := h.DB.GetTask(r.Context(), taskID)
		if getErr == nil && current.CancelRequestedAt.Valid {
			writeError(w, http.StatusConflict, "task cancel requested")
			return
		}
		writeError(w, http.StatusConflict, "task claim is stale")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start task")
		return
	}
	slog.Info("task transitioned", "task_id", uuidString(task.ID), "status", task.Status)
	h.notifyTaskUpserted(newTaskResponse(task))
	writeJSON(w, http.StatusOK, newTaskResponse(task))
}

// ReportTaskMessages persists a batch of transcript entries.
func (h *Handler) ReportTaskMessages(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	// Transcript batches are the one large payload: a burst of tool output can
	// exceed the default 1MiB body limit.
	var req protocol.ReportTaskMessagesRequest
	if !decodeJSONLimit(w, r, &req, 32<<20) {
		return
	}
	if len(req.Messages) == 0 {
		writeJSON(w, http.StatusOK, protocol.ReportTaskMessagesResponse{Created: 0})
		return
	}

	taskUUID := uuid.UUID(taskID.Bytes)
	params := db.CreateTaskMessagesParams{
		TaskID:            taskID,
		Ids:               make([]pgtype.UUID, 0, len(req.Messages)),
		Seqs:              make([]int32, 0, len(req.Messages)),
		Types:             make([]string, 0, len(req.Messages)),
		Tools:             make([]string, 0, len(req.Messages)),
		CallIds:           make([]string, 0, len(req.Messages)),
		Contents:          make([]string, 0, len(req.Messages)),
		Inputs:            make([]string, 0, len(req.Messages)),
		Outputs:           make([]string, 0, len(req.Messages)),
		OutputTruncations: make([]string, 0, len(req.Messages)),
	}

	for _, msg := range req.Messages {
		var id uuid.UUID
		if msg.IdempotencyKey != "" {
			// Stable per (task, key): a retried batch dedupes on the primary key.
			id = uuid.NewSHA1(taskUUID, []byte(msg.IdempotencyKey))
		} else if generated, err := uuid.NewV7(); err == nil {
			id = generated
		} else {
			id = uuid.New()
		}

		params.Ids = append(params.Ids, pgtype.UUID{Bytes: id, Valid: true})
		params.Seqs = append(params.Seqs, msg.Seq)
		params.Types = append(params.Types, sanitizeText(msg.Type))
		params.Tools = append(params.Tools, sanitizeText(msg.Tool))
		params.CallIds = append(params.CallIds, sanitizeText(msg.CallID))
		params.Contents = append(params.Contents, sanitizeText(msg.Content))
		params.Inputs = append(params.Inputs, sanitizeText(string(msg.Input)))
		params.Outputs = append(params.Outputs, sanitizeText(msg.Output))
		params.OutputTruncations = append(params.OutputTruncations, truncationFlag(msg.OutputTruncated))
	}

	rows, err := h.DB.CreateTaskMessages(r.Context(), params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store task messages")
		return
	}
	// ON CONFLICT DO NOTHING: a replayed batch inserts nothing, so only
	// genuinely new rows are broadcast and counted.
	if len(rows) > 0 {
		msgs := make([]messageResponse, 0, len(rows))
		for _, row := range rows {
			msgs = append(msgs, newMessageResponse(row))
		}
		task, err := h.DB.GetTask(r.Context(), taskID)
		workspaceID := ""
		if err == nil {
			workspaceID = uuidString(task.WorkspaceID)
		} else {
			// The batch belongs to a live task; a missing row here means it was
			// cascade-deleted mid-report. No workspace, no targeted push — but
			// the insert already happened, so fall back to a global broadcast
			// rather than dropping freshly committed transcript rows.
			slog.Warn("workspace lookup for message push failed; broadcasting globally",
				"err", err, "task_id", uuidString(taskID))
			workspaceID = uuid.Nil.String()
		}
		h.Notifier.NotifyTaskMessages(workspaceID, uuidString(taskID), msgs)
	}
	writeJSON(w, http.StatusOK, protocol.ReportTaskMessagesResponse{Created: int64(len(rows))})
}

// CompleteTask records a successful run. A report for an already-terminal task
// is an idempotent replay and returns 200 with the current row.
func (h *Handler) CompleteTask(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	var req protocol.TaskCompleteRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !h.applyThreadCheckpoint(w, r, taskID, req.CodexThread, true) {
		return
	}

	result, err := json.Marshal(protocol.TaskResult{
		Output:    sanitizeText(req.Output),
		SessionID: req.SessionID,
		WorkDir:   req.WorkDir,
		Usage:     req.Usage,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to encode result")
		return
	}

	// Issue runs complete transactionally (task CAS + run_result comment +
	// session_ref + issue terminal rule, service.CompleteIssueRun); plain
	// tasks and conversation turns take the same path and skip the issue
	// parts. Either way the issue already advanced when the call returns.
	task, transitioned, err := h.Svc.CompleteIssueRun(r.Context(), taskID, service.CompleteIssueRunInput{
		Result:      result,
		SessionID:   req.SessionID,
		SessionFile: filepath.Base(strings.TrimSpace(req.SessionFile)),
		WorkDir:     req.WorkDir,
	})
	if errors.Is(err, service.ErrTaskNotFound) {
		h.respondTerminalTask(w, r, taskID, "task is not running")
		return
	}
	if err != nil {
		slog.Warn("complete task", "err", err, "task_id", uuidString(taskID))
		writeError(w, http.StatusInternalServerError, "failed to complete task")
		return
	}
	if !transitioned {
		h.respondTerminalTask(w, r, taskID, "task is not running")
		return
	}
	slog.Info("task transitioned", "task_id", uuidString(task.ID), "status", task.Status)
	// The issue row advanced inside the same transaction; the fallback comment
	// append is idempotent (unique index per source task).
	h.advanceIssueAndNotify(r.Context(), task)
	h.touchConversationByTask(r.Context(), task)
	h.notifyTaskUpserted(newTaskResponse(task))
	writeJSON(w, http.StatusOK, newTaskResponse(task))
}

// FailTask records a failure and, for retryable reasons with attempts left,
// enqueues a child task in the same transaction.
func (h *Handler) FailTask(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	var req protocol.TaskFailRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if !h.applyThreadCheckpoint(w, r, taskID, req.CodexThread, true) {
		return
	}

	// A failed attempt still burned tokens: persist its usage so the UI can
	// show what a 429 / timeout cost. Only the usage (plus session / work_dir)
	// goes into result — a failure has no output.
	var result []byte
	if len(req.Usage) > 0 {
		encoded, encErr := json.Marshal(protocol.TaskResult{
			SessionID: req.SessionID,
			WorkDir:   req.WorkDir,
			Usage:     req.Usage,
		})
		if encErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to encode result")
			return
		}
		result = encoded
	}

	ctx := r.Context()
	task, transitioned, retry, err := h.Svc.FailTaskWithRetry(ctx, taskID, service.FailTaskInput{
		Error:         sanitizeText(req.Error),
		FailureReason: req.FailureReason,
		SessionID:     req.SessionID,
		SessionFile:   filepath.Base(strings.TrimSpace(req.SessionFile)),
		WorkDir:       req.WorkDir,
		Result:        result,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to fail task")
		return
	}
	if !transitioned {
		if isTerminalStatus(task.Status) {
			writeJSON(w, http.StatusOK, newTaskResponse(task))
			return
		}
		writeError(w, http.StatusInternalServerError, "task is not running")
		return
	}

	slog.Info("task transitioned", "task_id", uuidString(task.ID), "status", task.Status, "failure_reason", task.FailureReason.String)
	// The issue row advanced in the same transaction as the failure
	// (FailTaskWithRetry); only the push is left to do here.
	h.notifyIssueChangedByTask(ctx, task)
	h.touchConversationByTask(ctx, task)
	h.notifyTaskUpserted(newTaskResponse(task))
	if retry != nil {
		h.notifyTaskUpserted(newTaskResponse(*retry))
		h.NotifyRetryQueued(ctx, *retry)
	}

	writeJSON(w, http.StatusOK, newTaskResponse(task))
}

// AckTaskCancelled marks a task cancelled once the daemon confirms its process
// is gone. A repeat ack for an already-cancelled task is idempotent.
func (h *Handler) AckTaskCancelled(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	var req protocol.TaskCancelAckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return
	}
	if !h.applyThreadCheckpoint(w, r, taskID, req.CodexThread, true) {
		return
	}

	ctx := r.Context()

	// Partial output the daemon salvaged before the kill (12-03 §3.2): stored
	// as the task result so the run_cancelled comment can quote it.
	var result []byte
	if strings.TrimSpace(req.Output) != "" {
		encoded, encErr := json.Marshal(protocol.TaskResult{Output: sanitizeText(req.Output)})
		if encErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to encode result")
			return
		}
		result = encoded
	}
	task, err := h.DB.MarkTaskCancelled(ctx, db.MarkTaskCancelledParams{ID: taskID, Result: result})
	if errors.Is(err, pgx.ErrNoRows) {
		// The transition missed because the task already finished (a race with
		// completion/failure, or a replayed ack) or because it was never
		// cancelled. Only the latter is a real conflict: a 409 for a terminal
		// task would park a delivered outbox record forever.
		current, getErr := h.DB.GetTask(ctx, taskID)
		if errors.Is(getErr, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if getErr != nil {
			writeError(w, http.StatusInternalServerError, "failed to load task")
			return
		}
		if isTerminalStatus(current.Status) || current.CancelRequestedAt.Valid {
			slog.Info("task cancel ack is idempotent", "task_id", uuidString(current.ID), "status", current.Status)
			writeJSON(w, http.StatusOK, newTaskResponse(current))
			return
		}
		writeError(w, http.StatusConflict, "task is not awaiting cancellation")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to cancel task")
		return
	}
	slog.Info("task transitioned", "task_id", uuidString(task.ID), "status", task.Status)

	// Anything still pending can no longer be delivered to a finished pi run.
	if _, err := h.DB.RejectPendingSupplementsForTask(ctx, taskID); err != nil {
		slog.Warn("reject pending supplements", "err", err, "task_id", uuidString(taskID))
	}
	h.recordIssueSessionFile(ctx, task, req.SessionFile)
	h.advanceIssueAndNotify(ctx, task)
	h.touchConversationByTask(ctx, task)
	h.notifyTaskUpserted(newTaskResponse(task))
	writeJSON(w, http.StatusOK, newTaskResponse(task))
}

// ClaimTaskSupplements delivers pending steering messages to the daemon.
func (h *Handler) ClaimTaskSupplements(w http.ResponseWriter, r *http.Request) {
	taskID, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}

	if !h.allowDaemonTaskInput(w, r, taskID) {
		return
	}
	supplements, err := h.DB.ClaimPendingSupplements(r.Context(), taskID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to claim supplements")
		return
	}
	out := make([]protocol.Supplement, 0, len(supplements))
	for _, s := range supplements {
		out = append(out, protocol.Supplement{ID: uuidString(s.ID), Message: s.Message})
	}
	writeJSON(w, http.StatusOK, protocol.SupplementsResponse{Supplements: out})
}

// AckTaskSupplement records whether a steering message reached pi.
func (h *Handler) AckTaskSupplement(w http.ResponseWriter, r *http.Request) {
	supplementID, ok := pathUUID(w, r, "sid")
	if !ok {
		return
	}

	var req protocol.AckSupplementRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	if req.Status != "delivered" && req.Status != "rejected" {
		writeError(w, http.StatusBadRequest, "status must be delivered or rejected")
		return
	}

	supplement, err := h.DB.AckSupplement(r.Context(), db.AckSupplementParams{
		Status: req.Status,
		ID:     supplementID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "supplement not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to ack supplement")
		return
	}
	writeJSON(w, http.StatusOK, newSupplementResponse(supplement))
}

// respondTerminalTask answers a stale terminal report: 200 + the current row
// when the task is already finished, 500 otherwise (the daemon should retry).
func (h *Handler) respondTerminalTask(w http.ResponseWriter, r *http.Request, taskID pgtype.UUID, message string) {
	current, err := h.DB.GetTask(r.Context(), taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if isTerminalStatus(current.Status) {
		writeJSON(w, http.StatusOK, newTaskResponse(current))
		return
	}
	writeError(w, http.StatusInternalServerError, message)
}

// sanitizeText removes NUL bytes: PostgreSQL text/jsonb rejects them and a
// single NUL would fail the whole batched insert.
func sanitizeText(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

// truncationFlag renders the tri-state output_truncated as text so the SQL can
// NULLIF it back into NULL (false must stay distinguishable from unmeasured).
func truncationFlag(v *bool) string {
	if v == nil {
		return ""
	}
	if *v {
		return "true"
	}
	return "false"
}

// A running task or dispatched claim may outlive an authenticated server
// restart. Do not deliver additional input after a credential downgrade.
func (h *Handler) allowDaemonTaskInput(w http.ResponseWriter, r *http.Request, id pgtype.UUID) bool {
	if h.Cfg.HasSeparateCredentials() {
		return true
	}
	task, err := h.DB.GetTask(r.Context(), id)
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to verify task provider")
		return false
	}
	return h.allowTaskInput(w, task)
}

func (h *Handler) allowTaskInput(w http.ResponseWriter, task db.Task) bool {
	if task.Provider == protocol.ProviderCodex && !h.Cfg.HasSeparateCredentials() {
		writeError(w, http.StatusForbidden, "Codex requires separate human and daemon credentials")
		return false
	}
	return true
}
