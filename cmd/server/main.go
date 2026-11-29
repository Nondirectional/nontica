// Command server runs the nontica HTTP API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	"nontica/internal/daemonws"
	"nontica/internal/handler"
	appmw "nontica/internal/middleware"
	"nontica/internal/uiws"
)

func main() {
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
	if cfg.DaemonToken == "" {
		slog.Warn("DAEMON_TOKEN is empty: every /api/daemon request will be rejected")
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

	r.Get("/api/health", h.Health)

	// Human-side WebSocket. HumanAuthWS instead of HumanAuth: browser
	// WebSocket clients cannot set the Authorization header, so a configured
	// token may arrive as ?token=. Lives outside the human group because chi
	// middleware is per-group.
	r.With(appmw.HumanAuthWS(cfg.HumanToken)).Get("/api/ws", h.UIWebSocket)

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

		r.Post("/api/agents", h.CreateAgent)
		r.Post("/api/agents/nino", h.BootstrapNino)
		r.Patch("/api/agents/{id}", h.UpdateAgent)
		r.Delete("/api/agents/{id}", h.DeleteAgent)
		r.Get("/api/agents", h.ListAgents)
		r.Get("/api/runtimes", h.ListRuntimes)

		r.Post("/api/tasks", h.CreateTask)
		r.Get("/api/tasks", h.ListTasks)
		r.Post("/api/issues", h.CreateIssue)
		r.Get("/api/issues", h.ListIssues)
		r.Get("/api/issues/{id}", h.GetIssue)
		r.Patch("/api/issues/{id}", h.UpdateIssue)
		r.Delete("/api/issues/{id}", h.DeleteIssue)
		r.Post("/api/issues/{id}/runs", h.CreateIssueRun)
		r.Get("/api/tasks/{id}", h.GetTask)
		r.Get("/api/tasks/{id}/messages", h.ListTaskMessages)
		r.Post("/api/tasks/{id}/cancel", h.CancelTask)
		r.Post("/api/tasks/{id}/steer", h.SteerTask)
	})

	// Daemon API: static bearer token. Claim stays HTTP-only; the WebSocket
	// carries best-effort wake-ups.
	r.Route("/api/daemon", func(r chi.Router) {
		r.Use(appmw.DaemonAuth(cfg.DaemonToken))

		r.Get("/ws", h.DaemonWebSocket)
		r.Post("/register", h.DaemonRegister)
		r.Post("/heartbeat", h.DaemonHeartbeat)
		r.Post("/runtimes/{runtime_id}/recover-orphans", h.RecoverRuntimeOrphans)

		r.Post("/tasks/claim", h.ClaimTasks)
		r.Get("/tasks/{id}/status", h.GetTaskStatus)
		r.Post("/tasks/{id}/start", h.StartTask)
		r.Post("/tasks/{id}/messages", h.ReportTaskMessages)
		r.Post("/tasks/{id}/complete", h.CompleteTask)
		r.Post("/tasks/{id}/fail", h.FailTask)
		r.Post("/tasks/{id}/cancel-ack", h.AckTaskCancelled)
		r.Post("/tasks/{id}/supplements/claim", h.ClaimTaskSupplements)
		r.Post("/tasks/{id}/supplements/{sid}/ack", h.AckTaskSupplement)
	})

	return r
}
