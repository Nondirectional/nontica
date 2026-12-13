package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// pi command catalog probe (12-13-composer-slash-commands).
//
// What the composer may complete with a leading `/` is decided on the daemon
// machine: the runtime user's prompt templates / skills / extension commands,
// the trusted project directory's `.pi/` resources, and the agent's skills /
// extension switches. The server cannot see any of that, so the daemon asks pi
// itself with one short-lived RPC process and reports the answer.
//
// The argv must match what a real task run sees (buildPiArgs), otherwise the
// list would miss the agent's skills or its MCP / extension commands. The flags
// that are dropped are the ones that provably do not change which commands
// exist: a session file, the prompt files, and model / thinking selection.

// commandProbeTimeout bounds one get_commands round trip. Wider than the model
// probe (30s) is not needed — but narrower is wrong: a first run loads every
// extension and skill directory before it can answer, so 20s is the floor.
const commandProbeTimeout = 20 * time.Second

// piCommandRequestID is the RPC id stamped on the request frame. Responses are
// matched by this id (not by the command name alone) so an extension's own
// get_commands answer cannot be mistaken for pi's.
const piCommandRequestID = "cmds"

// CommandInfo is one entry of pi's get_commands answer in the agent layer's
// own vocabulary. internal/agent imports nothing else from the repo
// (directory-structure.md), so the wire shape lives in protocol.CommandInfo
// and the daemon maps between the two — the same split as RuntimeModel in
// pi_models.go.
type CommandInfo struct {
	Name        string
	Description string
	Source      string
	Path        string
	Scope       string
	Origin      string
}

// piRPCCommand mirrors the camelCase keys pi emits for one command. It is kept
// separate from CommandInfo so pi's serialisation and the
// server/desktop wire shape (snake_case) can evolve independently; the golden
// fixture of that mapping is TestParseCommandsResponse.
type piRPCCommand struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Source is pi's own grouping: "prompt" (a /template), "skill"
	// (/skill:<name>) or "extension" (registered by an extension module).
	Source     string `json:"source"`
	SourceInfo struct {
		Path string `json:"path"`
		// Source repeats the grouping inside sourceInfo; it is the fallback
		// when the top-level field is missing.
		Source string `json:"source"`
		// Scope is where the command was found: user / project / temporary.
		Scope string `json:"scope"`
		// Origin distinguishes top-level commands from package-provided ones.
		Origin string `json:"origin"`
		// BaseDir is deliberately not carried into CommandInfo: the
		// menu never shows it.
		BaseDir string `json:"baseDir"`
	} `json:"sourceInfo"`
}

func (c piRPCCommand) toCommandInfo() CommandInfo {
	source := c.Source
	if source == "" {
		source = c.SourceInfo.Source
	}
	return CommandInfo{
		Name:        c.Name,
		Description: c.Description,
		Source:      source,
		Path:        c.SourceInfo.Path,
		Scope:       c.SourceInfo.Scope,
		Origin:      c.SourceInfo.Origin,
	}
}

// piCommandFrame is one stdout line of `pi --mode rpc` as far as get_commands
// is concerned; every other frame (session events, extension UI requests) is
// ignored by the parser.
type piCommandFrame struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	Command string `json:"command"`
	Success bool   `json:"success"`
	Error   string `json:"error"`
	Data    struct {
		Commands []piRPCCommand `json:"commands"`
	} `json:"data"`
}

// parseCommandsResponse inspects one stdout line. found is false for every
// frame that is not the reply to our request (they are ignored, not errors);
// when found is true err carries pi's own failure text, which names the real
// problem (bad config, extension crash) and beats the exit status.
func parseCommandsResponse(line []byte) (commands []CommandInfo, found bool, err error) {
	var frame piCommandFrame
	if unmarshalErr := json.Unmarshal(line, &frame); unmarshalErr != nil {
		return nil, false, nil
	}
	if frame.Type != "response" || frame.ID != piCommandRequestID {
		return nil, false, nil
	}
	if !frame.Success {
		if frame.Error == "" {
			return nil, true, errors.New("pi get_commands failed")
		}
		return nil, true, fmt.Errorf("pi get_commands failed: %s", frame.Error)
	}
	commands = make([]CommandInfo, 0, len(frame.Data.Commands))
	for _, c := range frame.Data.Commands {
		commands = append(commands, c.toCommandInfo())
	}
	return commands, true, nil
}

// commandExchangeFunc is the process seam: start pi, write the get_commands
// request, and return the stdout lines it emitted. Tests replace
// piCommandExchangeRun with a fake, so internal/agent never needs a real pi.
type commandExchangeFunc func(ctx context.Context, binary string, args []string, dir string, env []string, logger *slog.Logger) ([]string, error)

// piCommandExchangeRun owns the process plumbing; a variable so the unit tests
// can stub it.
var piCommandExchangeRun commandExchangeFunc = runPiCommandExchange

// ListCommands asks pi, running with the same configuration a task run would
// use, which commands exist. The answer is the daemon's only source of truth
// for the composer's slash-command menu.
//
// A probe is not a run: SessionPath / AppendSystemPrompts / Model /
// ThinkingLevel / ExtraArgs are cleared and --offline is appended, because none
// of them changes which commands exist and a session file must never be
// created (or resumed) by a probe.
func ListCommands(ctx context.Context, executable string, opts ExecOptions) ([]CommandInfo, error) {
	if strings.TrimSpace(executable) == "" {
		executable = "pi"
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	probeOpts := opts
	probeOpts.SessionPath = ""
	probeOpts.AppendSystemPrompts = nil
	probeOpts.Model = ""
	probeOpts.ThinkingLevel = ""
	probeOpts.ExtraArgs = nil
	probeOpts.EnableTaskSupplement = false
	probeOpts.Timeout = 0
	probeOpts.IdleWatchdogTimeout = 0

	args := append(buildPiArgs(probeOpts), "--offline")

	// Same environment contract as a task run: the daemon's own NONTICA_*
	// overrides are stripped, opts.Env is the only sanctioned source (the MCP
	// extension reads NONTICA_MCP_SERVERS from here).
	env := append(filteredEnv(os.Environ(), "NONTICA_"), opts.Env...)

	probeCtx, cancel := context.WithTimeout(ctx, commandProbeTimeout)
	defer cancel()

	lines, err := piCommandExchangeRun(probeCtx, executable, args, opts.Cwd, env, logger)
	if err != nil {
		return nil, err
	}
	for _, line := range lines {
		commands, found, parseErr := parseCommandsResponse([]byte(line))
		if !found {
			continue
		}
		if parseErr != nil {
			return nil, parseErr
		}
		return commands, nil
	}
	if ctxErr := probeCtx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	return nil, errors.New("pi did not answer get_commands")
}

// runPiCommandExchange starts one pi RPC process, sends
// {"id":"cmds","type":"get_commands"} and returns every stdout line until the
// process ends. It mirrors the model probe: a ctx timeout SIGKILLs the whole
// process group, WaitDelay is the backstop for a pipe a group-escaped
// descendant still holds, stderr is forwarded line by line to Debug, and stdin
// is closed right after the write (pi exits on EOF — without the close it would
// stay alive until the ctx timeout).
func runPiCommandExchange(ctx context.Context, binary string, args []string, dir string, env []string, logger *slog.Logger) ([]string, error) {
	if logger == nil {
		logger = slog.Default()
	}
	path, err := exec.LookPath(binary)
	if err != nil {
		return nil, fmt.Errorf("pi executable not found: %w", err)
	}

	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir = dir
	cmd.Env = env
	// A probe has no state to release, so the ctx deadline kills the process
	// group outright (negative pid reaches pi's helper processes too).
	cmd.Cancel = func() error {
		signalProcessGroup(cmd, syscall.SIGKILL)
		return nil
	}
	cmd.WaitDelay = 10 * time.Second
	configureProcessGroup(cmd)

	stdout, pipeErr := cmd.StdoutPipe()
	if pipeErr != nil {
		return nil, fmt.Errorf("pi stdout pipe: %w", pipeErr)
	}
	stderr, pipeErr := cmd.StderrPipe()
	if pipeErr != nil {
		_ = stdout.Close()
		return nil, fmt.Errorf("pi stderr pipe: %w", pipeErr)
	}
	stdin, pipeErr := cmd.StdinPipe()
	if pipeErr != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("pi stdin pipe: %w", pipeErr)
	}

	if startErr := cmd.Start(); startErr != nil {
		_ = stdout.Close()
		_ = stderr.Close()
		_ = stdin.Close()
		return nil, fmt.Errorf("start pi: %w", startErr)
	}
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(newLogWriter(logger, "[pi:commands] "), stderr)
	}()
	// The kill above cannot unblock a scanner waiting on a pipe that an escaped
	// descendant still holds; close the pipes ourselves once the kill had time
	// to land.
	if ctxDone := ctx.Done(); ctxDone != nil {
		go func() {
			<-ctxDone
			time.Sleep(cmd.WaitDelay)
			_ = stdout.Close()
			_ = stderr.Close()
		}()
	}

	request := fmt.Sprintf("{\"id\":%q,\"type\":\"get_commands\"}\n", piCommandRequestID)
	_, writeErr := io.WriteString(stdin, request)
	_ = stdin.Close()
	if writeErr != nil {
		// pi died before reading the request: reap it and drain so the daemon
		// (long-lived) accumulates neither zombies nor file descriptors.
		_, _ = io.Copy(io.Discard, stdout)
		<-stderrDone
		_ = cmd.Wait()
		return nil, fmt.Errorf("write get_commands: %w", writeErr)
	}

	lines := make([]string, 0, 16)
	scanner := bufio.NewScanner(stdout)
	// One get_commands answer is small, but extension start-up frames can carry
	// large payloads; the default 64 KiB limit would abort the scan instead of
	// skipping them.
	scanner.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	// exec forbids Wait while a pipe copy is outstanding, and pi dies with EPIPE
	// if stdout stops being read: drain on a parse/scanner failure too.
	if scanner.Err() != nil {
		_, _ = io.Copy(io.Discard, stdout)
	}
	<-stderrDone
	waitErr := cmd.Wait()
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if waitErr != nil && len(lines) == 0 {
		return nil, fmt.Errorf("pi --mode rpc exited: %w", waitErr)
	}
	return lines, nil
}
