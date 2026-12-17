package agent

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexRunMCPThreadOverrides(t *testing.T) {
	root := t.TempDir()
	for _, id := range []string{"", "existing"} {
		opts := ExecOptions{Cwd: root, Source: "api", CodexPersistent: true, CodexThreadID: id, RunMCPName: "nontica_012345abcdef", RunMCPExecutable: filepath.Join(root, "bin with spaces", "nontica"), Env: []string{
			"NONTICA_RUN_MCP_URL=http://127.0.0.1:12121/mcp", "NONTICA_RUN_MCP_KEY=run-private", "HUMAN_TOKEN=" + "never-pass", "NONTICA_DAEMON_TOKEN=" + "never-pass",
		}}
		params, err := codexThreadParams(opts)
		if err != nil {
			t.Fatal(err)
		}
		config := params["config"].(map[string]any)
		server := config["mcp_servers."+opts.RunMCPName].(map[string]any)
		env := server["env"].(map[string]string)
		if len(config) != 1 || !server["enabled"].(bool) || server["command"] != opts.RunMCPExecutable || strings.Join(server["args"].([]string), ",") != "mcp" || len(env) != 2 || env["NONTICA_RUN_MCP_KEY"] != "run-private" || env["NONTICA_RUN_MCP_URL"] != "http://127.0.0.1:12121/mcp" {
			t.Fatal("invalid MCP override")
		}
		delete(params, "config")
		data, err := json.Marshal(params)
		if err != nil || strings.Contains(string(data), "run-private") || strings.Contains(string(data), "never-pass") {
			t.Fatal("credential outside scoped environment")
		}
		opts.RunMCPName = "other.server"
		if _, err = codexThreadParams(opts); err == nil {
			t.Fatal("accepted unrelated config override")
		}
		opts.RunMCPName = "nontica_012345abcdef"
		opts.Env = nil
		if _, err = codexThreadParams(opts); err == nil {
			t.Fatal("accepted missing run credentials")
		}
		opts.RunMCPExecutable = ""
		plain, err := codexThreadParams(opts)
		if err != nil || plain["config"] != nil {
			t.Fatal("unexpected server for unprivileged thread")
		}
	}
}

func TestCodexRunMCPMissingDiscoveryBlocksInput(t *testing.T) {
	for _, scenario := range []string{"fresh", "resume-confirmed"} {
		t.Run(scenario, func(t *testing.T) {
			opts, journal := codexSessionPeer(t, scenario)
			if scenario != "fresh" {
				opts.CodexThreadID, opts.CodexThreadState = "thread-old", "confirmed"
			}
			opts.RunMCPName = "nontica_abcdef123456"
			opts.RunMCPExecutable = filepath.Join(opts.Cwd, "nontica")
			opts.Env = []string{"NONTICA_RUN_MCP_URL=http://127.0.0.1:12345/mcp", "NONTICA_RUN_MCP_KEY=run-private"}
			opts.RunMCPReady = func() bool { return false }
			reports := &codexThreadReports{journal: journal}
			result := runCodexSession(t, opts, reports, StatusFailed)
			if !strings.Contains(result.Error, "nontica MCP unavailable") || strings.Contains(result.Error, "run-private") {
				t.Fatalf("unexpected error %q", result.Error)
			}
			for _, line := range readCodexJournal(t, journal) {
				if strings.Contains(line, "turn/start") {
					t.Fatal("submitted input before discovery")
				}
			}
		})
	}
}
