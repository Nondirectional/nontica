package agent

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// TestParseCommandsResponse pins the pi → agent.CommandInfo mapping: pi emits camelCase
// (sourceInfo.baseDir, top-level source) while the wire is snake_case, and only
// the response matching our request id counts. pi's own error text must win
// over the exit status the caller would otherwise report.
func TestParseCommandsResponse(t *testing.T) {
	tests := []struct {
		name       string
		line       string
		wantFound  bool
		wantErr    string
		wantLen    int
		wantSource string
	}{
		{
			name:      "unrelated event frame is ignored",
			line:      `{"type":"extension_ui_request","requestId":"x"}`,
			wantFound: false,
		},
		{
			name:      "response for another request is ignored",
			line:      `{"id":"other","type":"response","command":"get_commands","success":true,"data":{"commands":[{"name":"nope"}]}}`,
			wantFound: false,
		},
		{
			name:      "response without our id is ignored even if the command matches",
			line:      `{"type":"response","command":"get_commands","success":true,"data":{"commands":[{"name":"review"}]}}`,
			wantFound: false,
		},
		{
			name:      "not json",
			line:      `not json at all`,
			wantFound: false,
		},
		{
			name:      "pi failure carries pi's text",
			line:      `{"id":"cmds","type":"response","command":"get_commands","success":false,"error":"skill dir missing"}`,
			wantFound: true,
			wantErr:   "skill dir missing",
		},
		{
			name:      "empty catalog is a real answer",
			line:      `{"id":"cmds","type":"response","command":"get_commands","success":true,"data":{"commands":[]}}`,
			wantFound: true,
			wantLen:   0,
		},
		{
			name: "camelCase frame maps onto the wire shape",
			line: `{"id":"cmds","type":"response","command":"get_commands","success":true,"data":{"commands":[` +
				`{"name":"review","description":"审查改动","source":"prompt","sourceInfo":{"path":"/home/u/.pi/agent/prompts/review.md","source":"prompt","scope":"user","origin":"top-level","baseDir":"/home/u/.pi/agent/prompts"}},` +
				`{"name":"skill:deploy","source":"skill","sourceInfo":{"path":"/repo/.pi/skills/deploy","scope":"project","origin":"top-level"}}]}}`,
			wantFound: true,
			wantLen:   2,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			commands, found, err := parseCommandsResponse([]byte(tc.line))
			if found != tc.wantFound {
				t.Fatalf("found = %v, want %v (err=%v)", found, tc.wantFound, err)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want it to contain %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if len(commands) != tc.wantLen {
				t.Fatalf("commands = %+v, want %d entries", commands, tc.wantLen)
			}
			if tc.wantLen != 2 {
				return
			}
			want := CommandInfo{
				Name:        "review",
				Description: "审查改动",
				Source:      "prompt",
				Path:        "/home/u/.pi/agent/prompts/review.md",
				Scope:       "user",
				Origin:      "top-level",
			}
			if commands[0] != want {
				t.Fatalf("commands[0] = %+v, want %+v", commands[0], want)
			}
			// A skill without a description / origin still maps, and the
			// grouping falls back to sourceInfo.source.
			if commands[1].Name != "skill:deploy" || commands[1].Source != "skill" || commands[1].Scope != "project" {
				t.Fatalf("commands[1] = %+v", commands[1])
			}
		})
	}
}

// commandExchangeCall is what the stubbed process seam recorded.
type commandExchangeCall struct {
	binary string
	args   []string
	dir    string
	env    []string
}

// stubCommandExchange replaces the process seam for one test and returns the
// recorded call. internal/agent tests must never need a real pi.
func stubCommandExchange(t *testing.T, lines []string, err error) *commandExchangeCall {
	t.Helper()
	call := &commandExchangeCall{}
	original := piCommandExchangeRun
	piCommandExchangeRun = func(_ context.Context, binary string, args []string, dir string, env []string, _ *slog.Logger) ([]string, error) {
		call.binary = binary
		call.args = args
		call.dir = dir
		call.env = env
		return lines, err
	}
	t.Cleanup(func() { piCommandExchangeRun = original })
	return call
}

func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag {
			return true
		}
	}
	return false
}

// TestListCommandsProbeArgv pins the argv the probe runs with: the same trust
// and skill flags a real task gets (that is what decides the catalog), but
// --no-session / --offline and no prompt files, model or thinking override. A
// leftover session path would make a probe write into a conversation's session
// file, which the run path locks — a probe must never be able to do that.
func TestListCommandsProbeArgv(t *testing.T) {
	call := stubCommandExchange(t, []string{
		`{"id":"cmds","type":"response","command":"get_commands","success":true,"data":{"commands":[{"name":"review","source":"prompt"}]}}`,
	}, nil)

	// A daemon-owned NONTICA_* override must not ride along into the probe (the
	// MCP extension would read it); opts.Env is the only sanctioned source.
	t.Setenv("NONTICA_DAEMON_TOKEN", "leaked-secret")

	commands, err := ListCommands(context.Background(), "/usr/local/bin/pi", ExecOptions{
		Cwd:                 "/repo",
		SessionPath:         "/home/u/.nontica/pi-sessions/conversation-c1.jsonl",
		AppendSystemPrompts: []string{"/tmp/brief.md"},
		Model:               "anthropic/claude-sonnet",
		ThinkingLevel:       "high",
		ExtraArgs:           []string{"--verbose"},
		Skills:              []string{"/repo/.pi/skills/deploy"},
		InheritPiExtensions: true,
		InheritPiMCP:        true,
		Env:                 []string{"NONTICA_MCP_SERVERS=[]"},
		Logger:              slog.New(slog.NewTextHandler(testWriter{t}, &slog.HandlerOptions{Level: slog.LevelDebug})),
	})
	if err != nil {
		t.Fatalf("ListCommands: %v", err)
	}
	if len(commands) != 1 || commands[0].Name != "review" {
		t.Fatalf("commands = %+v", commands)
	}
	if call.binary != "/usr/local/bin/pi" || call.dir != "/repo" {
		t.Fatalf("binary = %q, dir = %q", call.binary, call.dir)
	}

	wantArgs := []string{
		"--mode", "rpc",
		"--no-session",
		// InheritPiExtensions drops --no-extensions, the inherited MCP drops
		// --no-mcp: both change which commands exist, so they must survive.
		"--approve",
		"--skill", "/repo/.pi/skills/deploy",
		"--offline",
	}
	if strings.Join(call.args, " ") != strings.Join(wantArgs, " ") {
		t.Fatalf("argv = %q, want %q", call.args, wantArgs)
	}
	for _, forbidden := range []string{"--session", "--append-system-prompt", "--model", "--thinking", "--verbose", "--no-extensions", "--no-mcp"} {
		if hasFlag(call.args, forbidden) {
			t.Fatalf("argv must not carry %q: %q", forbidden, call.args)
		}
	}

	// The child env is the daemon's own environment minus every NONTICA_*
	// entry, plus opts.Env — so exactly one NONTICA_ key survives, and it is
	// ours.
	nonticaKeys := 0
	for _, kv := range call.env {
		if strings.HasPrefix(kv, "NONTICA_") {
			nonticaKeys++
			if kv != "NONTICA_MCP_SERVERS=[]" {
				t.Fatalf("unexpected NONTICA_* entry in the probe env: %q", kv)
			}
		}
	}
	if nonticaKeys != 1 {
		t.Fatalf("probe env carries %d NONTICA_* entries, want 1 (from opts.Env): %q", nonticaKeys, call.env)
	}
}

// TestListCommandsFailures distinguishes the three failure modes the daemon
// only logs about: a process error, a silent pi (no response frame at all) and
// pi's own success:false.
func TestListCommandsFailures(t *testing.T) {
	t.Run("process error", func(t *testing.T) {
		stubCommandExchange(t, nil, errTestProbeStart)
		if _, err := ListCommands(context.Background(), "pi", ExecOptions{}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Fatalf("err = %v, want the process error", err)
		}
	})
	t.Run("no response frame", func(t *testing.T) {
		stubCommandExchange(t, []string{`{"type":"session","id":"s1"}`}, nil)
		if _, err := ListCommands(context.Background(), "pi", ExecOptions{}); err == nil {
			t.Fatal("a probe without a response frame must fail")
		}
	})
	t.Run("pi reported failure", func(t *testing.T) {
		stubCommandExchange(t, []string{
			`{"id":"cmds","type":"response","command":"get_commands","success":false,"error":"no skills"}`,
		}, nil)
		_, err := ListCommands(context.Background(), "pi", ExecOptions{})
		if err == nil || !strings.Contains(err.Error(), "no skills") {
			t.Fatalf("err = %v, want pi's error text", err)
		}
	})
}

// errTestProbeStart stands in for "pi could not be started".
var errTestProbeStart = errors.New("pi probe boom")

// testWriter keeps the probe's Debug output out of the test log without
// discarding the content, so a failing assertion can still show it.
type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}
