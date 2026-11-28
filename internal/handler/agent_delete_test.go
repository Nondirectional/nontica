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

	t.Run("refuses non-uuid", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodDelete, "/api/agents/not-a-uuid", "")
		requireStatus(t, rec, http.StatusBadRequest)
	})

	t.Run("404 for unknown", func(t *testing.T) {
		rec := requestJSON(t, router, http.MethodDelete, "/api/agents/00000000-0000-4000-8000-000000000000", "")
		requireStatus(t, rec, http.StatusNotFound)
		if body := rec.Body.String(); !strings.Contains(body, "agent not found") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("default agent is protected", func(t *testing.T) {
		def, err := q.CreateAgent(ctx, db.CreateAgentParams{Name: "default", Provider: "pi", MaxConcurrentTasks: 1})
		if err != nil {
			t.Fatalf("create default: %v", err)
		}
		rec := requestJSON(t, router, http.MethodDelete, "/api/agents/"+uuidString(def.ID), "")
		requireStatus(t, rec, http.StatusConflict)
		if body := rec.Body.String(); !strings.Contains(body, "the default agent cannot be deleted") {
			t.Fatalf("body = %s", body)
		}
	})

	t.Run("204 and push when idle", func(t *testing.T) {
		agentID, _ := seedAgentRuntime(t, q, 1, 1)
		rec := requestJSON(t, router, http.MethodDelete, "/api/agents/"+uuidString(agentID), "")
		requireStatus(t, rec, http.StatusNoContent)
		if _, err := q.GetAgent(ctx, agentID); err == nil {
			t.Fatal("agent row still present after 204")
		}
		waitFor(func() bool { return len(notifier.deletedAgents) > 0 })
		if len(notifier.deletedAgents) != 1 || notifier.deletedAgents[0] != uuidString(agentID) {
			t.Fatalf("NotifyAgentDeleted = %v, want [%s]", notifier.deletedAgents, uuidString(agentID))
		}
	})

	t.Run("409 when tasks are active", func(t *testing.T) {
		agentID, _ := seedAgentRuntime(t, q, 1, 1)
		for _, status := range []string{"queued", "cancelled", "completed"} {
			task, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: agentID, Source: "api", Prompt: "p", Cwd: "/tmp"})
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
		rec := requestJSON(t, router, http.MethodDelete, "/api/agents/"+uuidString(agentID), "")
		requireStatus(t, rec, http.StatusConflict)
		if body := rec.Body.String(); !strings.Contains(body, "agent has 1 active task(s)") {
			t.Fatalf("body = %s", body)
		}
		if _, err := q.GetAgent(ctx, agentID); err != nil {
			t.Fatalf("agent must survive a refused delete: %v", err)
		}
	})

	t.Run("terminal tasks do not block", func(t *testing.T) {
		agentID, runtimeID := seedAgentRuntime(t, q, 1, 1)
		task, err := q.CreateTask(ctx, db.CreateTaskParams{AgentID: agentID, Source: "api", Prompt: "p", Cwd: "/tmp"})
		if err != nil {
			t.Fatalf("create task: %v", err)
		}
		if _, err := pool.Exec(ctx, `UPDATE task SET status = 'running', runtime_id = $1, started_at = now() WHERE id = $2`, runtimeID, task.ID); err != nil {
			t.Fatalf("mark running: %v", err)
		}
		if _, err := q.CompleteTask(ctx, db.CompleteTaskParams{ID: task.ID}); err != nil {
			t.Fatalf("complete: %v", err)
		}
		rec := requestJSON(t, router, http.MethodDelete, "/api/agents/"+uuidString(agentID), "")
		requireStatus(t, rec, http.StatusNoContent)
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
