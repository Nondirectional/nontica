package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

func TestDeleteAgent(t *testing.T) {
	pool := newTestPool(t)
	notifier := &fakeNotifier{}
	_, q, router := newUIHandler(t, pool, notifier)
	ctx := context.Background()
	env := seedEnv(t, q, 1, 1)

	t.Run("refuses non-uuid", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/agents/not-a-uuid", "")
		requireStatus(t, rec, http.StatusBadRequest)
	})

	t.Run("404 for unknown", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/agents/00000000-0000-4000-8000-000000000000", "")
		requireStatus(t, rec, http.StatusNotFound)
		if body := rec.Body.String(); !strings.Contains(body, "agent not found") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("agent of another workspace is 404", func(t *testing.T) {
		other := seedEnv(t, q, 1, 1)
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/agents/"+uuidString(other.Agent.ID), "")
		requireStatus(t, rec, http.StatusNotFound)
	})

	t.Run("workspace agent is protected", func(t *testing.T) {
		// Use the workspace agent itself instead of creating a system_key
		// fixture: the partial unique index allows only one nino row per
		// workspace. Bootstrap is idempotent, so the status is 201 (this test
		// runs first on a fresh database) or 200 (a previous test created it);
		// the exact codes are pinned by TestBootstrapNinoIdempotent.
		code, ninoID := bootstrapNinoForWS(t, router, uuidString(env.WS.ID))
		if code != http.StatusOK && code != http.StatusCreated {
			t.Fatalf("bootstrap status = %d, want 200 or 201", code)
		}
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/agents/"+ninoID, "")
		requireStatus(t, rec, http.StatusConflict)
		if body := rec.Body.String(); !strings.Contains(body, "workspace agent cannot be deleted") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("204 and push when idle", func(t *testing.T) {
		idle := seedEnv(t, q, 1, 1)
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(idle)+"/agents/"+uuidString(idle.Agent.ID), "")
		requireStatus(t, rec, http.StatusNoContent)
		if _, err := q.GetAgent(ctx, idle.Agent.ID); err == nil {
			t.Fatal("agent row still present after 204")
		}
		waitFor(func() bool { return len(notifier.deletedAgents) > 0 })
		if len(notifier.deletedAgents) != 1 || notifier.deletedAgents[0] != uuidString(idle.Agent.ID) {
			t.Fatalf("NotifyAgentDeleted = %v, want [%s]", notifier.deletedAgents, uuidString(idle.Agent.ID))
		}
		if got := notifier.deletedAgentWorkspaces[0]; got != uuidString(idle.WS.ID) {
			t.Fatalf("agent_deleted routed to workspace %q, want %q", got, uuidString(idle.WS.ID))
		}
	})

	t.Run("409 when tasks are active", func(t *testing.T) {
		agentID := env.Agent.ID
		for _, status := range []string{"queued", "cancelled", "completed"} {
			task, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: agentID, Source: "api", Prompt: "p", Cwd: env.Project.RootPath, ProjectID: env.Project.ID, WorkspaceID: env.WS.ID})
			if err != nil {
				t.Fatalf("create task: %v", err)
			}
			switch status {
			case "cancelled":
				if _, err := q.CancelQueuedTask(ctx, task.ID); err != nil {
					t.Fatalf("cancel: %v", err)
				}
			case "completed":
				// queued → dispatched (claim) → running (start) → completed
				runtimeID := mustRuntimeForAgent(t, q, agentID)
				if _, err := pool.Exec(ctx, `UPDATE task SET status = 'running', runtime_id = $1, started_at = now() WHERE id = $2`, runtimeID, task.ID); err != nil {
					t.Fatalf("mark running: %v", err)
				}
				if _, err := q.CompleteTask(ctx, db.CompleteTaskParams{ID: task.ID}); err != nil {
					t.Fatalf("complete: %v", err)
				}
			}
		}
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(env)+"/agents/"+uuidString(agentID), "")
		requireStatus(t, rec, http.StatusConflict)
		if body := rec.Body.String(); !strings.Contains(body, "agent has 1 active task(s)") {
			t.Fatalf("body = %s", body)
		}
		if _, err := q.GetAgent(ctx, agentID); err != nil {
			t.Fatalf("agent must survive a refused delete: %v", err)
		}
	})

	t.Run("terminal tasks do not block", func(t *testing.T) {
		done := seedEnv(t, q, 1, 1)
		task, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: done.Agent.ID, Source: "api", Prompt: "p", Cwd: done.Project.RootPath, ProjectID: done.Project.ID, WorkspaceID: done.WS.ID})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE task SET status = 'running', runtime_id = $1, started_at = now() WHERE id = $2`, done.RuntimeID, task.ID); err != nil {
			t.Fatalf("mark running: %v", err)
		}
		if _, err := q.CompleteTask(ctx, db.CompleteTaskParams{ID: task.ID}); err != nil {
			t.Fatalf("complete: %v", err)
		}
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(done)+"/agents/"+uuidString(done.Agent.ID), "")
		requireStatus(t, rec, http.StatusNoContent)
	})

	t.Run("clears default_agent_id of workspace projects", func(t *testing.T) {
		// DeleteAgent must null every project.default_agent_id pointing at
		// the agent (design §3.3) — inside the same transaction.
		withDefault := seedEnv(t, q, 1, 1)
		if _, err := q.UpdateProject(ctx, db.UpdateProjectParams{
			ID:             withDefault.Project.ID,
			DefaultAgentID: withDefault.Agent.ID,
		}); err != nil {
			t.Fatalf("set default agent: %v", err)
		}
		rec := requestJSON(t, router, http.MethodDelete, wsPrefix(withDefault)+"/agents/"+uuidString(withDefault.Agent.ID), "")
		requireStatus(t, rec, http.StatusNoContent)
		project, err := q.GetProject(ctx, withDefault.Project.ID)
		if err != nil {
			t.Fatalf("get project: %v", err)
		}
		if project.DefaultAgentID.Valid {
			t.Fatalf("default_agent_id = %s after agent delete, want NULL", uuidString(project.DefaultAgentID))
		}
	})
}

// mustRuntimeForAgent loads the runtime bound to an agent for test plumbing.
func mustRuntimeForAgent(t *testing.T, q *db.Queries, agentID pgtype.UUID) pgtype.UUID {
	t.Helper()
	agent, err := q.GetAgent(context.Background(), agentID)
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if !agent.RuntimeID.Valid {
		t.Fatal("agent has no runtime")
	}
	return agent.RuntimeID
}
