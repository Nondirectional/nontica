package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func safeCodexTestConfig() map[string]any {
	features := map[string]any{}
	for _, name := range codexDisabledFeatures {
		features[name] = false
	}
	return map[string]any{"features": features, "web_search": "disabled", "mcp_servers": map[string]any{}}
}

func TestCodexGuardArgsAppliedBeforeInitialize(t *testing.T) {
	opts := codexPeer(t, "guard")
	opts.Source = "auto"
	path := filepath.Join(opts.Cwd, "args")
	t.Setenv("P2_TEST_ARGS", path)
	script, err := os.ReadFile(opts.ExecutablePath)
	if err != nil {
		t.Fatal(err)
	}
	capture := strings.Replace(string(script), "exec ", `printf '%s\n' "$@" > "$P2_TEST_ARGS"
exec `, 1)
	if err = os.WriteFile(opts.ExecutablePath, []byte(capture), 0700); err != nil {
		t.Fatal(err)
	}
	codexTestResult(t, codexTestSession(t, t.Context(), opts), StatusCompleted)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"features.hooks=false", "features.plugins=false", "features.apps=false",
		`web_search="disabled"`, "sandbox_workspace_write.exclude_slash_tmp=true", "sandbox_workspace_write.exclude_tmpdir_env_var=true"} {
		if !strings.Contains(string(data), "-c\n"+want+"\n") {
			t.Fatalf("missing %q in %q", want, data)
		}
	}
}

func TestCodexConfigReadRefusesInheritedCapabilities(t *testing.T) {
	if err := verifyCodexAutoConfig(safeCodexTestConfig()); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, key string
		value     any
	}{
		{"MCP", "mcp_servers", map[string]any{"legacy": map[string]any{}}},
		{"malformed MCP", "mcp_servers", true},
		{"hooks", "hooks", map[string]any{"PreToolUse": []any{"cmd"}}},
		{"notify", "notify", []any{"cmd"}},
		{"plugins", "plugins", map[string]any{"plugin": map[string]any{}}},
		{"apps", "apps", map[string]any{"app": map[string]any{}}},
		{"web", "web_search", "live"},
		{"unknown features", "features", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := safeCodexTestConfig()
			cfg[tc.key] = tc.value
			if err := verifyCodexAutoConfig(cfg); !errors.Is(err, errCodexPolicyDenied) {
				t.Fatalf("allowed %s: %v", tc.key, err)
			}
		})
	}
}

func TestCheckCodexThreadAutoResponse(t *testing.T) {
	opts := ExecOptions{Source: "auto", Cwd: "/tmp/work"}
	valid := `{"approvalPolicy":"never","sandbox":{"type":"workspaceWrite","networkAccess":false,"writableRoots":[],"excludeTmpdirEnvVar":true,"excludeSlashTmp":true},"cwd":"/tmp/work","thread":{"id":"thread-2"},"model":"m2"}`
	if _, _, err := checkCodexThread(opts, json.RawMessage(valid)); err != nil {
		t.Fatalf("valid auto response: %v", err)
	}
	for _, tc := range []struct{ name, response string }{
		{"wrong cwd", strings.Replace(valid, `"cwd":"/tmp/work"`, `"cwd":"/tmp/other"`, 1)},
		{"missing cwd", strings.Replace(valid, `,"cwd":"/tmp/work"`, "", 1)},
		{"network access", strings.Replace(valid, `"networkAccess":false`, `"networkAccess":true`, 1)},
		{"missing roots", strings.Replace(valid, `"writableRoots":[],`, "", 1)},
		{"null roots", strings.Replace(valid, `"writableRoots":[]`, `"writableRoots":null`, 1)},
		{"temporary root", strings.Replace(valid, `"writableRoots":[]`, `"writableRoots":["/private/tmp"]`, 1)},
		{"tmpdir not excluded", strings.Replace(valid, `"excludeTmpdirEnvVar":true`, `"excludeTmpdirEnvVar":false`, 1)},
		{"slash tmp not excluded", strings.Replace(valid, `"excludeSlashTmp":true`, `"excludeSlashTmp":false`, 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := checkCodexThread(opts, json.RawMessage(tc.response))
			if err == nil || !errors.Is(err, errCodexPolicyDenied) {
				t.Fatalf("want policy denial, got %v", err)
			}
			if got := codexFailure(Result{}, err).FailureReason; got != "agent_error" {
				t.Fatalf("policy error classified as %q", got)
			}
		})
	}
}

func TestCodexTurnParamsAutoRestrictions(t *testing.T) {
	params, err := codexTurnParams(codexTestThreadID, "hello", ExecOptions{Source: "auto", Cwd: "/tmp/work"})
	if err != nil {
		t.Fatal(err)
	}
	policy, ok := params["sandboxPolicy"].(map[string]any)
	if !ok || policy["networkAccess"] != false || policy["excludeTmpdirEnvVar"] != true || policy["excludeSlashTmp"] != true {
		t.Fatalf("auto turn sandbox = %#v", params["sandboxPolicy"])
	}
}

func TestCodexUnconfirmedRootsStopBeforeSubmission(t *testing.T) {
	for _, scenario := range []string{"missing_roots", "null_roots"} {
		t.Run(scenario, func(t *testing.T) {
			opts := codexPeer(t, scenario)
			reports := &codexIntegrationReports{}
			opts.Source, opts.CodexPersistent, opts.CodexThreadState = "auto", true, "fresh"
			opts.OnCodexThread = reports.callback
			result := codexTestResult(t, codexTestSession(t, t.Context(), opts), StatusFailed)
			if states, _ := reports.snapshot(); len(states) != 0 || result.FailureReason != "agent_error" || !strings.Contains(result.Error, "writableRoots") {
				t.Fatalf("states=%v, result=%+v", states, result)
			}
		})
	}
}
