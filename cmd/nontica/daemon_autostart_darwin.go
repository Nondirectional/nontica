//go:build darwin

// Adapted from multica server/cmd/multica/cmd_daemon_autostart_darwin.go (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License; see LICENSE.

package main

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
)

func platformAutostartSupported() bool { return true }

func launchAgentPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", launchAgentLabel+".plist"), nil
}

// platformWriteAutostart writes (or refreshes) the LaunchAgent. A file at our
// path that lacks the marker is the user's own agent and is never touched.
func platformWriteAutostart(spec autostartSpec) (autostartState, bool, error) {
	path, err := launchAgentPath()
	if err != nil {
		return autostartState{}, false, err
	}
	content := launchAgentPlistContent(spec)
	previous, readErr := os.ReadFile(path)
	if readErr == nil && !launchAgentManaged(previous) {
		return autostartState{Present: true, Managed: false, Mechanism: autostartMechanismLaunchd, Location: path}, false, errAutostartUnmanaged
	}
	changed := readErr != nil || string(previous) != content
	if changed {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return autostartState{}, false, err
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			return autostartState{}, false, err
		}
	}
	// Best-effort: clears a per-label `launchctl disable`, starts nothing.
	_, _ = runCommand("launchctl", "enable", "gui/"+strconv.Itoa(os.Getuid())+"/"+launchAgentLabel)
	return autostartState{
		Present:   true,
		Enabled:   true,
		Managed:   true,
		Mechanism: autostartMechanismLaunchd,
		Location:  path,
		Command:   autostartCommandDisplay(spec),
	}, changed, nil
}

// platformRemoveAutostart deletes the plist and deliberately does NOT
// `launchctl bootout`: disable means "don't start at the next login", not
// "kill the daemon that is running right now".
func platformRemoveAutostart() (autostartState, bool, error) {
	path, err := launchAgentPath()
	if err != nil {
		return autostartState{}, false, err
	}
	state := autostartState{Mechanism: autostartMechanismLaunchd, Location: path}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state, false, nil
	}
	if err != nil {
		return state, false, err
	}
	if !launchAgentManaged(content) {
		state.Present = true
		return state, false, errAutostartUnmanaged
	}
	if err := os.Remove(path); err != nil {
		return state, false, err
	}
	return state, true, nil
}

func platformReadAutostart() (autostartState, error) {
	path, err := launchAgentPath()
	if err != nil {
		return autostartState{}, err
	}
	state := autostartState{Mechanism: autostartMechanismLaunchd, Location: path}
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	state.Present = true
	state.Enabled = true // the plist's presence is what launchd honors at login
	state.Managed = launchAgentManaged(content)
	state.Command = launchAgentStoredCommand(content)
	return state, nil
}

func platformStartAutostart(out io.Writer) error {
	state, err := platformReadAutostart()
	if err != nil {
		return err
	}
	if !state.Present {
		return errors.New("尚未启用：请先执行 nontica daemon autostart enable")
	}
	domain := "gui/" + strconv.Itoa(os.Getuid())
	if out2, err := runCommand("launchctl", "kickstart", "-k", domain+"/"+launchAgentLabel); err != nil {
		return autostartCommandFailure("launchctl kickstart -k "+domain+"/"+launchAgentLabel, err, out2)
	}
	_, err = fmt.Fprintln(out, "已启动：launchctl print "+domain+"/"+launchAgentLabel)
	return err
}
