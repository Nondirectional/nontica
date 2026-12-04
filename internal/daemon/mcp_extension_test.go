package daemon

import (
	"encoding/json"
	"testing"

	"nontica/internal/protocol"
)

// envEntry is one element of the NONTICA_MCP_SERVERS array: the server's name
// at the top level and its pi config object next to it.
type envEntry struct {
	Name   string
	Config map[string]any
}

func decodeMCPServersEnv(t *testing.T, raw string) []envEntry {
	t.Helper()
	var out []struct {
		Name   string          `json:"name"`
		Config json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("NONTICA_MCP_SERVERS is not a JSON array: %v\n%s", err, raw)
	}
	entries := make([]envEntry, 0, len(out))
	for _, e := range out {
		var cfg map[string]any
		if err := json.Unmarshal(e.Config, &cfg); err != nil {
			t.Fatalf("config of %q is not a JSON object: %v\n%s", e.Name, err, e.Config)
		}
		entries = append(entries, envEntry{Name: e.Name, Config: cfg})
	}
	return entries
}

func assertConfigEq(t *testing.T, label string, got, want map[string]any) {
	t.Helper()
	g, _ := json.Marshal(got)
	w, _ := json.Marshal(want)
	if string(g) != string(w) {
		t.Errorf("%s config = %s, want %s", label, g, w)
	}
}

// The whole contract of the env channel: one {name, config} per server, the
// config carrying exactly what pi expects (transport mapped, empty fields
// omitted, exposure defaulting to direct because pi's codemode default would
// hide the tools) and never the nontica-side Name field.
func TestMCPServersEnvJSON(t *testing.T) {
	servers := []protocol.MCPServerConfig{
		{
			Name:    "fs",
			Command: "npx",
			Args:    []string{"-y", "@modelcontextprotocol/server-filesystem", "/tmp/x"},
			Env:     map[string]string{"K": "V"},
			Cwd:     "/work",
		},
		{
			Name:      "remote",
			Transport: "http",
			URL:       "https://example.com/mcp",
			Headers:   map[string]string{"Authorization": "Bearer tok"},
			Exposure:  "codemode",
			Timeout:   15,
		},
		{
			Name:      "legacy",
			Transport: "streamable-http",
			URL:       "https://example.com/legacy",
		},
		{
			Name:      "local",
			Transport: "stdio",
			Command:   "./server",
		},
	}

	raw, err := mcpServersEnvJSON(servers)
	if err != nil {
		t.Fatalf("mcpServersEnvJSON: %v", err)
	}
	got := decodeMCPServersEnv(t, raw)
	if len(got) != len(servers) {
		t.Fatalf("got %d entries, want %d:\n%s", len(got), len(servers), raw)
	}
	for i, want := range []string{"fs", "remote", "legacy", "local"} {
		if got[i].Name != want {
			t.Fatalf("entry %d name = %q, want %q", i, got[i].Name, want)
		}
	}

	// stdio with no Transport set: no type field (pi infers from command),
	// empty optionals omitted, exposure defaulted to direct.
	assertConfigEq(t, "fs", got[0].Config, map[string]any{
		"command":  "npx",
		"args":     []any{"-y", "@modelcontextprotocol/server-filesystem", "/tmp/x"},
		"env":      map[string]any{"K": "V"},
		"cwd":      "/work",
		"exposure": "direct",
	})

	// http: transport mapped, headers kept, explicit exposure / timeout kept.
	assertConfigEq(t, "remote", got[1].Config, map[string]any{
		"type":     "http",
		"url":      "https://example.com/mcp",
		"headers":  map[string]any{"Authorization": "Bearer tok"},
		"exposure": "codemode",
		"timeout":  float64(15),
	})

	// streamable-http collapses onto pi's http.
	assertConfigEq(t, "legacy", got[2].Config, map[string]any{
		"type":     "http",
		"url":      "https://example.com/legacy",
		"exposure": "direct",
	})

	// An explicit stdio transport is emitted (pi would infer it anyway, but
	// the operator said so).
	assertConfigEq(t, "local", got[3].Config, map[string]any{
		"type":     "stdio",
		"command":  "./server",
		"exposure": "direct",
	})

	// The nontica-side Name is never duplicated inside the config.
	for _, e := range got {
		if _, ok := e.Config["name"]; ok {
			t.Errorf("config of %q carries a name field: %v", e.Name, e.Config)
		}
	}
}

// An empty list is still valid input for the extension: it parses "[]" and
// registers nothing. (The daemon does not send the variable at all for an
// empty list — see handleTask — but the serializer must not error.)
func TestMCPServersEnvJSONEmpty(t *testing.T) {
	for _, servers := range [][]protocol.MCPServerConfig{nil, {}} {
		raw, err := mcpServersEnvJSON(servers)
		if err != nil {
			t.Fatalf("mcpServersEnvJSON(%#v): %v", servers, err)
		}
		if raw != "[]" {
			t.Fatalf("empty list rendered as %q, want []", raw)
		}
	}
}
