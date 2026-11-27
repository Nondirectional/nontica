// Autostart spec/state shape and systemdExecArg adapted from multica server/cmd/multica/cmd_daemon_autostart.go (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License; see LICENSE.

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
)

// autostartMarker is the ownership marker: the first line of every unit and
// .desktop file nontica writes. A file at our path that lacks it was written
// by the user and is never overwritten or removed.
const autostartMarker = "# managed by nontica daemon autostart"

// Mechanisms reported by `status --json`.
const (
	autostartMechanismSystemd = "systemd"
	autostartMechanismXDG     = "xdg-autostart"
	autostartMechanismLaunchd = "launchd"
)

var (
	errAutostartUnmanaged   = errors.New("existing file is not managed by nontica; refusing to overwrite or remove it")
	errAutostartUnsupported = errors.New("daemon autostart is not supported on this platform")
)

// autostartSpec is the login command that gets registered: the absolute
// executable plus the arguments that reproduce `daemon start --foreground`
// outside a terminal, and the PATH frozen into the registration so that pi
// (nvm, a user-level bin directory) stays discoverable there.
type autostartSpec struct {
	Exe     string
	Args    []string
	PathEnv string
}

// autostartState is the platform-agnostic view of the autostart entry.
// Location is populated even when nothing is registered: it names the file
// `enable` would write, so `status` answers "where would this go?".
type autostartState struct {
	Present   bool   `json:"present,omitempty"`
	Enabled   bool   `json:"enabled"`
	Managed   bool   `json:"managed,omitempty"`
	Mechanism string `json:"mechanism"`
	Location  string `json:"location,omitempty"`
	Command   string `json:"command,omitempty"`
	Note      string `json:"note,omitempty"`
}

// Platform seams. Each GOOS build defines the platform* functions; they are
// variables so tests can exercise the flows without touching the developer's
// real systemd user directory or LaunchAgents folder.
var (
	autostartSupported = platformAutostartSupported
	writeAutostart     = platformWriteAutostart
	removeAutostart    = platformRemoveAutostart
	readAutostart      = platformReadAutostart
	startAutostart     = platformStartAutostart
)

// commandRunner runs a system command and returns its combined output.
type commandRunner func(name string, args ...string) (string, error)

var (
	runCommand  commandRunner = defaultRunCommand
	execCommand               = exec.Command
)

func defaultRunCommand(name string, args ...string) (string, error) {
	out, err := execCommand(name, args...).CombinedOutput()
	return string(out), err
}

// autostartCommentMarked reports whether a unit / .desktop file body carries
// the ownership marker on any line.
func autostartCommentMarked(content string) bool {
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, autostartMarker) {
			return true
		}
	}
	return false
}

// storedLine extracts the value of `key=` from a unit / .desktop file.
func storedLine(content, key string) string {
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, key+"=") {
			return strings.TrimPrefix(line, key+"=")
		}
	}
	return ""
}

// autostartCommandDisplay renders a spec as a readable command line. The
// registration formats keep argv structured (no shell quoting applies), so a
// plain join is the honest rendering.
func autostartCommandDisplay(spec autostartSpec) string {
	return strings.Join(append([]string{spec.Exe}, spec.Args...), " ")
}

// expandHome expands a leading "~/" or a bare "~" to the home directory. The
// service manager runs without a shell, so the path must be absolute.
func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
		return path
	}
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, strings.TrimPrefix(path, "~/"))
}

// buildAutostartSpec resolves the current binary and freezes the login
// command. A relative --config path is made absolute against the cwd.
func buildAutostartSpec(configPath string) (autostartSpec, error) {
	exe, err := os.Executable()
	if err != nil {
		return autostartSpec{}, fmt.Errorf("resolve executable: %w", err)
	}
	if exe, err = filepath.Abs(exe); err != nil {
		return autostartSpec{}, fmt.Errorf("resolve executable: %w", err)
	}
	args := []string{"daemon", "start", "--foreground"}
	if configPath != "" {
		abs, err := filepath.Abs(expandHome(configPath))
		if err != nil {
			return autostartSpec{}, fmt.Errorf("resolve config path: %w", err)
		}
		args = append(args, "--config", abs)
	}
	return autostartSpec{Exe: exe, Args: args, PathEnv: os.Getenv("PATH")}, nil
}

func autostartCommandFailure(what string, err error, output string) error {
	if output = strings.TrimSpace(output); output != "" {
		return fmt.Errorf("%s failed: %w (%s)", what, err, output)
	}
	return fmt.Errorf("%s failed: %w", what, err)
}

// autostartErrWithPath names the file a platform call refused to touch, so
// the user is not left with a bare "existing file is not managed" error.
func autostartErrWithPath(state autostartState, err error) error {
	if state.Location == "" || errors.Is(err, errAutostartUnsupported) {
		return err
	}
	return fmt.Errorf("%s: %w", state.Location, err)
}

func newDaemonAutostartCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "autostart",
		Short: "Register the daemon as a login service",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(newDaemonAutostartEnableCmd(), newDaemonAutostartDisableCmd(), newDaemonAutostartStatusCmd(), newDaemonAutostartStartCmd())
	return cmd
}

func newDaemonAutostartEnableCmd() *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:   "enable",
		Short: "Write the login service (does not start the daemon)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !autostartSupported() {
				return errAutostartUnsupported
			}
			spec, err := buildAutostartSpec(configPath)
			if err != nil {
				return err
			}
			state, changed, err := writeAutostart(spec)
			if err != nil {
				return autostartErrWithPath(state, err)
			}
			out := cmd.OutOrStdout()
			if changed {
				_, err = fmt.Fprintf(out, "已写入 %s（%s）\n", state.Location, state.Mechanism)
			} else {
				_, err = fmt.Fprintf(out, "%s 已是最新，未改动\n", state.Location)
			}
			if err != nil {
				return err
			}
			switch state.Mechanism {
			case autostartMechanismSystemd:
				_, err = fmt.Fprintln(out, "登录后自动启动；不会立即启动。要现在启动：nontica daemon autostart start")
			case autostartMechanismXDG:
				_, err = fmt.Fprintln(out, "下次登录桌面会话时自动启动；不会立即启动。要现在启动：nontica daemon start --foreground")
			default:
				_, err = fmt.Fprintln(out, "登录后自动启动；不会立即启动")
			}
			if state.Note != "" {
				_, err = fmt.Fprintln(out, state.Note)
			}
			return err
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "config file to launch the daemon with (default ~/.nontica/config.yaml)")
	return cmd
}

func newDaemonAutostartDisableCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "disable",
		Short: "Remove the login service (does not stop a running daemon)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !autostartSupported() {
				return errAutostartUnsupported
			}
			state, changed, err := removeAutostart()
			if err != nil {
				return autostartErrWithPath(state, err)
			}
			out := cmd.OutOrStdout()
			if changed {
				_, err = fmt.Fprintf(out, "已移除 %s（不会停止正在运行的 daemon；如需停止：systemctl --user stop nontica-daemon）\n", state.Location)
			} else {
				_, err = fmt.Fprintln(out, "未注册，无需移除")
			}
			return err
		},
	}
}

func newDaemonAutostartStatusCmd() *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show the registration (where it would live, whether it is enabled)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !autostartSupported() {
				return errAutostartUnsupported
			}
			state, err := readAutostart()
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(state)
			}
			if state.Present {
				_, err = fmt.Fprintf(out, "已注册：%s（%s）\n", state.Location, state.Mechanism)
			} else {
				_, err = fmt.Fprintf(out, "未注册：启用后将写入 %s（%s）\n", state.Location, state.Mechanism)
			}
			if err != nil {
				return err
			}
			if state.Command != "" {
				if _, err = fmt.Fprintf(out, "命令：%s\n", state.Command); err != nil {
					return err
				}
			}
			enabled := "否"
			if state.Enabled {
				enabled = "是"
			}
			if _, err = fmt.Fprintf(out, "已启用：%s\n", enabled); err != nil {
				return err
			}
			if state.Note != "" {
				_, err = fmt.Fprintln(out, state.Note)
			}
			return err
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "output JSON")
	return cmd
}

func newDaemonAutostartStartCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "start",
		Short: "Start (or restart) the registered service now (Linux/systemd only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !autostartSupported() {
				return errAutostartUnsupported
			}
			return startAutostart(cmd.OutOrStdout())
		},
	}
}
