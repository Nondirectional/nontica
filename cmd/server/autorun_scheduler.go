package main

import (
	"context"
	"log/slog"
	"time"

	"nontica/internal/handler"
)

// autoRunSchedulerInterval reuses the runtime sweeper's cadence: idle auto-run
// does not need a tighter loop; half a minute of latency at a window edge is
// acceptable (design §3, prd D5 keeps the desktop badge on the same cadence).
const autoRunSchedulerInterval = 30 * time.Second

// startAutoRunScheduler tops up idle auto-runs every tick: for each workspace
// with auto-run enabled, if now (in its timezone) is idle, enqueue up to
// (max_in_flight - active auto-run tasks) runs for the oldest open issues
// flagged auto_run. Never cancels at the window edge (prd D2).
func startAutoRunScheduler(ctx context.Context, h *handler.Handler) {
	defer slog.Info("auto-run scheduler stopped")

	ticker := time.NewTicker(autoRunSchedulerInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			runAutoRunTick(ctx, h, time.Time{})
		}
	}
}

// runAutoRunTick is one scheduler pass, with the clock injected so tests can
// drive windows without sleeping. A workspace whose tick fails is logged and
// skipped; the others still run (AC10).
func runAutoRunTick(ctx context.Context, h *handler.Handler, now time.Time) {
	workspaces, err := h.DB.ListWorkspacesWithAutoRun(ctx)
	if err != nil {
		slog.Error("auto-run scheduler: list workspaces", "error", err)
		return
	}
	for _, ws := range workspaces {
		if err := h.AutoRunTick(ctx, ws, now); err != nil {
			slog.Error("auto-run scheduler", "error", err, "workspace", ws.Name)
		}
	}
}
