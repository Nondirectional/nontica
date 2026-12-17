package agent

import (
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"
)

// Pass the per-run server directly in the thread/start or thread/resume
// request. This keeps its key out of argv, the app-server process environment,
// model shell commands, and other servers' inherited environments.
func codexRunMCP(opts ExecOptions) (map[string]any, error) {
	env := make(map[string]string, 2)
	for _, kv := range opts.Env {
		k, v, ok := strings.Cut(kv, "=")
		if ok && (k == "NONTICA_RUN_MCP_URL" || k == "NONTICA_RUN_MCP_KEY") {
			env[k] = v
		}
	}
	suffix, parseErr := hex.DecodeString(strings.TrimPrefix(opts.RunMCPName, "nontica_"))
	if !strings.HasPrefix(opts.RunMCPName, "nontica_") || parseErr != nil || len(suffix) != 6 || !filepath.IsAbs(opts.RunMCPExecutable) || env["NONTICA_RUN_MCP_URL"] == "" || env["NONTICA_RUN_MCP_KEY"] == "" {
		return nil, errors.New("invalid run MCP configuration")
	}
	return map[string]any{"mcp_servers." + opts.RunMCPName: map[string]any{
		"command": opts.RunMCPExecutable, "args": []string{"mcp"}, "env": env, "enabled": true, "required": true,
	}}, nil
}
