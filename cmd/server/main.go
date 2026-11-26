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
		slog.Warn("HUMAN_TOKEN is empty: the human API is unauthenticated", "bind_addr", cfg.BindAddr)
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
	h := handler.New(pool, cfg, hub)
	h.BindHub(hub)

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
		// this process is dropping instead of reconnecting.
		hub.Close()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
}

func router(h *handler.Handler, cfg config.Config) http.Handler {
	r := chi.NewRouter()
	r.Use(chimw.RequestID, chimw.Recoverer)

	r.Get("/api/health", h.Health)

	// Human API. HUMAN_TOKEN is optional (empty disables the check) and the
	// listener defaults to loopback, so the MVP stays usable on one machine
	// without pretending to be a multi-tenant service.
	r.Group(func(r chi.Router) {
		r.Use(appmw.HumanAuth(cfg.HumanToken))

		r.Post("/api/agents", h.CreateAgent)
		r.Get("/api/agents", h.ListAgents)
		r.Get("/api/runtimes", h.ListRuntimes)

		r.Post("/api/tasks", h.CreateTask)
		r.Get("/api/tasks", h.ListTasks)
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
