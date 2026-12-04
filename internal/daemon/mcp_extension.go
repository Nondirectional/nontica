// The agent's MCP servers reach pi through the static nontica-mcp.js
// extension (assets/nontica-mcp.js, unpacked by extension_assets.go): the
// module is shared by every run and reads this run's server list from the
// NONTICA_MCP_SERVERS environment variable. All that is left on the Go side
// is serializing []MCPServerConfig into the JSON array the module parses.
package daemon

import (
	"encoding/json"
	"fmt"

	"nontica/internal/protocol"
)

// mcpServersEnvJSON renders the agent's MCP servers as the JSON array the
// static nontica-mcp.js extension reads from NONTICA_MCP_SERVERS:
// [{"name": ..., "config": {...}}, ...]. config keeps the exact shape
// mcpServerEntryJSON produces (transport mapped, empty fields omitted,
// exposure defaulting to direct). An empty list is a valid "[]" — the
// extension registers nothing.
func mcpServersEnvJSON(servers []protocol.MCPServerConfig) (string, error) {
	type entry struct {
		Name   string          `json:"name"`
		Config json.RawMessage `json:"config"`
	}
	out := make([]entry, 0, len(servers))
	for _, s := range servers {
		cfgJSON, err := mcpServerEntryJSON(s)
		if err != nil {
			return "", err
		}
		out = append(out, entry{Name: s.Name, Config: cfgJSON})
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "", fmt.Errorf("render mcp servers env: %w", err)
	}
	return string(b), nil
}

// mcpServerEntryJSON renders one server as the config object pi expects:
// every field of MCPServerConfig except Name, with transport mapped onto
// pi's own type values and empty fields omitted.
func mcpServerEntryJSON(s protocol.MCPServerConfig) ([]byte, error) {
	entry := map[string]any{}
	if t := mcpTransport(s); t != "" {
		entry["type"] = t
	}
	if s.Command != "" {
		entry["command"] = s.Command
	}
	if len(s.Args) > 0 {
		entry["args"] = s.Args
	}
	if len(s.Env) > 0 {
		entry["env"] = s.Env
	}
	if s.Cwd != "" {
		entry["cwd"] = s.Cwd
	}
	if s.URL != "" {
		entry["url"] = s.URL
	}
	if len(s.Headers) > 0 {
		entry["headers"] = s.Headers
	}
	if s.Exposure != "" {
		entry["exposure"] = s.Exposure
	} else {
		// pi's default is codemode: tools are not declared to the model and
		// only reachable from codemode scripts. An operator who configures a
		// server for an agent expects its tools to be callable, so nontica
		// defaults to direct.
		entry["exposure"] = "direct"
	}
	if s.Timeout > 0 {
		entry["timeout"] = s.Timeout
	}
	out, err := json.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("render mcp server %q: %w", s.Name, err)
	}
	return out, nil
}

// mcpTransport maps the wire transport onto pi's type field. Empty means
// "let pi infer from command / url".
func mcpTransport(s protocol.MCPServerConfig) string {
	switch s.Transport {
	case "stdio":
		return "stdio"
	case "http", "streamable-http":
		return "http"
	}
	return ""
}
