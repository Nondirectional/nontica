package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"nontica/internal/daemon"
)

func runHTTPCLI(t *testing.T, handler http.Handler, args ...string) (string, error) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	t.Setenv("NONTICA_SERVER_URL", srv.URL)
	t.Setenv(workspaceEnvVar, "")

	root := newRootCmd()
	root.SetOut(io.Discard)
	root.SetErr(io.Discard)
	root.SetArgs(args)
	restore := captureStdout(t)
	err := root.ExecuteContext(t.Context())
	out := restore()
	return out, err
}

func writeJSONResponse(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func TestHumanAPITokenEnvPriority(t *testing.T) {
	tests := []struct {
		name       string
		human      string
		legacy     string
		args       []string
		wantBearer string
	}{
		{
			name:       "human token wins over legacy daemon token",
			human:      "human-primary",
			legacy:     "legacy-fallback",
			wantBearer: "Bearer human-primary",
		},
		{
			name:       "legacy daemon token remains fallback",
			legacy:     "legacy-fallback",
			wantBearer: "Bearer legacy-fallback",
		},
		{
			name: "no token",
		},
		{
			name:       "explicit flag overrides environment",
			human:      "human-primary",
			legacy:     "legacy-fallback",
			args:       []string{"--token", "explicit-token"},
			wantBearer: "Bearer explicit-token",
		},
		{
			name:   "explicit empty flag disables environment token",
			human:  "human-primary",
			legacy: "legacy-fallback",
			args:   []string{"--token", ""},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("NONTICA_SERVER_URL", "")
			t.Setenv(humanTokenEnvVar, tt.human)
			t.Setenv(legacyDaemonTokenEnvVar, tt.legacy)
			var seen []string
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen = append(seen, r.URL.Path+"|"+r.Header.Get("Authorization"))
				switch r.URL.Path {
				case "/api/workspaces":
					writeJSONResponse(w, http.StatusOK, map[string]any{
						"workspaces": []workspaceView{{ID: "ws1", Name: "solo"}},
					})
				case "/api/workspaces/ws1/runtimes":
					writeJSONResponse(w, http.StatusOK, map[string]any{"runtimes": []any{}})
				default:
					writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "not found"})
				}
			})

			args := []string{"runtime", "list"}
			args = append(args, tt.args...)
			_, err := runHTTPCLI(t, handler, args...)
			if err != nil {
				t.Fatalf("runtime list: %v", err)
			}
			if len(seen) != 2 {
				t.Fatalf("requests = %v, want workspace lookup and runtime list", seen)
			}
			for _, request := range seen {
				got := request[strings.IndexByte(request, '|')+1:]
				if got != tt.wantBearer {
					t.Fatalf("%s Authorization = %q, want %q", request, got, tt.wantBearer)
				}
			}
		})
	}
}

func TestTokenHelpDoesNotLeakEnvironmentSecret(t *testing.T) {
	t.Setenv(humanTokenEnvVar, "do-not-print-this-human-token")
	t.Setenv(legacyDaemonTokenEnvVar, "do-not-print-this-legacy-token")
	root := newRootCmd()
	var out strings.Builder
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--help"})
	if err := root.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("help: %v", err)
	}
	help := out.String()
	if strings.Contains(help, "do-not-print") {
		t.Fatalf("help leaked a credential:\n%s", help)
	}
	if !strings.Contains(help, "NONTICA_HUMAN_TOKEN") || !strings.Contains(help, "NONTICA_DAEMON_TOKEN") {
		t.Fatalf("help should document human-token precedence and legacy fallback:\n%s", help)
	}
}

// The daemon CLI must keep its own configured credential. Reading the human
// token in the CLI client never renames it into the daemon's server bearer.
func TestDaemonConfigKeepsHumanAndDaemonTokensSeparate(t *testing.T) {
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv("NONTICA_HUMAN_TOKEN", "human-cli-only")
	t.Setenv("NONTICA_DAEMON_TOKEN", "daemon-api-only")
	t.Setenv("NONTICA_SERVER_URL", "https://nontica.example")

	cfg, err := daemon.Load(configPath)
	if err != nil {
		t.Fatalf("daemon.Load: %v", err)
	}
	if cfg.DaemonToken != "daemon-api-only" {
		t.Fatalf("daemon token = %q, want NONTICA_DAEMON_TOKEN", cfg.DaemonToken)
	}
	if cfg.DaemonToken == cfg.HumanToken {
		t.Fatalf("human credential was reused as daemon token: %+v", cfg)
	}

	t.Setenv("NONTICA_DAEMON_TOKEN", "")
	cfg, err = daemon.Load(configPath)
	if err != nil {
		t.Fatalf("daemon.Load without daemon token: %v", err)
	}
	if cfg.DaemonToken != "" {
		t.Fatalf("daemon token = %q, NONTICA_HUMAN_TOKEN must not fill it", cfg.DaemonToken)
	}
}
