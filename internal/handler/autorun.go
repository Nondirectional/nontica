package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

const taskSourceAuto = "auto"

type AutoRunConfig = service.AutoRunConfig
type BusyInterval = service.BusyInterval

func IsIdleAt(cfg AutoRunConfig, now time.Time) bool { return service.IsIdleAt(cfg, now) }

func validateAutoRunConfig(raw []byte) (AutoRunConfig, error) {
	return service.ValidateAutoRunConfig(raw)
}

// EnqueueAutoRun creates one scheduler-owned run (task.source = 'auto') for
// an open auto_run issue (R5.1): the prompt is the issue's first member
// comment — the description is its read-only projection (R5.4) — and the run
// is linked to that comment like any comment-triggered run. The scheduler
// writes no comment of its own; the unattended brief is the daemon's (the
// run carries source='auto'). Everything else (cwd / project / workspace /
// agent fallback chain) is inherited like a human-issued run. It writes no
// HTTP response; the caller (startAutoRunScheduler) logs failures per issue.
func (h *Handler) EnqueueAutoRun(ctx context.Context, ws db.Workspace, issue db.Issue) (db.Task, error) {
	return h.enqueueIssueRun(ctx, ws, issue, time.Now)
}

// Use the snapshot produced by the insert trigger, including a historical
// session's original runtime and engine even after Nino changes defaults.
func (h *Handler) checkAutoCodex(ctx context.Context, q *db.Queries, t db.Task) error {
	if t.Provider != protocol.ProviderCodex {
		return &httpError{409, "unattended delegation requires a Codex target"}
	}
	if !h.Cfg.HasSeparateCredentials() {
		return &httpError{403, "unattended Codex requires separate credentials"}
	}
	rows, err := q.ListAgentRuntimes(ctx)
	if err != nil {
		return err
	}
	for _, rt := range rows {
		if !rt.CodexAuto || rt.Provider != t.Provider || (t.TargetRuntimeID.Valid && rt.ID != t.TargetRuntimeID) {
			continue
		}
		// A known owner may queue offline. An unbound first turn needs a
		// live matching catalog. Claim always rechecks both capability and model.
		if !h.runtimeOnline(rt) {
			if t.TargetRuntimeID.Valid {
				return nil
			}
			continue
		}
		if codexBlock([]db.AgentRuntime{rt}, t.Model.String, t.ThinkingLevel.String) == "" {
			return nil
		}
	}
	return &httpError{409, "no compatible codex-auto-v1 runtime and model for this Issue"}
}

// autoRunTick tops up one workspace: when the schedule says idle and the
// in-flight budget has room, enqueue runs for the oldest open auto_run
// issues. Windows are never cancelled at the edge (prd D2): runs already
// queued keep going. Returned error reports scheduler-level faults (config
// parse / queries); per-issue enqueue errors are logged and skipped.
func (h *Handler) AutoRunTick(ctx context.Context, ws db.Workspace, now time.Time) error {
	cfg, err := validateAutoRunConfig(ws.AutoRunConfig)
	if err != nil {
		// Stored configs were validated at write time; a broken one here was
		// edited out-of-band. Skip the workspace until a human fixes it.
		return fmt.Errorf("workspace %s: invalid auto_run_config: %w", uuidString(ws.ID), err)
	}
	clock := time.Now
	if !now.IsZero() {
		clock = func() time.Time { return now }
	}
	if !IsIdleAt(cfg, clock()) {
		return nil
	}
	active, err := h.DB.CountActiveAutoRunTasks(ctx, ws.ID)
	if err != nil {
		return fmt.Errorf("workspace %s: count active auto-run tasks: %w", uuidString(ws.ID), err)
	}
	slots := int(cfg.MaxInFlight) - int(active)
	if slots <= 0 {
		return nil
	}
	issues, err := h.DB.ListOpenAutoRunIssues(ctx, ws.ID)
	if err != nil {
		return fmt.Errorf("workspace %s: list open auto-run issues: %w", uuidString(ws.ID), err)
	}
	for _, issue := range issues {
		if slots <= 0 {
			break
		}
		_, err := h.enqueueIssueRun(ctx, ws, issue, clock)
		if err != nil {
			if errors.Is(err, service.ErrAutoWindow) || errors.Is(err, service.ErrAutoBudget) {
				break
			}
			// One broken issue must not starve the others (AC10).
			slog.Error("auto-run enqueue", "error", err,
				"workspace_id", uuidString(ws.ID), "issue_id", uuidString(issue.ID))
			continue
		}
		slots--
	}
	return nil
}

// A rejected tool request must not bootstrap Nino outside its transaction.
func autoTargetAgent(ctx context.Context, q *db.Queries, issue db.Issue) (pgtype.UUID, error) {
	if issue.DefaultAgentID.Valid {
		return issue.DefaultAgentID, nil
	}
	project, err := q.GetProjectForShare(ctx, issue.ProjectID)
	if err != nil {
		return pgtype.UUID{}, err
	}
	if project.DefaultAgentID.Valid {
		return project.DefaultAgentID, nil
	}
	nino, err := q.GetAgentBySystemKey(ctx, db.GetAgentBySystemKeyParams{WorkspaceID: issue.WorkspaceID, SystemKey: pgtype.Text{String: NinoSystemKey, Valid: true}})
	return nino.ID, err
}
