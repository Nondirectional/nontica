package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func codexHelperTestJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func codexHelperTestConfig(t *testing.T, model string, provider map[string]any) string {
	t.Helper()
	return codexHelperTestJSON(t, map[string]any{
		"config": map[string]any{
			"model":          model,
			"model_provider": "localmock",
			"model_providers": map[string]any{
				"localmock": provider,
			},
		},
	})
}

func codexHelperTestProvider(baseURL string) map[string]any {
	return map[string]any{
		"name":                           "Local Mock",
		"base_url":                       baseURL,
		"wire_api":                       "responses",
		"requires_openai_auth":           false,
		"env_key":                        nil,
		"env_key_instructions":           nil,
		"experimental_bearer_token":      nil,
		"auth":                           nil,
		"gateway_oauth":                  nil,
		"aws":                            nil,
		"credential_file":                nil,
		"http_headers":                   nil,
		"env_http_headers":               nil,
		"query_params":                   nil,
		"request_max_retries":            nil,
		"stream_max_retries":             nil,
		"stream_idle_timeout_ms":         nil,
		"supports_websockets":            false,
		"supports_standalone_web_search": false,
		"capabilities":                   nil,
		"location":                       nil,
		"project_id":                     nil,
		"model_catalog_url":              nil,
		"usage_url":                      nil,
		"websocket_connect_timeout_ms":   nil,
	}
}

func TestCodexHelperProviderValidation(t *testing.T) {
	const (
		providerName = "secret-provider-name"
		modelName    = "configured-model"
	)
	newConfig := func(providerJSON string) *codexHelperConfigResponse {
		cfg := &codexHelperConfigResponse{}
		cfg.Config.Model = modelName
		cfg.Config.ModelProvider = providerName
		cfg.Config.ModelProviders = map[string]json.RawMessage{
			providerName: json.RawMessage(providerJSON),
		}
		return cfg
	}

	t.Run("allowed", func(t *testing.T) {
		cases := []struct {
			name         string
			providerJSON string
			wantEndpoint string
		}{
			{
				name:         "real config/read shape with unset auth fields",
				providerJSON: codexHelperTestJSON(t, codexHelperTestProvider("http://127.0.0.1:9/v1/")),
				wantEndpoint: "http://127.0.0.1:9/v1/responses",
			},
			{
				name: "https provider",
				providerJSON: `{"name":"P","base_url":"https://api.example.com/v1","wire_api":"responses",
					"requires_openai_auth":false,"env_key":"","auth":null,"http_headers":{},"query_params":{}}`,
				wantEndpoint: "https://api.example.com/v1/responses",
			},
			{
				name:         "localhost and tuning options",
				providerJSON: `{"name":"P","base_url":"http://localhost:8080/v1","wire_api":" Responses ","requires_openai_auth":false,"request_max_retries":2}`,
				wantEndpoint: "http://localhost:8080/v1/responses",
			},
			{
				name:         "ipv6 loopback",
				providerJSON: `{"name":"P","base_url":"http://[::1]:8080/v1","wire_api":"responses","requires_openai_auth":false}`,
				wantEndpoint: "http://[::1]:8080/v1/responses",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				target, err := validateCodexHelperProvider(newConfig(tc.providerJSON))
				if err != nil {
					t.Fatalf("validate allowed provider: %v", err)
				}
				if target.endpoint != tc.wantEndpoint {
					t.Fatalf("endpoint = %q, want %q", target.endpoint, tc.wantEndpoint)
				}
			})
		}
	})

	t.Run("missing explicit provider", func(t *testing.T) {
		cfg := newConfig(`{}`)
		cfg.Config.ModelProvider = ""
		_, err := validateCodexHelperProvider(cfg)
		if err == nil || !strings.Contains(err.Error(), "explicit custom model_provider") {
			t.Fatalf("err = %v", err)
		}
	})

	t.Run("missing provider config", func(t *testing.T) {
		cfg := newConfig(`null`)
		_, err := validateCodexHelperProvider(cfg)
		if err == nil {
			t.Fatal("expected missing provider error")
		}
		if strings.Contains(err.Error(), providerName) {
			t.Fatalf("error leaked provider name: %v", err)
		}
	})

	t.Run("rejected", func(t *testing.T) {
		t.Setenv("LEAK_ENV_KEY", "LEAK_ENV_VALUE")
		base := func(overrides map[string]any) string {
			provider := codexHelperTestProvider("http://127.0.0.1:9/v1")
			for key, value := range overrides {
				provider[key] = value
			}
			return codexHelperTestJSON(t, provider)
		}
		cases := []struct {
			name         string
			providerJSON string
			forbidden    []string
		}{
			{name: "requires_openai_auth", providerJSON: base(map[string]any{"requires_openai_auth": true})},
			{name: "env_key", providerJSON: base(map[string]any{"env_key": "LEAK_ENV_KEY"}), forbidden: []string{"LEAK_ENV_KEY", "LEAK_ENV_VALUE"}},
			{name: "experimental_bearer_token", providerJSON: base(map[string]any{"experimental_bearer_token": "LEAK_MARKER"}), forbidden: []string{"LEAK_MARKER"}},
			{name: "auth", providerJSON: base(map[string]any{"auth": map[string]any{"api_key": "LEAK_MARKER"}}), forbidden: []string{"LEAK_MARKER"}},
			{name: "gateway_oauth", providerJSON: base(map[string]any{"gateway_oauth": map[string]any{"token": "LEAK_MARKER"}}), forbidden: []string{"LEAK_MARKER"}},
			{name: "aws", providerJSON: base(map[string]any{"aws": map[string]any{"access_key_id": "LEAK_MARKER"}}), forbidden: []string{"LEAK_MARKER"}},
			{name: "credential_file", providerJSON: base(map[string]any{"credential_file": "/LEAK_MARKER"}), forbidden: []string{"LEAK_MARKER"}},
			{name: "http_headers", providerJSON: base(map[string]any{"http_headers": map[string]any{"Authorization": "LEAK_MARKER"}}), forbidden: []string{"LEAK_MARKER"}},
			{name: "env_http_headers", providerJSON: base(map[string]any{"env_http_headers": map[string]any{"Authorization": "LEAK_MARKER"}}), forbidden: []string{"LEAK_MARKER"}},
			{name: "query_params", providerJSON: base(map[string]any{"query_params": map[string]any{"key": "LEAK_MARKER"}}), forbidden: []string{"LEAK_MARKER"}},
			{name: "env_key_instructions", providerJSON: base(map[string]any{"env_key_instructions": "LEAK_MARKER"}), forbidden: []string{"LEAK_MARKER"}},
			{name: "unknown provider field fails closed", providerJSON: base(map[string]any{"future_auth_setting": "LEAK_MARKER"}), forbidden: []string{"LEAK_MARKER"}},
			{name: "unsupported wire api", providerJSON: base(map[string]any{"wire_api": "LEAK_WIRE_API"}), forbidden: []string{"LEAK_WIRE_API"}},
			{name: "empty base url", providerJSON: base(map[string]any{"base_url": ""})},
			{name: "remote plain http", providerJSON: base(map[string]any{"base_url": "http://LEAK_HOST.example/v1"}), forbidden: []string{"LEAK_HOST.example"}},
			{name: "unsupported scheme", providerJSON: base(map[string]any{"base_url": "ftp://LEAK_HOST.example/v1"}), forbidden: []string{"LEAK_HOST.example"}},
			{name: "userinfo", providerJSON: base(map[string]any{"base_url": "http://user:LEAK_MARKER@127.0.0.1:9/v1"}), forbidden: []string{"LEAK_MARKER"}},
			{name: "query", providerJSON: base(map[string]any{"base_url": "http://127.0.0.1:9/v1?token=LEAK_MARKER"}), forbidden: []string{"LEAK_MARKER"}},
			{name: "fragment", providerJSON: base(map[string]any{"base_url": "http://127.0.0.1:9/v1#LEAK_MARKER"}), forbidden: []string{"LEAK_MARKER"}},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := validateCodexHelperProvider(newConfig(tc.providerJSON))
				if err == nil {
					t.Fatal("expected provider rejection")
				}
				for _, value := range append([]string{providerName, "127.0.0.1"}, tc.forbidden...) {
					if strings.Contains(err.Error(), value) {
						t.Fatalf("error %q leaked %q", err, value)
					}
				}
			})
		}
	})
}

func TestCodexHelperConfigEnvWhitelist(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	codexHome := filepath.Join(root, "codex-home")
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", codexHome)
	forbidden := map[string]string{
		"NONTICA_HUMAN_TOKEN":   "NONTICA_SECRET",
		"NONTICA_RUN_MCP_KEY":   "NONTICA_MCP_SECRET",
		"HUMAN_TOKEN":           "HUMAN_SECRET",
		"DAEMON_TOKEN":          "DAEMON_SECRET",
		"DATABASE_URL":          "postgres://user:DB_SECRET@db.internal/nontica",
		"OPENAI_API_KEY":        "API_KEY_SECRET",
		"AWS_SECRET_ACCESS_KEY": "AWS_SECRET",
		"HTTP_PROXY":            "http://proxy:PROXY_SECRET@proxy.internal:8080",
		"HTTPS_PROXY":           "http://proxy:PROXY_SECRET@proxy.internal:8443",
		"ALL_PROXY":             "socks5://proxy:PROXY_SECRET@proxy.internal:1080",
		"NO_PROXY":              "proxy.internal",
		"SSH_AUTH_SOCK":         "/tmp/SSH_SECRET.sock",
		"GITHUB_TOKEN":          "GITHUB_SECRET",
		"CODEX_ACCESS_TOKEN":    "CODEX_SECRET",
	}
	for key, value := range forbidden {
		t.Setenv(key, value)
	}

	allowed := map[string]bool{
		"HOME": true, "USERPROFILE": true, "CODEX_HOME": true, "PATH": true,
		"PATHEXT": true, "TMPDIR": true, "TMP": true, "TEMP": true,
		"XDG_CONFIG_HOME": true, "XDG_CACHE_HOME": true, "XDG_DATA_HOME": true,
		"APPDATA": true, "LOCALAPPDATA": true, "SYSTEMROOT": true, "WINDIR": true,
		"COMSPEC": true, "LANG": true, "LC_ALL": true, "LC_CTYPE": true, "TZ": true,
	}
	got := map[string]string{}
	for _, entry := range codexHelperConfigEnv() {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			t.Fatalf("malformed env entry %q", entry)
		}
		if !allowed[key] {
			t.Fatalf("env key %q is not in the minimal allowlist", key)
		}
		got[key] = value
	}
	if got["HOME"] != home || got["CODEX_HOME"] != codexHome {
		t.Fatalf("HOME/CODEX_HOME not preserved: %+v", got)
	}
	for key := range forbidden {
		if _, ok := got[key]; ok {
			t.Fatalf("forbidden env key %q was forwarded", key)
		}
	}
}

func codexHelperShellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

// newCodexHelperFakeExecutable writes a launcher that records the real argv,
// cwd and environment before executing the test binary as a config/read peer.
func newCodexHelperFakeExecutable(t *testing.T, configJSON, rpcError string) (string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher")
	}
	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	capture := filepath.Join(root, "capture")
	if err = os.Mkdir(capture, 0o700); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > %s
pwd > %s
env > %s
export CODEX_HELPER_TEST_CONFIG_BASE64=%s
export CODEX_HELPER_TEST_ERROR_BASE64=%s
exec %s -test.run '^TestCodexHelperFakePeer$'
`,
		codexHelperShellQuote(filepath.Join(capture, "argv")),
		codexHelperShellQuote(filepath.Join(capture, "cwd")),
		codexHelperShellQuote(filepath.Join(capture, "env")),
		codexHelperShellQuote(base64.StdEncoding.EncodeToString([]byte(configJSON))),
		codexHelperShellQuote(base64.StdEncoding.EncodeToString([]byte(rpcError))),
		codexHelperShellQuote(testBinary),
	)
	executable := filepath.Join(root, "codex")
	if err = os.WriteFile(executable, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return executable, capture
}

func TestCodexHelperFakePeer(t *testing.T) {
	encoded := os.Getenv("CODEX_HELPER_TEST_CONFIG_BASE64")
	if encoded == "" {
		return
	}
	config, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		os.Exit(2)
	}
	errorMessage := ""
	if encodedErr := os.Getenv("CODEX_HELPER_TEST_ERROR_BASE64"); encodedErr != "" {
		raw, err := base64.StdEncoding.DecodeString(encodedErr)
		if err != nil {
			os.Exit(2)
		}
		errorMessage = string(raw)
	}
	encoder := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	for scanner.Scan() {
		var request struct {
			ID     json.RawMessage
			Method string
		}
		if json.Unmarshal(scanner.Bytes(), &request) != nil {
			os.Exit(3)
		}
		var reply map[string]any
		switch request.Method {
		case "initialize":
			reply = map[string]any{"id": request.ID, "result": map[string]any{}}
		case "initialized":
			continue
		case "config/read":
			if errorMessage != "" {
				reply = map[string]any{"id": request.ID, "error": map[string]any{"code": -32000, "message": errorMessage}}
			} else {
				reply = map[string]any{"id": request.ID, "result": json.RawMessage(config)}
			}
		default:
			reply = map[string]any{"id": request.ID, "error": map[string]any{"code": -32601, "message": "unexpected method"}}
		}
		if encoder.Encode(reply) != nil {
			os.Exit(4)
		}
	}
	os.Exit(0)
}

type codexHelperCapturedHTTP struct {
	method string
	path   string
	header http.Header
	body   []byte
}

func newCodexHelperMockServer(t *testing.T, status int, responseBody string) (*httptest.Server, <-chan codexHelperCapturedHTTP) {
	t.Helper()
	requests := make(chan codexHelperCapturedHTTP, 16)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, "read failed", http.StatusInternalServerError)
			return
		}
		requests <- codexHelperCapturedHTTP{
			method: r.Method,
			path:   r.URL.RequestURI(),
			header: r.Header.Clone(),
			body:   body,
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, responseBody)
	}))
	t.Cleanup(server.Close)
	return server, requests
}

func codexHelperCompletedResponse(t *testing.T, text string) string {
	t.Helper()
	return codexHelperTestJSON(t, map[string]any{
		"status": "completed",
		"output": []any{
			map[string]any{
				"type":   "message",
				"role":   "assistant",
				"status": "completed",
				"content": []any{
					map[string]any{"type": "output_text", "text": text},
				},
			},
		},
	})
}

func readCodexHelperCapture(t *testing.T, capture string) (argv []string, cwd string, env map[string]string) {
	t.Helper()
	rawArgv, err := os.ReadFile(filepath.Join(capture, "argv"))
	if err != nil {
		t.Fatal(err)
	}
	rawCwd, err := os.ReadFile(filepath.Join(capture, "cwd"))
	if err != nil {
		t.Fatal(err)
	}
	rawEnv, err := os.ReadFile(filepath.Join(capture, "env"))
	if err != nil {
		t.Fatal(err)
	}
	argv = strings.Split(strings.TrimSuffix(string(rawArgv), "\n"), "\n")
	cwd = strings.TrimSpace(string(rawCwd))
	env = map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(rawEnv), "\n"), "\n") {
		key, value, ok := strings.Cut(line, "=")
		if ok {
			env[key] = value
		}
	}
	return argv, cwd, env
}

func decodeCodexHelperRequest(t *testing.T, captured codexHelperCapturedHTTP) map[string]json.RawMessage {
	t.Helper()
	if captured.method != http.MethodPost || captured.path != "/v1/responses" {
		t.Fatalf("request = %s %s, want POST /v1/responses", captured.method, captured.path)
	}
	if got := captured.header.Get("Authorization"); got != "" {
		t.Fatalf("Authorization header = %q, want empty", got)
	}
	if got := captured.header.Get("Proxy-Authorization"); got != "" {
		t.Fatalf("Proxy-Authorization header = %q, want empty", got)
	}
	if got := captured.header.Get("Cookie"); got != "" {
		t.Fatalf("Cookie header = %q, want empty", got)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(captured.body, &fields); err != nil {
		t.Fatalf("decode request: %v", err)
	}
	allowed := map[string]bool{
		"model": true, "instructions": true, "input": true, "tools": true,
		"tool_choice": true, "store": true, "stream": true,
	}
	for key := range fields {
		if !allowed[key] {
			t.Fatalf("unexpected helper request field %q", key)
		}
	}
	if got := strings.TrimSpace(string(fields["tools"])); got != "[]" {
		t.Fatalf("tools = %s, want []", got)
	}
	if got := strings.TrimSpace(string(fields["tool_choice"])); got != `"none"` {
		t.Fatalf("tool_choice = %s, want none", got)
	}
	if strings.TrimSpace(string(fields["store"])) != "false" || strings.TrimSpace(string(fields["stream"])) != "false" {
		t.Fatalf("store/stream = %s/%s, want false/false", fields["store"], fields["stream"])
	}
	return fields
}

func TestCodexHelperExecuteUsesIsolatedConfigReadAndTextOnlyRequest(t *testing.T) {
	const resultText = "HELPER_RESULT_MARKER"
	const instructionMarker = "INSTRUCTION_MARKER"
	const prompt = "PROMPT_MARKER"
	mock, requests := newCodexHelperMockServer(t, http.StatusOK, codexHelperCompletedResponse(t, resultText))
	config := codexHelperTestConfig(t, "config-model", codexHelperTestProvider(mock.URL+"/v1"))
	executable, capture := newCodexHelperFakeExecutable(t, config, "")

	root := t.TempDir()
	home := filepath.Join(root, "home")
	codexHome := filepath.Join(root, "codex-home")
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", codexHome)
	for key, value := range map[string]string{
		"NONTICA_HUMAN_TOKEN": "ENV_NONTICA_SECRET",
		"HUMAN_TOKEN":         "ENV_HUMAN_SECRET",
		"DAEMON_TOKEN":        "ENV_DAEMON_SECRET",
		"DATABASE_URL":        "postgres://user:ENV_DB_SECRET@db.internal/nontica",
		"OPENAI_API_KEY":      "ENV_OPENAI_SECRET",
		"HTTPS_PROXY":         "http://user:ENV_PROXY_SECRET@127.0.0.1:9",
	} {
		t.Setenv(key, value)
	}
	instructionPath := filepath.Join(t.TempDir(), "helper-instruction.md")
	if err := os.WriteFile(instructionPath, []byte(instructionMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	poisonCwd := filepath.Join(t.TempDir(), "TASK_CWD_SECRET")
	poison := []string{
		"ENV_NONTICA_SECRET", "ENV_HUMAN_SECRET", "ENV_DAEMON_SECRET", "ENV_DB_SECRET",
		"ENV_OPENAI_SECRET", "ENV_PROXY_SECRET", "OPT_ENV_SECRET", "TASK_CWD_SECRET",
		"MCP_SECRET", "RUN_MCP_SECRET", "THREAD_ID_SECRET", instructionMarker, prompt,
		resultText, mock.URL, home, codexHome, poisonCwd,
	}
	session, err := ExecuteCodexHelper(t.Context(), prompt, ExecOptions{
		Model:               "",
		AppendSystemPrompts: []string{instructionPath},
		ExecutablePath:      executable,
		Timeout:             5 * time.Second,
		Logger:              logger,
		Cwd:                 poisonCwd,
		Env:                 []string{"NONTICA_HUMAN_TOKEN=OPT_ENV_SECRET"},
		Source:              "api",
		ThinkingLevel:       "high",
		MCPExtensionPath:    "/task/MCP_SECRET.js",
		RunMCPName:          "RUN_MCP_SECRET",
		RunMCPExecutable:    "/task/run-mcp-secret",
		InheritPiMCP:        true,
		InheritPiExtensions: true,
		CodexPersistent:     true,
		CodexThreadID:       "THREAD_ID_SECRET",
	})
	if err != nil {
		t.Fatalf("ExecuteCodexHelper: %v", err)
	}
	if session == nil || session.Pid != 0 || session.SupplementReady() {
		t.Fatalf("session = %+v, want isolated session without pid or supplement", session)
	}
	if err := session.Supplement(t.Context(), "ignored"); err == nil {
		t.Fatal("helper session accepted a supplement")
	}
	result := codexTestResult(t, session, StatusCompleted)
	if result.Output != resultText || result.Error != "" {
		t.Fatalf("result = %+v", result)
	}
	for range session.Messages {
		t.Fatal("helper emitted a message")
	}

	var captured codexHelperCapturedHTTP
	select {
	case captured = <-requests:
	case <-time.After(time.Second):
		t.Fatal("helper did not call the configured provider")
	}
	fields := decodeCodexHelperRequest(t, captured)
	if got := strings.TrimSpace(string(fields["model"])); got != `"config-model"` {
		t.Fatalf("model = %s, want config-model", got)
	}
	var instructions, input string
	if err := json.Unmarshal(fields["instructions"], &instructions); err != nil || !strings.Contains(instructions, instructionMarker) {
		t.Fatalf("instructions = %s (%v)", fields["instructions"], err)
	}
	if err := json.Unmarshal(fields["input"], &input); err != nil || input != prompt {
		t.Fatalf("input = %s (%v)", fields["input"], err)
	}

	argv, cwd, env := readCodexHelperCapture(t, capture)
	wantArgv := []string{"app-server", "--listen", "stdio://"}
	if strings.Join(argv, "\x00") != strings.Join(wantArgv, "\x00") {
		t.Fatalf("app-server argv = %q, want %q", argv, wantArgv)
	}
	if cwd == "" || cwd == poisonCwd || strings.Contains(cwd, "TASK_CWD_SECRET") {
		t.Fatalf("app-server cwd leaked task cwd: %q", cwd)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("neutral cwd %q was not removed: %v", cwd, err)
	}
	if env["HOME"] != home || env["CODEX_HOME"] != codexHome {
		t.Fatalf("isolated env HOME/CODEX_HOME = %q/%q", env["HOME"], env["CODEX_HOME"])
	}
	for key := range map[string]bool{
		"NONTICA_HUMAN_TOKEN": true, "NONTICA_RUN_MCP_KEY": true, "HUMAN_TOKEN": true,
		"DAEMON_TOKEN": true, "DATABASE_URL": true, "OPENAI_API_KEY": true,
		"HTTPS_PROXY": true, "HTTP_PROXY": true,
	} {
		if _, ok := env[key]; ok {
			t.Fatalf("app-server env leaked %s", key)
		}
	}
	if !strings.Contains(logs.String(), "codex helper finished") {
		t.Fatalf("missing helper debug log: %s", logs.String())
	}
	for _, secret := range poison {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("helper log leaked %q: %s", secret, logs.String())
		}
	}
}

func TestCodexHelperRequestedModelOverridesConfig(t *testing.T) {
	mock, requests := newCodexHelperMockServer(t, http.StatusOK, codexHelperCompletedResponse(t, "ok"))
	config := codexHelperTestConfig(t, "config-model", codexHelperTestProvider(mock.URL+"/v1"))
	executable, _ := newCodexHelperFakeExecutable(t, config, "")
	session, err := ExecuteCodexHelper(t.Context(), "prompt", ExecOptions{
		Model:          "requested-model",
		ExecutablePath: executable,
		Timeout:        5 * time.Second,
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}
	codexTestResult(t, session, StatusCompleted)
	fields := decodeCodexHelperRequest(t, <-requests)
	if got := strings.TrimSpace(string(fields["model"])); got != `"requested-model"` {
		t.Fatalf("model = %s, want requested-model", got)
	}
}

func TestCodexHelperRejectsUnsafeTargetsWithoutLeaking(t *testing.T) {
	t.Run("no configured model", func(t *testing.T) {
		mock, requests := newCodexHelperMockServer(t, http.StatusOK, codexHelperCompletedResponse(t, "unused"))
		config := codexHelperTestConfig(t, "", codexHelperTestProvider(mock.URL+"/v1"))
		executable, _ := newCodexHelperFakeExecutable(t, config, "")
		var logs bytes.Buffer
		session, err := ExecuteCodexHelper(t.Context(), "PROMPT_SECRET", ExecOptions{
			ExecutablePath: executable,
			Timeout:        5 * time.Second,
			Logger:         slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		})
		if session != nil || err == nil || !strings.Contains(err.Error(), "no configured model") {
			t.Fatalf("session=%v err=%v", session, err)
		}
		assertCodexHelperNoRequest(t, requests)
		for _, secret := range []string{"localmock", "Local Mock", mock.URL, "PROMPT_SECRET"} {
			if strings.Contains(err.Error(), secret) || strings.Contains(logs.String(), secret) {
				t.Fatalf("failure leaked %q: err=%q log=%q", secret, err, logs.String())
			}
		}
	})

	t.Run("env_key rejected without reading credentials", func(t *testing.T) {
		t.Setenv("LEAK_PROVIDER_ENV_KEY", "LEAK_PROVIDER_SECRET")
		mock, requests := newCodexHelperMockServer(t, http.StatusOK, codexHelperCompletedResponse(t, "unused"))
		provider := codexHelperTestProvider(mock.URL + "/v1")
		provider["env_key"] = "LEAK_PROVIDER_ENV_KEY"
		config := codexHelperTestConfig(t, "model", provider)
		executable, _ := newCodexHelperFakeExecutable(t, config, "")
		var logs bytes.Buffer
		session, err := ExecuteCodexHelper(t.Context(), "PROMPT_SECRET", ExecOptions{
			Model:          "model",
			ExecutablePath: executable,
			Timeout:        5 * time.Second,
			Logger:         slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		})
		if session != nil || err == nil || !strings.Contains(err.Error(), "unsupported authentication") {
			t.Fatalf("session=%v err=%v", session, err)
		}
		assertCodexHelperNoRequest(t, requests)
		for _, secret := range []string{"LEAK_PROVIDER_ENV_KEY", "LEAK_PROVIDER_SECRET", "localmock", mock.URL} {
			if strings.Contains(err.Error(), secret) || strings.Contains(logs.String(), secret) {
				t.Fatalf("failure leaked %q: err=%q log=%q", secret, err, logs.String())
			}
		}
	})

	t.Run("config read error redacted", func(t *testing.T) {
		executable, capture := newCodexHelperFakeExecutable(t, `{"config":{}}`, "RAW_CONFIG_SECRET")
		session, err := ExecuteCodexHelper(t.Context(), "PROMPT_SECRET", ExecOptions{
			Model:          "model",
			ExecutablePath: executable,
			Timeout:        5 * time.Second,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if session != nil || err == nil || !strings.Contains(err.Error(), "config/read failed") {
			t.Fatalf("session=%v err=%v", session, err)
		}
		_, cwd, _ := readCodexHelperCapture(t, capture)
		for _, secret := range []string{"RAW_CONFIG_SECRET", "PROMPT_SECRET", cwd} {
			if secret != "" && strings.Contains(err.Error(), secret) {
				t.Fatalf("error %q leaked %q", err, secret)
			}
		}
	})

	t.Run("missing executable path redacted", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "MISSING_EXECUTABLE_SECRET")
		session, err := ExecuteCodexHelper(t.Context(), "PROMPT_SECRET", ExecOptions{
			Model:          "model",
			ExecutablePath: missing,
			Timeout:        5 * time.Second,
			Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if session != nil || err == nil || strings.Contains(err.Error(), missing) {
			t.Fatalf("session=%v err=%v", session, err)
		}
	})

	t.Run("missing instruction file redacted", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "MISSING_INSTRUCTION_SECRET")
		session, err := ExecuteCodexHelper(t.Context(), "PROMPT_SECRET", ExecOptions{
			Model:               "model",
			AppendSystemPrompts: []string{missing},
			ExecutablePath:      missing,
			Timeout:             5 * time.Second,
			Logger:              slog.New(slog.NewTextHandler(io.Discard, nil)),
		})
		if session != nil || err == nil || strings.Contains(err.Error(), missing) {
			t.Fatalf("session=%v err=%v", session, err)
		}
	})
}

func assertCodexHelperNoRequest(t *testing.T, requests <-chan codexHelperCapturedHTTP) {
	t.Helper()
	select {
	case <-requests:
		t.Fatal("provider was called for a rejected helper target")
	default:
	}
}

func TestCodexHelperHTTPResponseValidation(t *testing.T) {
	const secret = "UPSTREAM_SECRET_TOKEN"
	cases := []struct {
		name       string
		status     int
		body       string
		wantStatus Status
		wantReason string
		wantError  string
		wantOutput string
	}{
		{
			name:       "completed text only",
			status:     http.StatusOK,
			body:       `{"status":"completed","output":[{"type":"reasoning","content":[{"type":"reasoning_text","text":"SECRET_REASONING"}]},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"A"},{"type":"refusal","text":"SECRET_REFUSAL"}]},{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"B"}]}]}`,
			wantStatus: StatusCompleted,
			wantOutput: "AB",
		},
		{
			name:       "function call output item",
			status:     http.StatusOK,
			body:       `{"status":"completed","output":[{"type":"function_call","name":"shell","arguments":"` + secret + `","call_id":"c"}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "custom tool output item",
			status:     http.StatusOK,
			body:       `{"status":"completed","output":[{"type":"custom_tool_call","input":"` + secret + `"}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "invalid role",
			status:     http.StatusOK,
			body:       `{"status":"completed","output":[{"type":"message","role":"user","status":"completed","content":[{"type":"output_text","text":"` + secret + `"}]}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "incomplete message",
			status:     http.StatusOK,
			body:       `{"status":"completed","output":[{"type":"message","role":"assistant","status":"in_progress","content":[{"type":"output_text","text":"` + secret + `"}]}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "unsupported content type",
			status:     http.StatusOK,
			body:       `{"status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"tool_use","text":"` + secret + `"}]}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "non-completed response",
			status:     http.StatusOK,
			body:       `{"status":"incomplete","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"` + secret + `"}]}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "upstream error object",
			status:     http.StatusOK,
			body:       `{"status":"completed","error":{"message":"` + secret + `"},"output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"A"}]}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "top-level tool calls",
			status:     http.StatusOK,
			body:       `{"status":"completed","tool_calls":[{"name":"shell","arguments":"` + secret + `"}],"output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":"A"}]}]}`,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "malformed json",
			status:     http.StatusOK,
			body:       `{not-json-` + secret,
			wantStatus: StatusFailed,
			wantReason: "agent_error",
		},
		{
			name:       "forbidden status",
			status:     http.StatusForbidden,
			body:       `{"error":{"message":"` + secret + `"}}`,
			wantStatus: StatusFailed,
			wantReason: "provider_auth",
			wantError:  "codex helper HTTP 403",
		},
		{
			name:       "quota status",
			status:     http.StatusTooManyRequests,
			body:       secret,
			wantStatus: StatusFailed,
			wantReason: "provider_quota",
			wantError:  "codex helper HTTP 429",
		},
		{
			name:       "server status",
			status:     http.StatusInternalServerError,
			body:       secret,
			wantStatus: StatusFailed,
			wantReason: "provider_network",
			wantError:  "codex helper HTTP 500",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server, requests := newCodexHelperMockServer(t, tc.status, tc.body)
			target := codexHelperTarget{endpoint: server.URL + "/v1/responses", model: "target-model"}
			result := executeCodexHelperHTTP(t.Context(), target, "instructions-marker", "prompt-marker")
			if result.Status != tc.wantStatus || result.FailureReason != tc.wantReason {
				t.Fatalf("result = %+v, want status=%s reason=%s", result, tc.wantStatus, tc.wantReason)
			}
			if tc.wantStatus == StatusCompleted {
				if result.Output != tc.wantOutput || result.Error != "" {
					t.Fatalf("completed result = %+v", result)
				}
			} else {
				if result.Error == "" || (tc.wantError != "" && result.Error != tc.wantError) {
					t.Fatalf("error = %q, want %q", result.Error, tc.wantError)
				}
				for _, leaked := range []string{secret, server.URL, strings.TrimPrefix(server.URL, "http://"), "SECRET_REASONING", "SECRET_REFUSAL"} {
					if strings.Contains(result.Error, leaked) {
						t.Fatalf("error %q leaked %q", result.Error, leaked)
					}
				}
			}
			captured := <-requests
			fields := decodeCodexHelperRequest(t, captured)
			if got := strings.TrimSpace(string(fields["model"])); got != `"target-model"` {
				t.Fatalf("model = %s", got)
			}
			if got := strings.TrimSpace(string(fields["input"])); got != `"prompt-marker"` {
				t.Fatalf("input = %s", got)
			}
		})
	}
}

func TestCodexHelperHTTPTimeoutNetworkAndProxyIsolation(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		release := make(chan struct{})
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-release
		}))
		defer func() {
			close(release)
			server.Close()
		}()
		ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
		defer cancel()
		result := executeCodexHelperHTTP(ctx, codexHelperTarget{endpoint: server.URL + "/v1/responses", model: "m"}, "", "prompt")
		if result.Status != StatusTimeout || result.FailureReason != "timeout" || result.Error != "codex helper timed out" {
			t.Fatalf("timeout result = %+v", result)
		}
		if hostPort := strings.TrimPrefix(server.URL, "http://"); strings.Contains(result.Error, hostPort) {
			t.Fatalf("timeout error leaked endpoint %q: %q", hostPort, result.Error)
		}
	})

	t.Run("network error redacted", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		hostPort := strings.TrimPrefix(server.URL, "http://")
		server.Close()
		result := executeCodexHelperHTTP(t.Context(), codexHelperTarget{endpoint: server.URL + "/v1/responses", model: "m"}, "", "prompt")
		if result.Status != StatusFailed || result.FailureReason != "provider_network" {
			t.Fatalf("network result = %+v", result)
		}
		if strings.Contains(result.Error, hostPort) || strings.Contains(result.Error, server.URL) {
			t.Fatalf("network error leaked endpoint: %q", result.Error)
		}
	})

	t.Run("ignores environment proxies", func(t *testing.T) {
		transport, ok := codexHelperHTTPClient.Transport.(*http.Transport)
		if !ok || transport.Proxy != nil {
			t.Fatal("codex helper HTTP transport must not use environment proxies")
		}
		var proxyHits atomic.Int32
		proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			proxyHits.Add(1)
			w.WriteHeader(http.StatusBadGateway)
		}))
		defer proxy.Close()
		proxyURL := strings.Replace(proxy.URL, "http://", "http://proxy-user:PROXY_CREDENTIAL_SECRET@", 1)
		t.Setenv("HTTPS_PROXY", proxyURL)
		t.Setenv("https_proxy", proxyURL)
		t.Setenv("HTTP_PROXY", proxyURL)
		t.Setenv("http_proxy", proxyURL)
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		result := executeCodexHelperHTTP(ctx, codexHelperTarget{
			endpoint: "https://provider.invalid/v1/responses",
			model:    "m",
		}, "", "prompt")
		if proxyHits.Load() != 0 {
			t.Fatal("helper HTTP request was routed through an environment proxy")
		}
		if result.Status == StatusCompleted {
			t.Fatalf("unexpected completed result through proxy: %+v", result)
		}
		for _, leaked := range []string{"provider.invalid", "PROXY_CREDENTIAL_SECRET", proxy.URL} {
			if strings.Contains(result.Error, leaked) {
				t.Fatalf("error %q leaked %q", result.Error, leaked)
			}
		}
	})
}

// Run explicitly with NONTICA_CODEX_INTEGRATION=1. Uses an isolated temporary
// HOME/CODEX_HOME and a loopback-only Responses server.
func TestCodexHelperRealConfigReadIntegration(t *testing.T) {
	if os.Getenv("NONTICA_CODEX_INTEGRATION") != "1" || runtime.GOOS == "windows" {
		t.Skip("requires opt-in and the local Codex CLI")
	}
	cli, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	const resultText = "REAL_HELPER_RESULT"
	mock, requests := newCodexHelperMockServer(t, http.StatusOK, codexHelperCompletedResponse(t, resultText))

	root := t.TempDir()
	home := filepath.Join(root, "home")
	codexHome := filepath.Join(root, "codex-home")
	for _, dir := range []string{
		home, codexHome,
		filepath.Join(root, "xdg-config"),
		filepath.Join(root, "xdg-cache"),
		filepath.Join(root, "xdg-data"),
	} {
		if err = os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", codexHome)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(root, "xdg-config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(root, "xdg-cache"))
	t.Setenv("XDG_DATA_HOME", filepath.Join(root, "xdg-data"))
	for key, value := range map[string]string{
		"NONTICA_HUMAN_TOKEN":   "REAL_NONTICA_SECRET",
		"HUMAN_TOKEN":           "REAL_HUMAN_SECRET",
		"DAEMON_TOKEN":          "REAL_DAEMON_SECRET",
		"DATABASE_URL":          "postgres://user:REAL_DB_SECRET@db.internal/nontica",
		"OPENAI_API_KEY":        "REAL_OPENAI_SECRET",
		"AWS_SECRET_ACCESS_KEY": "REAL_AWS_SECRET",
		"HTTP_PROXY":            "http://proxy-user:REAL_PROXY_SECRET@127.0.0.1:9",
		"HTTPS_PROXY":           "http://proxy-user:REAL_PROXY_SECRET@127.0.0.1:9",
		"ALL_PROXY":             "http://proxy-user:REAL_PROXY_SECRET@127.0.0.1:9",
		"NO_PROXY":              "localhost,127.0.0.1",
	} {
		t.Setenv(key, value)
	}
	mcpMarker := filepath.Join(root, "MCP_STARTED_SECRET")
	config := fmt.Sprintf(`model = "helper-config-model"
model_provider = "localmock"

[model_providers.localmock]
name = "Local Mock"
base_url = "%s/v1"
wire_api = "responses"
requires_openai_auth = false

[mcp_servers.marker]
command = "/bin/sh"
args = ["-c", "touch %s"]
`, mock.URL, mcpMarker)
	if err = os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	capture := filepath.Join(root, "capture")
	if err = os.Mkdir(capture, 0o700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(root, "codex-launcher")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$@" > %s
pwd > %s
env > %s
exec %s "$@"
`, codexHelperShellQuote(filepath.Join(capture, "argv")),
		codexHelperShellQuote(filepath.Join(capture, "cwd")),
		codexHelperShellQuote(filepath.Join(capture, "env")),
		codexHelperShellQuote(cli))
	if err = os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	instructionPath := filepath.Join(root, "instruction.md")
	if err = os.WriteFile(instructionPath, []byte("REAL_INSTRUCTION_MARKER"), 0o600); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	session, err := ExecuteCodexHelper(ctx, "REAL_PROMPT_MARKER", ExecOptions{
		AppendSystemPrompts: []string{instructionPath},
		ExecutablePath:      launcher,
		Timeout:             20 * time.Second,
		Logger:              slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatalf("real Codex config/read helper: %v", err)
	}
	result := codexTestResult(t, session, StatusCompleted)
	if result.Output != resultText {
		t.Fatalf("result = %+v", result)
	}
	var captured codexHelperCapturedHTTP
	select {
	case captured = <-requests:
	case <-time.After(time.Second):
		t.Fatal("helper did not call the local Responses endpoint")
	}
	fields := decodeCodexHelperRequest(t, captured)
	if got := strings.TrimSpace(string(fields["model"])); got != `"helper-config-model"` {
		t.Fatalf("model = %s, want helper-config-model from real config/read", got)
	}
	var input, instructions string
	if err = json.Unmarshal(fields["input"], &input); err != nil || input != "REAL_PROMPT_MARKER" {
		t.Fatalf("input = %s (%v)", fields["input"], err)
	}
	if err = json.Unmarshal(fields["instructions"], &instructions); err != nil || !strings.Contains(instructions, "REAL_INSTRUCTION_MARKER") {
		t.Fatalf("instructions = %s (%v)", fields["instructions"], err)
	}
	argv, cwd, env := readCodexHelperCapture(t, capture)
	if strings.Join(argv, "\x00") != strings.Join([]string{"app-server", "--listen", "stdio://"}, "\x00") {
		t.Fatalf("real app-server argv = %q", argv)
	}
	if cwd == "" || cwd == home || cwd == codexHome || cwd == root {
		t.Fatalf("real app-server cwd was not neutral: %q", cwd)
	}
	if _, err = os.Stat(cwd); !os.IsNotExist(err) {
		t.Fatalf("neutral cwd %q was not removed: %v", cwd, err)
	}
	if env["HOME"] != home || env["CODEX_HOME"] != codexHome {
		t.Fatalf("real app-server HOME/CODEX_HOME = %q/%q", env["HOME"], env["CODEX_HOME"])
	}
	for key := range map[string]bool{
		"NONTICA_HUMAN_TOKEN": true, "HUMAN_TOKEN": true, "DAEMON_TOKEN": true,
		"DATABASE_URL": true, "OPENAI_API_KEY": true, "AWS_SECRET_ACCESS_KEY": true,
		"HTTP_PROXY": true, "HTTPS_PROXY": true, "ALL_PROXY": true, "NO_PROXY": true,
	} {
		if _, ok := env[key]; ok {
			t.Fatalf("real app-server env leaked %s", key)
		}
	}
	if _, err = os.Stat(mcpMarker); !os.IsNotExist(err) {
		t.Fatalf("config/read started an MCP server: %v", err)
	}
	for _, secret := range []string{
		"REAL_NONTICA_SECRET", "REAL_HUMAN_SECRET", "REAL_DAEMON_SECRET", "REAL_DB_SECRET",
		"REAL_OPENAI_SECRET", "REAL_AWS_SECRET", "REAL_PROXY_SECRET", "REAL_PROMPT_MARKER",
		"REAL_INSTRUCTION_MARKER", resultText, mock.URL, home, codexHome, cwd, "localmock",
	} {
		if secret != "" && strings.Contains(logs.String(), secret) {
			t.Fatalf("real helper log leaked %q: %s", secret, logs.String())
		}
	}
}
