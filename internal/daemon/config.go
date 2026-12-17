// Package daemon runs agent tasks on behalf of the nontica server.
//
// The daemon claims work over HTTP, streams the agent transcript back in
// batches, and reports the terminal outcome through a durable outbox so a
// crash or network partition cannot silently lose a finished task.
//
// Inspired by Multica (https://github.com/multica-ai/multica),
// internal/daemon. See the per-file headers for the exact origin.
package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"nontica/internal/protocol"
)

// Defaults for the daemon configuration.
const (
	DefaultMaxConcurrent         = 4
	DefaultPollInterval          = 5 * time.Second
	DefaultHeartbeatInterval     = 15 * time.Second
	DefaultCancelPollInterval    = 5 * time.Second
	DefaultModelsRefreshInterval = 5 * time.Minute
	DefaultPiExecutable          = "pi"
	DefaultCodexExecutable       = "codex"
)

// Config is the daemon configuration.
//
// Durations are parsed from YAML strings such as "5s" or from bare numbers
// (interpreted as seconds).
type Config struct {
	ServerURL     string `yaml:"server_url"`
	DaemonToken   string `yaml:"daemon_token"`
	MaxConcurrent int    `yaml:"max_concurrent"`
	// WorkspacesRoot hosts daemon-local state (the terminal-report outbox and
	// logs). It no longer holds worktrees: tasks run directly in task.Cwd.
	WorkspacesRoot     string        `yaml:"workspaces_root"`
	PollInterval       time.Duration `yaml:"poll_interval"`
	HeartbeatInterval  time.Duration `yaml:"heartbeat_interval"`
	CancelPollInterval time.Duration `yaml:"cancel_poll_interval"`
	// ModelsRefreshInterval is how often each runtime refreshes its model
	// list. The first probe happens right after registration.
	ModelsRefreshInterval time.Duration `yaml:"models_refresh_interval"`
	AgentTimeout          time.Duration `yaml:"agent_timeout"`
	PiExecutable          string        `yaml:"pi_executable"`
	// CodexExecutable is the Codex CLI launched for Codex runtimes.
	CodexExecutable string `yaml:"codex_executable"`
	// Providers selects the enabled engines. A nil value means the legacy
	// configuration, which enables only Pi; an explicit empty list is invalid.
	Providers  []string `yaml:"providers"`
	DeviceName string   `yaml:"device_name"`
	// HumanToken authenticates the issue tools a conversation turn gets
	// (nontica_create_issue / nontica_run_issue call the human API as the user
	// would). Empty disables the tools; the brief then tells the agent they
	// are absent.
	HumanToken string `yaml:"human_token"`
}

// fileConfig mirrors Config with string durations so YAML can stay human
// friendly ("5s") instead of requiring nanoseconds.
type fileConfig struct {
	ServerURL             string    `yaml:"server_url"`
	DaemonToken           string    `yaml:"daemon_token"`
	MaxConcurrent         *int      `yaml:"max_concurrent"`
	WorkspacesRoot        string    `yaml:"workspaces_root"`
	PollInterval          string    `yaml:"poll_interval"`
	HeartbeatInterval     string    `yaml:"heartbeat_interval"`
	CancelPollInterval    string    `yaml:"cancel_poll_interval"`
	ModelsRefreshInterval string    `yaml:"models_refresh_interval"`
	AgentTimeout          string    `yaml:"agent_timeout"`
	PiExecutable          string    `yaml:"pi_executable"`
	CodexExecutable       string    `yaml:"codex_executable"`
	Providers             *[]string `yaml:"providers"`
	DeviceName            string    `yaml:"device_name"`
	HumanToken            string    `yaml:"human_token"`
}

// DefaultConfigPath returns ~/.nontica/config.yaml.
func DefaultConfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".nontica", "config.yaml"), nil
}

// DefaultWorkspacesRoot returns ~/.nontica/workspaces.
func DefaultWorkspacesRoot() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".nontica", "workspaces"), nil
}

// Load reads the daemon configuration from path (or the default path when
// empty). A missing file yields the defaults. The environment variables
// NONTICA_SERVER_URL, NONTICA_DAEMON_TOKEN and NONTICA_HUMAN_TOKEN override
// the file.
func Load(path string) (Config, error) {
	if strings.TrimSpace(path) == "" {
		defaultPath, err := DefaultConfigPath()
		if err != nil {
			return Config{}, err
		}
		path = defaultPath
	}
	path = expandHome(path)

	cfg, err := defaults()
	if err != nil {
		return Config{}, err
	}

	data, readErr := os.ReadFile(path)
	if readErr != nil {
		if !errors.Is(readErr, os.ErrNotExist) {
			return Config{}, fmt.Errorf("read daemon config %s: %w", path, readErr)
		}
	} else {
		var raw fileConfig
		if err := yaml.Unmarshal(data, &raw); err != nil {
			return Config{}, fmt.Errorf("parse daemon config %s: %w", path, err)
		}
		if err := applyFileConfig(&cfg, raw); err != nil {
			return Config{}, fmt.Errorf("daemon config %s: %w", path, err)
		}
		if err := validateProviders(cfg.Providers); err != nil {
			return Config{}, fmt.Errorf("daemon config %s: %w", path, err)
		}
	}

	if v := strings.TrimSpace(os.Getenv("NONTICA_SERVER_URL")); v != "" {
		cfg.ServerURL = v
	}
	if v := os.Getenv("NONTICA_DAEMON_TOKEN"); v != "" {
		cfg.DaemonToken = v
	}
	if v := strings.TrimSpace(os.Getenv("NONTICA_HUMAN_TOKEN")); v != "" {
		cfg.HumanToken = v
	}
	return cfg, nil
}

func defaults() (Config, error) {
	workspacesRoot, err := DefaultWorkspacesRoot()
	if err != nil {
		return Config{}, err
	}
	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "unknown"
	}
	return Config{
		MaxConcurrent:         DefaultMaxConcurrent,
		WorkspacesRoot:        workspacesRoot,
		PollInterval:          DefaultPollInterval,
		HeartbeatInterval:     DefaultHeartbeatInterval,
		CancelPollInterval:    DefaultCancelPollInterval,
		ModelsRefreshInterval: DefaultModelsRefreshInterval,
		PiExecutable:          DefaultPiExecutable,
		CodexExecutable:       DefaultCodexExecutable,
		DeviceName:            hostname,
	}, nil
}

// enabledProviders returns the configured providers, or the legacy Pi-only
// default when the field was absent. The returned slice is a copy.
func (c Config) enabledProviders() []string {
	if c.Providers == nil {
		return []string{protocol.ProviderPi}
	}
	return append([]string(nil), c.Providers...)
}

func applyFileConfig(cfg *Config, raw fileConfig) error {
	if v := strings.TrimSpace(raw.ServerURL); v != "" {
		cfg.ServerURL = v
	}
	if v := strings.TrimSpace(raw.DaemonToken); v != "" {
		cfg.DaemonToken = v
	}
	if v := strings.TrimSpace(raw.HumanToken); v != "" {
		cfg.HumanToken = v
	}
	if raw.MaxConcurrent != nil && *raw.MaxConcurrent > 0 {
		cfg.MaxConcurrent = *raw.MaxConcurrent
	}
	if v := strings.TrimSpace(raw.WorkspacesRoot); v != "" {
		cfg.WorkspacesRoot = expandHome(v)
	}
	if v := strings.TrimSpace(raw.PiExecutable); v != "" {
		cfg.PiExecutable = v
	}
	if v := strings.TrimSpace(raw.CodexExecutable); v != "" {
		cfg.CodexExecutable = v
	}
	if raw.Providers != nil {
		cfg.Providers = *raw.Providers
	}
	if v := strings.TrimSpace(raw.DeviceName); v != "" {
		cfg.DeviceName = v
	}

	parse := func(name, raw string, dst *time.Duration) error {
		if strings.TrimSpace(raw) == "" {
			return nil
		}
		d, err := parseDuration(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		*dst = d
		return nil
	}
	if err := parse("poll_interval", raw.PollInterval, &cfg.PollInterval); err != nil {
		return err
	}
	if err := parse("heartbeat_interval", raw.HeartbeatInterval, &cfg.HeartbeatInterval); err != nil {
		return err
	}
	if err := parse("cancel_poll_interval", raw.CancelPollInterval, &cfg.CancelPollInterval); err != nil {
		return err
	}
	if err := parse("models_refresh_interval", raw.ModelsRefreshInterval, &cfg.ModelsRefreshInterval); err != nil {
		return err
	}
	if err := parse("agent_timeout", raw.AgentTimeout, &cfg.AgentTimeout); err != nil {
		return err
	}
	return nil
}

// parseDuration accepts Go duration strings and bare seconds.
func parseDuration(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if d, err := time.ParseDuration(raw); err == nil {
		return d, nil
	}
	seconds, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q (use e.g. \"5s\")", raw)
	}
	return time.Duration(seconds * float64(time.Second)), nil
}

// Validate rejects a configuration the daemon cannot run with.
func (c Config) Validate() error {
	if strings.TrimSpace(c.ServerURL) == "" {
		return errors.New("server_url is required")
	}
	if strings.TrimSpace(c.DaemonToken) == "" {
		return errors.New("daemon_token is required")
	}
	return validateProviders(c.Providers)
}

func validateProviders(providers []string) error {
	if providers == nil {
		return nil
	}
	if len(providers) == 0 {
		return errors.New("providers must not be empty")
	}
	seen := make(map[string]struct{}, len(providers))
	for _, provider := range providers {
		if !protocol.ValidProvider(provider) {
			return fmt.Errorf("unknown provider %q (want %s or %s)", provider, protocol.ProviderPi, protocol.ProviderCodex)
		}
		if _, ok := seen[provider]; ok {
			return fmt.Errorf("duplicate provider %q", provider)
		}
		seen[provider] = struct{}{}
	}
	return nil
}

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err == nil {
			return filepath.Join(home, strings.TrimPrefix(path, "~/"))
		}
	}
	return path
}
