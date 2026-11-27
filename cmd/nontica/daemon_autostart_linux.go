//go:build linux

// Adapted from multica server/cmd/multica/cmd_daemon_autostart_linux.go (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License; see LICENSE.

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
)

const (
	autostartUnitName = "nontica-daemon.service"
	autostartXDGName  = "nontica-daemon.desktop"
)

func platformAutostartSupported() bool { return true }

// systemdAvailable reports whether the systemctl binary is present. Presence
// is the whole test: `enable` then fails loudly if the user bus is missing,
// which beats silently registering an XDG entry systemd would ignore.
// A variable so tests can choose the systemd vs XDG path without a real bus.
var systemdAvailable = func() bool {
	_, err := exec.LookPath("systemctl")
	return err == nil
}

// configSubdir returns $XDG_CONFIG_HOME/<parts...> or ~/.config/<parts...>.
func configSubdir(parts ...string) (string, error) {
	if base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); base != "" {
		return filepath.Join(append([]string{base}, parts...)...), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(append([]string{home, ".config"}, parts...)...), nil
}

func systemdUnitPath() (string, error)  { return configSubdir("systemd", "user", autostartUnitName) }
func xdgAutostartPath() (string, error) { return configSubdir("autostart", autostartXDGName) }
func systemdWantsDir() (string, error) {
	return configSubdir("systemd", "user", "default.target.wants")
}

// writeManagedFile creates or overwrites path. An existing file must carry
// the marker, otherwise errAutostartUnmanaged and the file is left alone.
// Returns whether the content on disk changed.
func writeManagedFile(path, content string) (bool, error) {
	previous, err := os.ReadFile(path)
	if err == nil && !autostartCommentMarked(string(previous)) {
		return false, errAutostartUnmanaged
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	if string(previous) == content {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return false, err
	}
	return true, nil
}

// systemdExecArg escapes one ExecStart word: '%' is a systemd specifier and
// must be doubled, and anything whitespace/quote-bearing goes through
// systemd's C-style quoting.
func systemdExecArg(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// systemdEscapeEnvValue escapes an Environment= value that is written inside
// double quotes: there '\' and '"' are C-style escapes and '%' is a
// specifier. A '"' left unescaped would end the assignment (and let the rest
// of the value be parsed as further directives), so it must be escaped too.
func systemdEscapeEnvValue(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return strings.ReplaceAll(s, "%", "%%")
}

func systemdUnitContent(spec autostartSpec) string {
	words := make([]string, 0, len(spec.Args)+1)
	for _, arg := range append([]string{spec.Exe}, spec.Args...) {
		words = append(words, systemdExecArg(arg))
	}
	var b strings.Builder
	b.WriteString(autostartMarker + "\n")
	b.WriteString("[Unit]\nDescription=nontica daemon\nStartLimitIntervalSec=120\nStartLimitBurst=5\n\n")
	b.WriteString("[Service]\nType=simple\nExecStart=" + strings.Join(words, " ") + "\n")
	// An empty PATH would hide pi from the daemon; omit the line and let the
	// service manager supply its default instead.
	if spec.PathEnv != "" {
		b.WriteString("Environment=\"PATH=" + systemdEscapeEnvValue(spec.PathEnv) + "\"\n")
	}
	b.WriteString("Restart=on-failure\nRestartSec=5\n\n")
	b.WriteString("[Install]\nWantedBy=default.target\n")
	return b.String()
}

// xdgExecArg escapes one Exec word per the Desktop Entry spec: reserved
// characters are quoted, '%' is a field code and must be doubled.
func xdgExecArg(s string) string {
	s = strings.ReplaceAll(s, "%", "%%")
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\n\"'\\><~|&;$#()`") {
		return s
	}
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	s = strings.ReplaceAll(s, "`", "\\`")
	s = strings.ReplaceAll(s, "$", "\\$")
	return `"` + s + `"`
}

func xdgAutostartContent(spec autostartSpec) string {
	words := make([]string, 0, len(spec.Args)+1)
	for _, arg := range append([]string{spec.Exe}, spec.Args...) {
		words = append(words, xdgExecArg(arg))
	}
	var b strings.Builder
	b.WriteString(autostartMarker + "\n")
	b.WriteString("[Desktop Entry]\nType=Application\nName=nontica daemon\nComment=Register this machine and run nontica tasks\n")
	execWords := []string{"env"}
	if spec.PathEnv != "" {
		// One Exec word, escaped by the same rules as the binary and args.
		execWords = append(execWords, xdgExecArg("PATH="+spec.PathEnv))
	}
	execWords = append(execWords, words...)
	b.WriteString("Exec=" + strings.Join(execWords, " ") + "\n")
	b.WriteString("Terminal=false\nNoDisplay=true\nX-GNOME-Autostart-enabled=true\n")
	return b.String()
}

// removeManagedFile deletes path when it exists and carries the marker.
// Returns whether a file was removed.
func removeManagedFile(path string) (bool, error) {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !autostartCommentMarked(string(content)) {
		return false, errAutostartUnmanaged
	}
	if err := os.Remove(path); err != nil {
		return false, err
	}
	return true, nil
}

// systemdUnitLinked reports whether default.target.wants links to the unit.
// It is a pure filesystem check so status works over a bare SSH session
// without a user bus.
func systemdUnitLinked(unitPath string) bool {
	dir, err := systemdWantsDir()
	if err != nil {
		return false
	}
	info, err := os.Lstat(filepath.Join(dir, filepath.Base(unitPath)))
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

// lingering reports whether loginctl says Linger=yes for the current user.
func lingering() bool {
	u, err := user.Current()
	if err != nil {
		return false
	}
	out, err := runCommand("loginctl", "show-user", "--value", "-p", "Linger", u.Username)
	return err == nil && strings.TrimSpace(out) == "yes"
}

func lingerNote() string {
	if lingering() {
		return ""
	}
	return "提示：当前仅登录后启动；若要开机即启动（无人登录），执行：loginctl enable-linger $USER"
}

func platformWriteAutostart(spec autostartSpec) (autostartState, bool, error) {
	if !systemdAvailable() {
		// No systemctl: a unit file in ~/.config/systemd/user would never be
		// loaded, so register the XDG autostart entry the desktop session runs.
		xdgPath, err := xdgAutostartPath()
		if err != nil {
			return autostartState{}, false, err
		}
		changed, err := writeManagedFile(xdgPath, xdgAutostartContent(spec))
		if err != nil {
			if errors.Is(err, errAutostartUnmanaged) {
				return autostartState{Present: true, Mechanism: autostartMechanismXDG, Location: xdgPath}, false, err
			}
			return autostartState{}, false, err
		}
		return autostartState{
			Present:   true,
			Enabled:   true,
			Managed:   true,
			Mechanism: autostartMechanismXDG,
			Location:  xdgPath,
			Command:   autostartCommandDisplay(spec),
		}, changed, nil
	}
	unitPath, err := systemdUnitPath()
	if err != nil {
		return autostartState{}, false, err
	}
	changed, err := writeManagedFile(unitPath, systemdUnitContent(spec))
	if err != nil {
		if errors.Is(err, errAutostartUnmanaged) {
			return autostartState{Present: true, Mechanism: autostartMechanismSystemd, Location: unitPath}, false, err
		}
		return autostartState{}, false, err
	}
	if out, err := runCommand("systemctl", "--user", "enable", autostartUnitName); err != nil {
		return autostartState{}, false, autostartCommandFailure("systemctl --user enable "+autostartUnitName, err, out)
	}
	_, _ = runCommand("systemctl", "--user", "daemon-reload")
	// Drop a stale XDG entry from an earlier no-systemd registration.
	if xdgPath, err := xdgAutostartPath(); err == nil {
		if _, err := removeManagedFile(xdgPath); err != nil && !errors.Is(err, errAutostartUnmanaged) {
			return autostartState{}, false, err
		}
	}
	return autostartState{
		Present:   true,
		Enabled:   true,
		Managed:   true,
		Mechanism: autostartMechanismSystemd,
		Location:  unitPath,
		Command:   autostartCommandDisplay(spec),
		Note:      lingerNote(),
	}, changed, nil
}

// removeManagedFileChecked is the pre-flight of disable: the file must be
// absent or carry our marker. Checking both files before touching anything
// keeps disable all-or-nothing (a foreign desktop entry must not leave the
// unit already removed).
func removeManagedFileChecked(path string) error {
	content, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !autostartCommentMarked(string(content)) {
		return errAutostartUnmanaged
	}
	return nil
}

func platformRemoveAutostart() (autostartState, bool, error) {
	unitPath, err := systemdUnitPath()
	if err != nil {
		return autostartState{}, false, err
	}
	xdgPath, xdgErr := xdgAutostartPath()
	state := autostartState{Mechanism: autostartMechanismSystemd, Location: unitPath}
	changed := false

	unitPresent, err := existsFile(unitPath)
	if err != nil {
		return state, false, err
	}
	// A desktop entry left from a no-systemd era goes too; one without our
	// marker belongs to someone else and is reported the same way as a
	// foreign unit — before anything is removed.
	if xdgErr == nil {
		if err := removeManagedFileChecked(xdgPath); err != nil {
			return autostartState{Mechanism: autostartMechanismXDG, Location: xdgPath}, false, err
		}
	}

	if unitPresent {
		// Disable first (while the file still exists — systemctl refuses to
		// disable a unit whose file is gone) and unconditionally when systemd
		// is present: the wants link may sit under another target
		// (graphical-session.target.wants …) that systemdUnitLinked does not
		// look at, and systemctl disable clears every one of them. The file
		// itself is only removed once it is ours (checked above).
		if systemdAvailable() {
			if out, err := runCommand("systemctl", "--user", "disable", autostartUnitName); err != nil {
				return state, false, autostartCommandFailure("systemctl --user disable "+autostartUnitName, err, out)
			}
			_, _ = runCommand("systemctl", "--user", "daemon-reload")
		}
		removed, err := removeManagedFile(unitPath)
		if err != nil {
			return state, false, err
		}
		changed = removed
	}
	if xdgErr == nil {
		removed, err := removeManagedFile(xdgPath)
		if err != nil {
			return state, changed, err
		}
		if removed && !changed {
			state = autostartState{Mechanism: autostartMechanismXDG, Location: xdgPath}
		}
		changed = changed || removed
	}
	return state, changed, nil
}

func existsFile(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func platformReadAutostart() (autostartState, error) {
	unitPath, err := systemdUnitPath()
	if err != nil {
		return autostartState{}, err
	}
	state := autostartState{Mechanism: autostartMechanismSystemd, Location: unitPath}
	if content, err := os.ReadFile(unitPath); err == nil {
		state.Present = true
		state.Managed = autostartCommentMarked(string(content))
		state.Enabled = state.Managed && systemdUnitLinked(unitPath)
		state.Command = storedLine(string(content), "ExecStart")
		if !state.Managed {
			state.Note = errAutostartUnmanaged.Error()
		}
		return state, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return state, err
	}
	if xdgPath, err := xdgAutostartPath(); err == nil {
		if content, err := os.ReadFile(xdgPath); err == nil {
			state.Present = true
			state.Managed = autostartCommentMarked(string(content))
			// On a systemd host a desktop entry is stale: the next enable
			// deletes it. Only a machine without systemd actually runs it.
			state.Enabled = state.Managed && !systemdAvailable()
			state.Mechanism = autostartMechanismXDG
			state.Location = xdgPath
			state.Command = storedLine(string(content), "Exec")
			return state, nil
		}
	}
	return state, nil
}

func platformStartAutostart(out io.Writer) error {
	unitPath, err := systemdUnitPath()
	if err != nil {
		return err
	}
	state, err := platformReadAutostart()
	if err != nil {
		return err
	}
	if !state.Present || !state.Enabled {
		return fmt.Errorf("尚未启用：请先执行 nontica daemon autostart enable（%s）", unitPath)
	}
	if !systemdAvailable() {
		return errors.New("仅 systemd 方式支持立即启动；请手动运行 nontica daemon start --foreground")
	}
	// A unit stuck at the start limit refuses `restart` until reset.
	_, _ = runCommand("systemctl", "--user", "reset-failed", autostartUnitName)
	restartOut, restartErr := runCommand("systemctl", "--user", "restart", autostartUnitName)
	if restartErr != nil {
		return autostartCommandFailure("systemctl --user restart "+autostartUnitName, restartErr, restartOut)
	}
	_, err = fmt.Fprintln(out, "已启动：systemctl --user status "+autostartUnitName)
	return err
}
