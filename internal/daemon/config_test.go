package daemon

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"nontica/internal/protocol"
)

func writeDaemonConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func validDaemonConfigBody() string {
	return "server_url: http://127.0.0.1:8080\ndaemon_token: token\n"
}

func TestLoadProviders(t *testing.T) {
	tests := []struct {
		name          string
		extra         string
		wantProviders []string
	}{
		{name: "legacy config enables only pi", wantProviders: []string{protocol.ProviderPi}},
		{name: "absent key alongside other settings", extra: "device_name: test\n", wantProviders: []string{protocol.ProviderPi}},
		{name: "explicit pi", extra: "providers: [pi]\n", wantProviders: []string{protocol.ProviderPi}},
		{name: "explicit codex", extra: "providers: [codex]\n", wantProviders: []string{protocol.ProviderCodex}},
		{name: "both providers", extra: "providers: [pi, codex]\n", wantProviders: []string{protocol.ProviderPi, protocol.ProviderCodex}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(writeDaemonConfig(t, validDaemonConfigBody()+tt.extra))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if !reflect.DeepEqual(cfg.enabledProviders(), tt.wantProviders) {
				t.Fatalf("enabledProviders() = %v, want %v", cfg.enabledProviders(), tt.wantProviders)
			}
		})
	}
}

func TestLoadRejectsInvalidProviders(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string
	}{
		{name: "explicit empty", raw: "providers: []\n", want: "providers must not be empty"},
		{name: "unknown provider", raw: "providers: [claude]\n", want: `unknown provider "claude"`},
		{name: "duplicate provider", raw: "providers: [pi, pi]\n", want: `duplicate provider "` + protocol.ProviderPi + `"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := Load(writeDaemonConfig(t, validDaemonConfigBody()+tt.raw))
			if err == nil {
				t.Fatalf("Load succeeded with config %q", tt.raw)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Load error = %q, want it to contain %q", err, tt.want)
			}
			if cfg.Providers != nil {
				t.Fatalf("Load returned providers %v on an invalid config", cfg.Providers)
			}
		})
	}
}

func TestLoadCodexExecutable(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		cfg, err := Load(writeDaemonConfig(t, validDaemonConfigBody()))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.CodexExecutable != DefaultCodexExecutable {
			t.Fatalf("codex_executable = %q, want %q", cfg.CodexExecutable, DefaultCodexExecutable)
		}
	})
	t.Run("override", func(t *testing.T) {
		cfg, err := Load(writeDaemonConfig(t, validDaemonConfigBody()+"codex_executable: /opt/bin/codex\n"))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if cfg.CodexExecutable != "/opt/bin/codex" {
			t.Fatalf("codex_executable = %q, want /opt/bin/codex", cfg.CodexExecutable)
		}
	})
}

func TestEnabledProvidersReturnsCopy(t *testing.T) {
	cfg := Config{Providers: []string{protocol.ProviderPi}}
	providers := cfg.enabledProviders()
	providers[0] = protocol.ProviderCodex
	if !reflect.DeepEqual(cfg.Providers, []string{protocol.ProviderPi}) {
		t.Fatalf("enabledProviders exposed the configured slice: %v", cfg.Providers)
	}
}
