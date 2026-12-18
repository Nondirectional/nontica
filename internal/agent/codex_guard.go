package agent

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
)

// errCodexPolicyDenied marks a refusal caused by the unattended-run security
// policy. It must never be classified as a transport failure: a policy word
// such as "networkAccess" contains "network", which would otherwise turn a
// permanent denial into a retryable provider_network error.
var errCodexPolicyDenied = errors.New("codex policy denied")

func codexPolicyDenied(format string, args ...any) error {
	return fmt.Errorf("%w: %s", errCodexPolicyDenied, fmt.Sprintf(format, args...))
}

// Each unattended run gets its own process. Keep CODEX_HOME for same-machine
// thread recovery. Apply overrides before initialize and check their effect
// before allowing the per-run MCP server to be added to the thread.
var codexDisabledFeatures = []string{
	"hooks", "plugins", "apps", "multi_agent", "multi_agent_v2",
	"skill_mcp_dependency_install", "remote_plugin", "tool_suggest",
}

func codexGuardArgs() []string {
	args := []string{
		"-c", `web_search="disabled"`,
		"-c", `shell_environment_policy.inherit="none"`,
		"-c", "sandbox_workspace_write.exclude_slash_tmp=true",
		"-c", "sandbox_workspace_write.exclude_tmpdir_env_var=true",
	}
	for _, name := range codexDisabledFeatures {
		args = append(args, "-c", "features."+name+"=false")
	}
	return args
}

// The config may contain credentials. Return only fixed diagnostic labels.
func checkCodexAutoConfig(ctx context.Context, rpc *codexRPC, cwd string) error {
	var response struct {
		Config map[string]any `json:"config"`
	}
	if err := rpc.Call(ctx, "config/read", map[string]any{"cwd": cwd}, &response); err != nil {
		return codexPolicyDenied("cannot verify config/read")
	}
	return verifyCodexAutoConfig(response.Config)
}

func verifyCodexAutoConfig(cfg map[string]any) error {
	if cfg["web_search"] != "disabled" {
		return codexPolicyDenied("web_search must be disabled")
	}
	features, _ := cfg["features"].(map[string]any)
	for _, name := range codexDisabledFeatures {
		if features[name] != false {
			return codexPolicyDenied("cannot confirm disabled feature %s", name)
		}
	}
	servers, ok := cfg["mcp_servers"].(map[string]any)
	if _, present := cfg["mcp_servers"]; !present || (!ok && cfg["mcp_servers"] != nil) {
		return codexPolicyDenied("cannot verify inherited MCP configuration")
	}
	for _, raw := range servers {
		server, _ := raw.(map[string]any)
		if server["enabled"] != false {
			return codexPolicyDenied("inherited MCP server enabled")
		}
	}
	// Empty hook lists and a null apps._default are emitted by the CLI even
	// with no extensions configured. Unknown shapes are never approvals.
	for _, key := range []string{"hooks", "apps", "plugins", "notify", "agents", "orchestrator", "marketplaces", "profile"} {
		switch value := cfg[key].(type) {
		case nil:
			continue
		case []any:
			if len(value) == 0 {
				continue
			}
		case map[string]any:
			for name, item := range value {
				if key == "apps" && name == "_default" && item == nil {
					continue
				}
				if list, ok := item.([]any); key == "hooks" && ok && len(list) == 0 {
					continue
				}
				return codexPolicyDenied("inherited %s configuration", key)
			}
			continue
		}
		return codexPolicyDenied("inherited %s configuration", key)
	}
	return nil
}

// macOS can report /private/tmp for a workspace opened through /tmp.
func codexSamePath(a, b string) bool {
	if !filepath.IsAbs(a) || !filepath.IsAbs(b) {
		return false
	}
	if a == b {
		return true
	}
	left, err := filepath.EvalSymlinks(a)
	if err != nil {
		return false
	}
	right, err := filepath.EvalSymlinks(b)
	return err == nil && left == right
}
