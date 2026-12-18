package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"nontica/internal/protocol"
	"nontica/internal/runtools"
	db "nontica/pkg/db/generated"
)

type toolOriginKey struct{}

func canAutoDelegate(owner db.GetRunMCPScopeRow) bool {
	return owner.Source == taskSourceAuto && owner.Provider == protocol.ProviderCodex && owner.CodexAuto && owner.IssueID.Valid && owner.ProjectID.Valid && !owner.ConversationID.Valid
}

func autoOrigin(ctx context.Context) bool {
	grant, ok := ctx.Value(toolOriginKey{}).(toolGrant)
	return ok && grant.owner.Source == taskSourceAuto
}

func toolOrigin(ctx context.Context) pgtype.UUID {
	grant, _ := ctx.Value(toolOriginKey{}).(toolGrant)
	return grant.identity.TaskID
}

// RunMCP receives authenticated daemon requests. The local bridge supplies
// the claim, never a workspace path, HTTP verb, bearer or source from a tool.
func (h *Handler) RunMCP(w http.ResponseWriter, r *http.Request) {
	if !h.Cfg.HasSeparateCredentials() {
		writeError(w, 403, "run tools require separate human and daemon credentials")
		return
	}
	id, ok := pathUUID(w, r, "id")
	if !ok {
		return
	}
	var req protocol.RunMCPRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBodyBytes))
	dec.DisallowUnknownFields()
	if dec.Decode(&req) != nil || dec.Decode(new(any)) != io.EOF {
		writeError(w, 400, "invalid run tool request")
		return
	}
	rt, err := parseUUID(req.RuntimeID)
	at, timeErr := time.Parse(time.RFC3339Nano, req.DispatchedAt)
	if err != nil || timeErr != nil || at.Nanosecond()%1000 != 0 || req.SessionGeneration <= 0 || req.DaemonID == "" {
		writeError(w, 400, "invalid run identity")
		return
	}
	identity := db.GetRunMCPScopeParams{TaskID: id, RuntimeID: rt, DispatchedAt: pgtype.Timestamptz{Time: at, Valid: true}, SessionGeneration: req.SessionGeneration, DaemonID: req.DaemonID, StaleSecs: h.Cfg.RuntimeStaleSeconds}
	ctx := r.Context()
	row, err := h.DB.GetRunMCPScope(ctx, identity)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 403, "run authorization expired or invalid")
		return
	}
	if err != nil {
		writeError(w, 500, "failed to verify run")
		return
	}
	scope := runtools.Scope{
		AutoDelegate: canAutoDelegate(row),
		TaskID:       uuidString(id), WorkspaceID: uuidString(row.WorkspaceID), ProjectID: uuidString(row.ProjectID),
		AgentID: uuidString(row.AgentID), IssueID: uuidString(row.IssueID), ConversationID: uuidString(row.ConversationID), Source: row.Source,
	}
	ctx = context.WithValue(ctx, toolOriginKey{}, toolGrant{identity, row})
	switch req.Method {
	case "tools/list":
		writeJSON(w, 200, map[string]any{"tools": runtools.Catalog(scope)})
	case "tools/call":
		writeJSON(w, 200, runtools.Call(ctx, scope, req.Params, h.workspaceToolAPI(identity, row)))
	default:
		writeError(w, 400, "unsupported run tool method")
	}
}

// Only this small subset of workspace operations is reachable from tools.
// Reuse the normal handlers for request validation, transactions, issue
// dispatch and post-commit notifications. No network request or human token.
func (h *Handler) workspaceToolAPI(identity db.GetRunMCPScopeParams, owner db.GetRunMCPScopeRow) runtools.CallAPI {
	router := chi.NewRouter()
	router.Route("/{workspace_id}", func(r chi.Router) {
		r.Use(h.RequireWorkspace)
		r.Get("/projects", h.ListProjects)
		r.Get("/agents", h.ListAgents)
		r.Get("/issues", h.ListIssues)
		r.Get("/tasks/{id}", h.GetTask)
		if owner.Source == taskSourceAuto {
			if canAutoDelegate(owner) {
				r.Get("/issues/{id}", h.GetIssue)
				r.Post("/issues/{id}/comments", h.CreateComment)
			}
			return
		}
		r.Get("/issues/{id}", h.GetIssue)
		r.Post("/issues/{id}/comments", h.CreateComment)
		r.Post("/issues", h.CreateIssue)
		r.Patch("/issues/{id}", h.UpdateIssue)
		r.Post("/projects", h.CreateProject)
		r.Patch("/projects/{id}", h.UpdateProject)
		r.Delete("/projects/{id}", h.DeleteProject)
		r.Post("/agents", h.CreateAgent)
		r.Patch("/agents/{id}", h.UpdateAgent)
		r.Delete("/agents/{id}", h.DeleteAgent)
	})
	prefix := "/" + uuidString(owner.WorkspaceID)
	return func(ctx context.Context, method, path string, body map[string]any) (json.RawMessage, error) {
		// Some tools read before writing. Recheck the live source before every
		// mutation in case cancellation or orphan recovery won during the read.
		if method != http.MethodGet {
			current, err := h.DB.GetRunMCPScope(ctx, identity)
			if err != nil || current != owner {
				return nil, errors.New("run authorization expired")
			}
		}
		payload, err := json.Marshal(body)
		if err != nil {
			return nil, errors.New("invalid tool input")
		}
		ctx = context.WithValue(ctx, chi.RouteCtxKey, chi.NewRouteContext())
		req, err := http.NewRequestWithContext(ctx, method, prefix+path, bytes.NewReader(payload))
		if err != nil {
			return nil, errors.New("invalid workspace operation")
		}
		req.Header.Set("Content-Type", "application/json")
		out := &toolResponse{header: make(http.Header)}
		router.ServeHTTP(out, req)
		if out.status < 200 || out.status >= 300 {
			return nil, fmt.Errorf("nontica server returned %d: %s", out.status, strings.TrimSpace(out.String()))
		}
		return out.Bytes(), nil
	}
}

type toolResponse struct {
	bytes.Buffer
	header http.Header
	status int
}

func (w *toolResponse) Header() http.Header    { return w.header }
func (w *toolResponse) WriteHeader(status int) { w.status = status }

type toolGrant struct {
	identity db.GetRunMCPScopeParams
	owner    db.GetRunMCPScopeRow
}

// The initial scope check is not a commit barrier. If the business write
// waited for another transaction, re-read authority under locks in the same
// transaction. READ COMMITTED takes a fresh snapshot after the lock wait.
func commitWorkspaceWrite(ctx context.Context, tx pgx.Tx) error {
	if grant, ok := ctx.Value(toolOriginKey{}).(toolGrant); ok {
		q := db.New(tx)
		if _, err := q.LockRunMCPAuthority(ctx, grant.identity.TaskID); err != nil {
			return err
		}
		row, err := q.GetRunMCPScope(ctx, grant.identity)
		if err != nil || row != grant.owner {
			return errors.New("run authorization expired")
		}
	}
	return tx.Commit(ctx)
}

// Single-statement handlers keep their existing human API path. Tool writes
// need a transaction so that revocation rolls back mutations before any push.
func workspaceWrite[T any](h *Handler, ctx context.Context, write func(*db.Queries) (T, error)) (T, error) {
	if !toolOrigin(ctx).Valid {
		return write(h.DB)
	}
	var zero T
	tx, err := h.Svc.Pool.Begin(ctx)
	if err != nil {
		return zero, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	value, err := write(db.New(tx))
	if err != nil {
		return zero, err
	}
	return value, commitWorkspaceWrite(ctx, tx)
}
