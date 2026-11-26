// Package config loads server configuration from the environment.
package config

import (
	"fmt"
	"net"
	"os"
	"strconv"
)

// Config is the server configuration. Only DATABASE_URL is mandatory; the rest
// have defaults suitable for local development.
type Config struct {
	DatabaseURL                  string
	BindAddr                     string
	Port                         string
	DaemonToken                  string
	HumanToken                   string
	RuntimeStaleSeconds          float64
	RuntimeReconnectGraceSeconds float64
	// RunningStaleSeconds bounds how long a running task may go without a
	// heartbeat from its runtime before the sweeper reclaims it. It is
	// deliberately separate from RuntimeReconnectGraceSeconds: that one must be
	// generous (network blips must not fail live work), this one must be tight
	// (a dead daemon's tasks should be collected promptly).
	RunningStaleSeconds float64
}

// Defaults mirrored from Multica's RuntimeClaimFreshnessSeconds and the
// single-machine reconnect grace decided in design.md §3.
const (
	// defaultBindAddr keeps the human API off every network interface: the MVP
	// has a single-machine deployment and an unauthenticated API by default.
	defaultBindAddr                     = "127.0.0.1"
	defaultPort                         = "8080"
	defaultRuntimeStaleSeconds          = 150
	defaultRuntimeReconnectGraceSeconds = 900
	defaultRunningStaleSeconds          = 150
)

// Load reads the environment and returns the validated configuration.
func Load() (Config, error) {
	cfg := Config{
		DatabaseURL: os.Getenv("DATABASE_URL"),
		BindAddr:    envOr("BIND_ADDR", defaultBindAddr),
		Port:        envOr("PORT", defaultPort),
		DaemonToken: os.Getenv("DAEMON_TOKEN"),
		HumanToken:  os.Getenv("HUMAN_TOKEN"),
	}

	if cfg.DatabaseURL == "" {
		return Config{}, fmt.Errorf("DATABASE_URL is required")
	}
	// A non-loopback bind makes the unauthenticated human API reachable from
	// other machines, so it is only allowed behind a token. The loopback
	// default is unaffected.
	if !IsLoopbackBind(cfg.BindAddr) && cfg.HumanToken == "" {
		return Config{}, fmt.Errorf("BIND_ADDR %q is not loopback; set HUMAN_TOKEN to expose the server", cfg.BindAddr)
	}

	var err error
	if cfg.RuntimeStaleSeconds, err = envFloat("RUNTIME_STALE_SECONDS", defaultRuntimeStaleSeconds); err != nil {
		return Config{}, err
	}
	if cfg.RuntimeReconnectGraceSeconds, err = envFloat("RUNTIME_RECONNECT_GRACE_SECONDS", defaultRuntimeReconnectGraceSeconds); err != nil {
		return Config{}, err
	}
	if cfg.RunningStaleSeconds, err = envFloat("RUNNING_STALE_SECONDS", defaultRunningStaleSeconds); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// IsLoopbackBind reports whether addr only accepts connections from this
// machine. Wildcards ("0.0.0.0", "::", ""), hostnames and unparseable values
// are NOT loopback: the server would be reachable from elsewhere, so it must
// require a token. Use 127.0.0.1 or ::1 rather than "localhost".
func IsLoopbackBind(addr string) bool {
	// Bare IP literals only. Bracketed spellings ("[::1]", "[::]") are NOT
	// loopback: net.Listen cannot use them either ("[[::1]]:port" → missing
	// port), so the mistake fails here with a message about BIND_ADDR.
	if addr == "" {
		return false
	}
	if ip := net.ParseIP(addr); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envFloat(key string, fallback float64) (v float64, err error) {
	raw := os.Getenv(key)
	if raw == "" {
		return fallback, nil
	}
	v, err = strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", key, err)
	}
	if v <= 0 {
		return 0, fmt.Errorf("%s must be positive", key)
	}
	return v, nil
}
