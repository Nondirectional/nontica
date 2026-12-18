package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/config"
	"nontica/internal/handler"
	db "nontica/pkg/db/generated"
)

const (
	// runtimeSweepInterval matches the heartbeat freshness window's order of
	// magnitude: offline detection lands a tick or two after the last beat.
	runtimeSweepInterval = 30 * time.Second
	// offlineTaskFailBatchSize bounds in-flight tasks failed per tick so a large
	// backlog cannot monopolise the sweeper.
	offlineTaskFailBatchSize = 500
	// dispatchedStaleSecs is how long a claimed task may sit in 'dispatched'
	// before it counts as orphaned. The daemon starts a task within seconds of
	// claiming it, so five minutes only catches lost claim responses and dead
	// daemons.
	dispatchedStaleSecs = 300
)

// startRuntimeSweeper periodically marks runtimes whose heartbeats stopped as
// offline and fails tasks whose runtime has stayed offline past the reconnect
// grace. Both stages run every tick: the offline transition happens once, but
// the grace usually expires many ticks later.
func startRuntimeSweeper(ctx context.Context, h *handler.Handler, cfg config.Config) {
	defer slog.Info("runtime sweeper stopped")

	ticker := time.NewTicker(runtimeSweepInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			sweepStaleRuntimes(ctx, h, cfg)
			sweepOfflineRuntimeTasks(ctx, h, cfg)
			sweepStaleActiveTasks(ctx, h, cfg)
		}
	}
}

// sweepStaleRuntimes flips online runtimes whose last heartbeat is older than
// the stale window to offline. The transition is what arms the task-failure
// stage below; it is never reverted here (a heartbeat sets it back online).
func sweepStaleRuntimes(ctx context.Context, h *handler.Handler, cfg config.Config) {
	stale, err := h.DB.MarkStaleRuntimesOffline(ctx, cfg.RuntimeStaleSeconds)
	if err != nil {
		slog.Warn("runtime sweeper: mark stale runtimes offline", "err", err)
		return
	}
	if len(stale) > 0 {
		h.NotifyRuntimesChanged(ctx, runtimeIDs(stale)...)
	}
	for _, rt := range stale {
		slog.Warn("runtime sweeper: runtime went offline",
			"runtime_id", uuidText(rt.ID),
			"daemon_id", rt.DaemonID,
			"provider", rt.Provider,
		)
	}
}

// sweepOfflineRuntimeTasks fails in-flight tasks whose runtime has been offline
// beyond the reconnect grace, then queues the same retry the daemon-reported
// failure path would have queued.
//
// FailTasksForOfflineRuntimes performs the failure transition itself, so
// FailTaskWithRetry would be a no-op here (the row is already terminal).
// RetryFailedTask applies the same whitelist and attempt budget instead, and
// the new child is unbound (runtime_id NULL), so the wake-up fans out to the
// agent's runtime or every online runtime.
func sweepOfflineRuntimeTasks(ctx context.Context, h *handler.Handler, cfg config.Config) {
	failed, err := h.DB.FailTasksForOfflineRuntimes(ctx, db.FailTasksForOfflineRuntimesParams{
		ReconnectGraceSecs: cfg.RuntimeReconnectGraceSeconds,
		MaxPerTick:         offlineTaskFailBatchSize,
	})
	if err != nil {
		slog.Warn("runtime sweeper: fail tasks for offline runtimes", "err", err)
		return
	}
	if len(failed) > 0 {
		h.NotifyTasksChanged(ctx, taskIDs(failed)...)
		// Resolve retries before advancing the Issue or pausing its opt-in.
		requeueFailedTasks(ctx, h, failed)
		h.AdvanceIssuesForTasks(ctx, failed)
		h.TouchConversationsForTasks(ctx, failed)
	}

}

// sweepStaleActiveTasks reclaims tasks no daemon can still be running: a claim
// whose response was lost, a daemon killed between claim and start, or a run
// whose runtime stopped heartbeating. The query only touches tasks whose
// runtime is offline or stale, so a healthy long-running task is never
// reclaimed; running_stale_secs therefore measures how long after the daemon
// died the task is collected, not how long a task may run.
func sweepStaleActiveTasks(ctx context.Context, h *handler.Handler, cfg config.Config) {
	failed, err := h.DB.ReclaimStaleActiveTasks(ctx, db.ReclaimStaleActiveTasksParams{
		DispatchedStaleSecs: dispatchedStaleSecs,
		RunningStaleSecs:    cfg.RunningStaleSeconds,
		StaleSecs:           cfg.RuntimeStaleSeconds,
		MaxPerTick:          offlineTaskFailBatchSize,
	})
	if err != nil {
		slog.Warn("runtime sweeper: reclaim stale active tasks", "err", err)
		return
	}
	if len(failed) > 0 {
		h.NotifyTasksChanged(ctx, taskIDs(failed)...)
		// Resolve retries before advancing the Issue or pausing its opt-in.
		requeueFailedTasks(ctx, h, failed)
		h.AdvanceIssuesForTasks(ctx, failed)
		h.TouchConversationsForTasks(ctx, failed)
	}
	for _, task := range failed {
		slog.Warn("runtime sweeper: reclaimed orphaned task",
			"task_id", uuidText(task.ID),
			"runtime_id", uuidText(task.RuntimeID),
			"attempt", task.Attempt,
			"max_attempts", task.MaxAttempts,
		)
	}
}

// requeueFailedTasks applies the retry policy to rows a sweep already failed.
// FailTaskWithRetry would be a no-op here (the rows are terminal); the retry
// decision belongs to RetryFailedTask, and the new child is unbound
// (runtime_id NULL), so the wake-up fans out to the agent's runtime or every
// online runtime.
func requeueFailedTasks(ctx context.Context, h *handler.Handler, failed []db.Task) {
	for _, task := range failed {
		retry, err := h.Svc.RetryFailedTask(ctx, task)
		if err != nil {
			slog.Warn("runtime sweeper: enqueue retry", "err", err, "task_id", uuidText(task.ID))
			continue
		}
		if retry == nil {
			continue
		}
		slog.Info("runtime sweeper: queued retry",
			"task_id", uuidText(retry.ID),
			"parent_task_id", uuidText(task.ID),
			"attempt", retry.Attempt,
		)
		h.NotifyRetryQueued(ctx, *retry)
		h.NotifyTasksChanged(ctx, retry.ID)
	}
}

// taskIDs extracts the id column for a ui push.
func taskIDs(tasks []db.Task) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.ID)
	}
	return ids
}

// runtimeIDs extracts the id column for a ui push.
func runtimeIDs(runtimes []db.AgentRuntime) []pgtype.UUID {
	ids := make([]pgtype.UUID, 0, len(runtimes))
	for _, rt := range runtimes {
		ids = append(ids, rt.ID)
	}
	return ids
}

// uuidText renders a UUID column for logs. cmd/server has no handler helpers.
func uuidText(id pgtype.UUID) string {
	if !id.Valid {
		return ""
	}
	return uuid.UUID(id.Bytes).String()
}
