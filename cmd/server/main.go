// Command server runs the nontica HTTP API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	// Embed the IANA tz database: the prod image (alpine:3.22) has no
	// tzdata package and the binary is built CGO_ENABLED=0, so without this
	// time.LoadLocation fails in the container for any non-UTC zone.
	_ "time/tzdata"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	"nontica/internal/daemonws"
	"nontica/internal/handler"
	appmw "nontica/internal/middleware"
	"nontica/internal/uiws"
	"nontica/internal/version"
)

func main() {
	// --version / -v 在读 env、连库之前处理：容器镜像的构建核对
	//（desktop check-bin-version.mjs）不能依赖 DATABASE_URL（AC4）。
	if version.IsVersionFlag(os.Args[1:]) {
		fmt.Println(version.Line("nontica-server"))
		return
	}
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stderr, nil)))
	if err := run(); err != nil {
		slog.Error("server exited", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	// 启动日志带上版本与四个闸门值（12-09-release-version-foundation R3.4）：
	// 空串原样打不省略——排障时「四个都是空」要一眼可见。
	slog.Info("nontica server starting",
		"version", version.String(),
		"commit", version.Commit,
		"min_daemon_version", cfg.MinDaemonVersion,
		"latest_daemon_version", cfg.LatestDaemonVersion,
		"min_client_version", cfg.MinClientVersion,
		"latest_client_version", cfg.LatestClientVersion)
	if cfg.DaemonToken == "" {
		slog.Warn("DAEMON_TOKEN is empty: every /api/daemon request will be rejected")
	}
	if !cfg.HasSeparateCredentials() {
		slog.Warn("Codex execution and run MCP tools disabled until HUMAN_TOKEN and DAEMON_TOKEN are distinct and nonempty")
	}
	if cfg.HumanToken == "" {
		// config.Load has already verified BindAddr is loopback in this case.
		slog.Warn("HUMAN_TOKEN is empty: the human API is unauthenticated (loopback only)", "bind_addr", cfg.BindAddr)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	pingCtx, cancelPing := context.WithTimeout(ctx, 5*time.Second)
	defer cancelPing()
	if err := pool.Ping(pingCtx); err != nil {
		return err
	}

	hub := daemonws.NewHub(slog.Default())
	uiHub := uiws.NewHub(slog.Default())
	h := handler.New(pool, cfg, handler.NewHubNotifier(hub, uiHub))
	h.BindHub(hub)
	h.BindUIHub(uiHub)

	srv := &http.Server{
		Addr:              net.JoinHostPort(cfg.BindAddr, cfg.Port),
		Handler:           router(h, cfg),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go startRuntimeSweeper(ctx, h, cfg)
	go startAutoRunScheduler(ctx, h)

	serverErr := make(chan error, 1)
	go func() {
		slog.Info("listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	select {
	case err := <-serverErr:
		return err
	case <-ctx.Done():
		slog.Info("shutting down")
		// Close daemon sockets first: http.Server.Shutdown does not track
		// hijacked connections, so daemons would otherwise hang on a socket
		// this process is dropping instead of reconnecting. The UI hub is
		// closed on the same grounds right behind it.
		hub.Close()
		uiHub.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

func router(h *handler.Handler, cfg config.Config) http.Handler {
	r := chi.NewRouter()
	r.Use(chimw.RequestID, chimw.Recoverer)

	// CORS on the health route too: the desktop's connection probe fetches it
	// cross-origin from the dev server (http://[::1]:5173), and Chromium drops
	// a response without Access-Control-Allow-Origin before the app ever sees
	// it — which the probe then reports as "unreachable". Packaged Electron
	// loads from file:// and sends no Origin, so it never exposed this.
	r.With(appmw.HumanCORS()).Get("/api/health", h.Health)

	// Human-side WebSocket. HumanAuthWS instead of HumanAuth: browser
	// WebSocket clients cannot set the Authorization header, so a configured
	// token may arrive as ?token=. Lives outside the human group because chi
	// middleware is per-group — and it must stay outside: the group's
	// HumanAuth only reads the Authorization header and would reject every
	// browser dial before HumanAuthWS could look at ?token= (regression fixed
	// 2026-11-30: the UI sat on「重连中」forever once a human_token was set).
	// The route lives under /api/workspaces/{wid} (11-29-workspace-project):
	// the socket receives only that workspace's entity frames.
	r.With(appmw.HumanCORS(), appmw.HumanAuthWS(cfg.HumanToken), h.RequireWorkspace).
		Get("/api/workspaces/{workspace_id}/ws", h.UIWebSocket)

	// Human API. HUMAN_TOKEN is optional (empty disables the check) only while
	// the listener is loopback — config.Load rejects any other BIND_ADDR without
	// a token — so the MVP stays usable on one machine without pretending to be
	// a multi-tenant service.
	r.Group(func(r chi.Router) {
		// CORS for the dev-mode desktop renderer (http://localhost:5173 sends
		// Origin + preflight); the packaged file:// renderer sends neither.
		// Ordered before HumanAuth so an OPTIONS preflight is answered without
		// a token — preflights carry no Authorization by browser rule.
		// Order matters: CORS answers OPTIONS preflights itself (204) before
		// HumanAuth can reject a token-less preflight. chi's own method
		// matching would otherwise turn OPTIONS into 405 for routes that only
		// register GET/POST, which is exactly what the browser sends first.
		r.Use(appmw.HumanCORS(), appmw.HumanAuth(cfg.HumanToken))
		r.Options("/*", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		})

		// Workspace CRUD. No workspace is auto-created at startup (PRD W8);
		// clients bootstrap their first one here.
		r.Get("/api/workspaces", h.ListWorkspaces)
		r.Post("/api/workspaces", h.CreateWorkspace)

		// Everything below is scoped to one workspace: requireWorkspace
		// resolves {workspace_id} (400 on a bad UUID, 404 on an unknown one)
		// and stores the row in the request context for every handler.
		r.Route("/api/workspaces/{workspace_id}", func(r chi.Router) {
			r.Use(h.RequireWorkspace)

			r.Get("/", h.GetWorkspaceHandler)
			r.Patch("/", h.UpdateWorkspace)
			r.Delete("/", h.DeleteWorkspace)

			// Projects.
			r.Get("/projects", h.ListProjects)
			r.Post("/projects", h.CreateProject)
			r.Get("/projects/{id}", h.GetProjectHandler)
			r.Patch("/projects/{id}", h.UpdateProject)
			r.Delete("/projects/{id}", h.DeleteProject)

			// Agents (the workspace agent bootstrap included; Nino is
			// per-workspace since 008).
			r.Post("/agents", h.CreateAgent)
			r.Post("/agents/nino", h.BootstrapNino)
			r.Patch("/agents/{id}", h.UpdateAgent)
			r.Delete("/agents/{id}", h.DeleteAgent)
			r.Get("/agents", h.ListAgents)

			// Runtimes are server-wide (W3); mounted here only so the
			// path stays consistent for clients already scoped to a
			// workspace. The response is the same for every workspace.
			r.Get("/runtimes", h.ListRuntimes)

			// Tasks. project_id is required on create; cwd is derived.
			r.Post("/tasks", h.CreateTask)
			r.Get("/tasks", h.ListTasks)
			r.Get("/tasks/{id}", h.GetTask)
			r.Delete("/tasks/{id}", h.ArchiveTask)
			r.Post("/tasks/{id}/restore", h.RestoreTask)
			r.Get("/tasks/{id}/messages", h.ListTaskMessages)
			r.Post("/tasks/{id}/cancel", h.CancelTask)
			r.Post("/tasks/{id}/steer", h.SteerTask)

			// Issues and their runs.
			r.Post("/issues", h.CreateIssue)
			r.Get("/issues", h.ListIssues)
			r.Get("/issues/{id}", h.GetIssue)
			r.Patch("/issues/{id}", h.UpdateIssue)
			r.Delete("/issues/{id}", h.DeleteIssue)
			// Explicit run creation is gone (12-03 R1.4): the route stays as a
			// 404 tombstone; a run is derived from a comment.
			r.Post("/issues/{id}/runs", h.CreateIssueRun)
			r.Get("/issues/{id}/sessions/{agent_id}", h.GetExecutionSession)
			r.Post("/issues/{id}/sessions/{agent_id}/restart", h.RestartExecutionSession)
			r.Post("/issues/{id}/comments", h.CreateComment)
			r.Get("/issues/{id}/comments", h.ListIssueComments)

			// Conversations: a remembered task sequence inside one project
			// (11-29-agent-chat). Delete = archive (soft); the transcript
			// stays readable through GET …/messages.
			r.Post("/conversations", h.CreateConversation)
			r.Get("/conversations", h.ListConversations)
			r.Get("/conversations/{id}", h.GetConversation)
			r.Patch("/conversations/{id}", h.UpdateConversation)
			r.Delete("/conversations/{id}", h.ArchiveConversation)
			r.Post("/conversations/{id}/restore", h.RestoreConversation)
			r.Get("/conversations/{id}/session", h.GetExecutionSession)
			r.Post("/conversations/{id}/session/restart", h.RestartExecutionSession)
			r.Post("/conversations/{id}/messages", h.SendMessage)
			r.Get("/conversations/{id}/messages", h.ConversationMessages)

			// Composer slash-command catalog (12-13-composer-slash-commands):
			// GET reads the cached copy, POST …/refresh asks a daemon to probe
			// and answers 202 (the catalog arrives as ui:commands).
			r.Get("/commands", h.ListCommands)
			r.Post("/commands/refresh", h.RefreshCommands)
		})

		// Tombstones for the pre-workspace routes (AC10). The CORS catch-all
		// (`Options("/*")`) makes chi answer an unknown method/path under /api
		// with 405; the removed top-level resources must be a plain 404 so an old
		// client sees "gone", not "wrong method". A chi Group cannot set a custom
		// NotFound handler, so the prefixes are matched explicitly.
		gone := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "not found; tasks, issues, agents and runtimes live under /api/workspaces/{workspace_id}", http.StatusNotFound)
		})
		for _, prefix := range []string{"tasks", "issues", "agents", "runtimes", "ws"} {
			r.HandleFunc("/api/"+prefix, gone)
			r.HandleFunc("/api/"+prefix+"/*", gone)
		}
	})

	// Daemon API: static bearer token. Claim stays HTTP-only; the WebSocket
	// carries best-effort wake-ups.
	r.Route("/api/daemon", func(r chi.Router) {
		r.Use(appmw.DaemonAuth(cfg.DaemonToken))
		// 闸门必须在 DaemonAuth 之后（R3.2）：未鉴权请求先 401，不泄露闸门配置；
		// min 为空时闸门直通，行为与从前完全一致。
		r.Use(appmw.DaemonVersionGate(cfg.MinDaemonVersion, slog.Default()))

		r.Get("/ws", h.DaemonWebSocket)
		r.Post("/register", h.DaemonRegister)
		r.Post("/heartbeat", h.DaemonHeartbeat)
		r.Post("/runtimes/{runtime_id}/recover-orphans", h.RecoverRuntimeOrphans)

		r.Post("/tasks/claim", h.ClaimTasks)
		r.Get("/tasks/{id}/status", h.GetTaskStatus)
		r.Post("/tasks/{id}/start", h.StartTask)
		r.Post("/tasks/{id}/messages", h.ReportTaskMessages)
		r.Post("/tasks/{id}/complete", h.CompleteTask)
		r.Get("/tasks/{id}/followup_context", h.FollowupContext)
		r.Post("/tasks/{id}/followup_suggestions", h.ReportFollowupSuggestions)
		r.Post("/tasks/{id}/conversation_title", h.ReportConversationTitle)
		// Context-window samples for the composer ring. Best-effort: the daemon
		// drops any error, so an older server answering 404 only means「no ring」.
		r.Post("/tasks/{id}/context_usage", h.ReportTaskContextUsage)
		// pi command catalog probed on the daemon machine. Decorative: the
		// daemon drops any error, and an older server answering 404 only means
		//「this server has no slash-command menu」.
		r.Post("/runtime-commands", h.ReportRuntimeCommands)
		r.Post("/tasks/{id}/mcp", h.RunMCP)
		r.Post("/tasks/{id}/codex-thread", h.CheckpointCodexThread)
		r.Post("/tasks/{id}/fail", h.FailTask)
		r.Post("/tasks/{id}/cancel-ack", h.AckTaskCancelled)
		r.Post("/tasks/{id}/supplements/claim", h.ClaimTaskSupplements)
		r.Post("/tasks/{id}/supplements/{sid}/ack", h.AckTaskSupplement)
	})

	return r
}
