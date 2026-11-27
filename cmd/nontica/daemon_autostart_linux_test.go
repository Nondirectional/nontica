//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeSystemd records systemctl calls and maintains the wants link the way
// systemd does, so status/enable/disable can be driven without a user bus.
type fakeSystemd struct {
	calls []string
	fail  string // action that fails, e.g. "enable"
}

func (f *fakeSystemd) run(name string, args ...string) (string, error) {
	call := name + " " + strings.Join(args, " ")
	f.calls = append(f.calls, call)
	if name != "systemctl" || len(args) < 3 {
		if name == "loginctl" {
			return "no\n", nil
		}
		return "", nil
	}
	if args[1] == f.fail {
		return "boom: no bus\n", errors.New("exit status 1")
	}
	switch args[1] {
	case "enable":
		dir, _ := systemdWantsDir()
		unit, _ := systemdUnitPath()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return "", err
		}
		link := filepath.Join(dir, autostartUnitName)
		_ = os.Remove(link)
		if err := os.Symlink(unit, link); err != nil {
			return "", err
		}
	case "disable":
		dir, _ := systemdWantsDir()
		_ = os.Remove(filepath.Join(dir, autostartUnitName))
	}
	return "", nil
}

// isolate points HOME/XDG at a temp dir and installs fake runners.
func isolate(t *testing.T, withSystemd bool) *fakeSystemd {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	if !withSystemd {
		t.Setenv("PATH", t.TempDir()) // no systemctl anywhere
	}
	fake := &fakeSystemd{}
	prevRunner, prevExec, prevSystemd := runCommand, execCommand, systemdAvailable
	runCommand = fake.run
	execCommand = func(name string, args ...string) *exec.Cmd { return exec.Command(name, args...) }
	systemdAvailable = func() bool { return withSystemd }
	t.Cleanup(func() {
		runCommand, execCommand, systemdAvailable = prevRunner, prevExec, prevSystemd
	})
	return fake
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestSystemdUnitContent(t *testing.T) {
	spec := autostartSpec{Exe: "/opt/n nonica/bin/nontica", Args: []string{"daemon", "start", "--foreground", "--config", "/tmp/a b.yaml"}, PathEnv: `/home/x/bin:%USER%:\q`}
	c := systemdUnitContent(spec)
	for _, want := range []string{
		autostartMarker + "\n[Unit]",
		`ExecStart="/opt/n nonica/bin/nontica" daemon start --foreground --config "/tmp/a b.yaml"`,
		`Environment="PATH=/home/x/bin:%%USER%%:\\q"`,
		"Restart=on-failure\nRestartSec=5", "WantedBy=default.target", "StartLimitBurst=5",
	} {
		if !strings.Contains(c, want) {
			t.Errorf("unit missing %q\n%s", want, c)
		}
	}
	if c[:len(autostartMarker)] != autostartMarker {
		t.Fatal("marker must be the first line")
	}
}

func TestXDGAutostartContent(t *testing.T) {
	spec := autostartSpec{Exe: "/opt/nontica", Args: []string{"daemon", "start", "--foreground"}, PathEnv: "/usr/bin"}
	c := xdgAutostartContent(spec)
	for _, want := range []string{autostartMarker, "[Desktop Entry]", `Exec=env PATH=/usr/bin /opt/nontica daemon start --foreground`, "Type=Application", "NoDisplay=true"} {
		if !strings.Contains(c, want) {
			t.Errorf("desktop entry missing %q\n%s", want, c)
		}
	}
}

func TestLinuxEnableStatusDisable_Systemd(t *testing.T) {
	fake := isolate(t, true)
	spec := autostartSpec{Exe: "/usr/bin/nontica", Args: []string{"daemon", "start", "--foreground"}, PathEnv: "/usr/bin"}

	state, changed, err := platformWriteAutostart(spec)
	if err != nil || !changed || !state.Enabled || !state.Managed || state.Mechanism != autostartMechanismSystemd {
		t.Fatalf("first enable: %+v changed=%v err=%v", state, changed, err)
	}
	if state.Note == "" || !strings.Contains(state.Note, "enable-linger") {
		t.Fatalf("linger note expected (fake loginctl says no), got %q", state.Note)
	}
	unit, _ := systemdUnitPath()
	if !strings.HasPrefix(readFile(t, unit), autostartMarker) {
		t.Fatal("unit file lacks marker")
	}

	// Idempotent: same content → no rewrite, but enable is still invoked.
	before := len(fake.calls)
	if _, changed, err = platformWriteAutostart(spec); err != nil || changed {
		t.Fatalf("second enable: changed=%v err=%v", changed, err)
	}
	if len(fake.calls) == before || !hasCall(fake.calls[before:], "systemctl --user enable "+autostartUnitName) {
		t.Fatalf("enable should still run systemctl, calls=%v", fake.calls[before:])
	}

	got, err := platformReadAutostart()
	if err != nil || !got.Present || !got.Enabled || !got.Managed || got.Command != "/usr/bin/nontica daemon start --foreground" {
		t.Fatalf("status: %+v err=%v", got, err)
	}

	state, changed, err = platformRemoveAutostart()
	if err != nil || !changed {
		t.Fatalf("disable: changed=%v err=%v", changed, err)
	}
	if !hasCall(fake.calls, "systemctl --user disable "+autostartUnitName) {
		t.Fatal("disable did not call systemctl --user disable")
	}
	if _, statErr := os.Stat(unit); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("unit file still present after disable")
	}
	if got, _ = platformReadAutostart(); got.Present || got.Enabled || got.Location != unit {
		t.Fatalf("status after disable: %+v", got)
	}
	if _, changed, err = platformRemoveAutostart(); err != nil || changed {
		t.Fatalf("disable when unregistered: changed=%v err=%v", changed, err)
	}
}

func TestLinuxUnmanagedUnitIsNeverTouched(t *testing.T) {
	isolate(t, true)
	unit, _ := systemdUnitPath()
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\nDescription=mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := platformWriteAutostart(autostartSpec{Exe: "/x"})
	if !errors.Is(err, errAutostartUnmanaged) {
		t.Fatalf("enable over foreign unit: err=%v", err)
	}
	if _, _, err = platformRemoveAutostart(); !errors.Is(err, errAutostartUnmanaged) {
		t.Fatalf("disable of foreign unit: err=%v", err)
	}
	if readFile(t, unit) != "[Unit]\nDescription=mine\n" {
		t.Fatal("foreign unit was modified")
	}
	st, _ := platformReadAutostart()
	if !st.Present {
		t.Fatal("status should report present")
	}
	if st.Managed || st.Enabled || st.Note == "" {
		t.Fatalf("status of foreign unit: %+v", st)
	}
}

func TestLinuxEnable_XdgFallbackWithoutSystemd(t *testing.T) {
	isolate(t, false)
	_, changed, err := platformWriteAutostart(autostartSpec{Exe: "/usr/bin/nontica", Args: []string{"daemon", "start", "--foreground"}, PathEnv: "/usr/bin"})
	if err != nil || !changed {
		t.Fatalf("xdg enable: changed=%v err=%v", changed, err)
	}
	xdg, _ := xdgAutostartPath()
	if !strings.HasPrefix(readFile(t, xdg), autostartMarker) {
		t.Fatal("desktop entry lacks marker")
	}
	got, _ := platformReadAutostart()
	if !got.Present || !got.Enabled || got.Mechanism != autostartMechanismXDG || got.Location != xdg {
		t.Fatalf("xdg status: %+v", got)
	}
	if _, changed, err = platformRemoveAutostart(); err != nil || !changed {
		t.Fatalf("xdg disable: changed=%v err=%v", changed, err)
	}
}

func TestLinuxEnable_SystemctlFailureCarriesOutput(t *testing.T) {
	fake := isolate(t, true)
	fake.fail = "enable"
	_, _, err := platformWriteAutostart(autostartSpec{Exe: "/usr/bin/nontica", Args: []string{"daemon", "start", "--foreground"}})
	if err == nil || !strings.Contains(err.Error(), "systemctl --user enable") || !strings.Contains(err.Error(), "no bus") {
		t.Fatalf("err = %v", err)
	}
}

func TestLinuxStart_RequiresEnabledUnit(t *testing.T) {
	isolate(t, true)
	if err := platformStartAutostart(&strings.Builder{}); err == nil || !strings.Contains(err.Error(), "autostart enable") {
		t.Fatalf("start without registration: err=%v", err)
	}
	if _, _, err := platformWriteAutostart(autostartSpec{Exe: "/usr/bin/nontica", Args: []string{"daemon", "start", "--foreground"}}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if err := platformStartAutostart(&out); err != nil || !strings.Contains(out.String(), "已启动") {
		t.Fatalf("start: err=%v out=%q", err, out.String())
	}
}

func TestCLI_AutostartStatusJSON(t *testing.T) {
	isolate(t, true)
	out, err := runCLI(t, "daemon", "autostart", "status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var st autostartState
	if jsonErr := json.Unmarshal([]byte(out), &st); jsonErr != nil {
		t.Fatalf("not json: %q", out)
	}
	if st.Enabled || st.Present || st.Mechanism != autostartMechanismSystemd || st.Location == "" {
		t.Fatalf("json status: %+v", st)
	}
	if strings.Contains(out, "present") {
		t.Fatalf("present=false must be omitted: %q", out)
	}
	out, err = runCLI(t, "daemon", "autostart", "enable", "--config", "~/cfg.yaml")
	if err != nil || !strings.Contains(out, "已写入") || !strings.Contains(out, "autostart start") {
		t.Fatalf("enable CLI: err=%v out=%q", err, out)
	}
	unit, _ := systemdUnitPath()
	if !strings.Contains(readFile(t, unit), "--config "+filepath.Join(os.Getenv("HOME"), "cfg.yaml")) {
		t.Fatalf("~/config not expanded to absolute: %s", readFile(t, unit))
	}
	out, err = runCLI(t, "daemon", "autostart", "disable")
	if err != nil || !strings.Contains(out, "已移除") {
		t.Fatalf("disable CLI: err=%v out=%q", err, out)
	}
	out, err = runCLI(t, "daemon", "autostart", "disable")
	if err != nil || !strings.Contains(out, "未注册") {
		t.Fatalf("disable when unregistered CLI: err=%v out=%q", err, out)
	}
}

func hasCall(calls []string, want string) bool {
	for _, c := range calls {
		if c == want {
			return true
		}
	}
	return false
}

func TestSystemdUnitContent_EscapesAndEmptyPath(t *testing.T) {
	withQuote := systemdUnitContent(autostartSpec{Exe: "/x", PathEnv: `/a"b:\c`})
	if !strings.Contains(withQuote, `Environment="PATH=/a\"b:\\c"`) {
		t.Fatalf("double quote and backslash in PATH must be escaped:\n%s", withQuote)
	}
	empty := systemdUnitContent(autostartSpec{Exe: "/x"})
	if strings.Contains(empty, "Environment=") {
		t.Fatalf("empty PATH must omit Environment= so the manager default applies:\n%s", empty)
	}
}

func TestXDGAutostartContent_PercentAndEmptyPath(t *testing.T) {
	spec := autostartSpec{Exe: "/opt/nontica", Args: []string{"daemon", "start", "--foreground"}, PathEnv: "/a%b"}
	c := xdgAutostartContent(spec)
	// No reserved character in the value → xdgExecArg leaves it unquoted.
	if !strings.Contains(c, `Exec=env PATH=/a%%b /opt/nontica daemon start --foreground`) {
		t.Fatalf("'%%' is a field code and must be doubled, PATH goes through xdgExecArg:\n%s", c)
	}
	spec.PathEnv = "/a b"
	c = xdgAutostartContent(spec)
	if !strings.Contains(c, `Exec=env "PATH=/a b" /opt/nontica daemon start --foreground`) {
		t.Fatalf("a PATH with whitespace is one quoted Exec word:\n%s", c)
	}
	spec.PathEnv = ""
	c = xdgAutostartContent(spec)
	if !strings.Contains(c, "Exec=env /opt/nontica daemon start --foreground") {
		t.Fatalf("empty PATH must drop the PATH word:\n%s", c)
	}
}

// The wants link may live under another target; disable must still ask
// systemd (it clears every target) instead of only inspecting default.target.
func TestLinuxDisable_WhenLinkedElsewhere(t *testing.T) {
	fake := isolate(t, true)
	spec := autostartSpec{Exe: "/usr/bin/nontica", Args: []string{"daemon", "start", "--foreground"}}
	if _, _, err := platformWriteAutostart(spec); err != nil {
		t.Fatal(err)
	}
	unit, _ := systemdUnitPath()
	dir, _ := systemdWantsDir()
	// Move the link to graphical-session.target.wants the way `systemctl --user enable` would not.
	other := filepath.Join(filepath.Dir(dir), "graphical-session.target.wants")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(dir, autostartUnitName), filepath.Join(other, autostartUnitName)); err != nil {
		t.Fatal(err)
	}
	if st, _ := platformReadAutostart(); st.Enabled {
		t.Fatal("status must not report enabled for a link outside default.target.wants")
	}
	fake.calls = nil
	_, changed, err := platformRemoveAutostart()
	if err != nil || !changed {
		t.Fatalf("disable: changed=%v err=%v", changed, err)
	}
	if !hasCall(fake.calls, "systemctl --user disable "+autostartUnitName) {
		t.Fatal("disable must call systemctl --user disable regardless of where the link is")
	}
	if _, statErr := os.Stat(unit); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("unit file still present after disable")
	}
}

// A desktop entry from a no-systemd era is stale once systemd exists: status
// must not claim it is enabled, and enable must replace it with a unit.
func TestLinuxStaleXdgEntryOnSystemdHost(t *testing.T) {
	isolate(t, true)
	spec := autostartSpec{Exe: "/usr/bin/nontica", Args: []string{"daemon", "start", "--foreground"}}
	xdg, _ := xdgAutostartPath()
	unit, _ := systemdUnitPath()
	if err := os.MkdirAll(filepath.Dir(xdg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(xdg, []byte(xdgAutostartContent(spec)), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := platformReadAutostart()
	if err != nil || !st.Present || !st.Managed || st.Enabled || st.Mechanism != autostartMechanismXDG {
		t.Fatalf("stale xdg status: %+v err=%v", st, err)
	}
	state, _, err := platformWriteAutostart(spec)
	if err != nil || state.Mechanism != autostartMechanismSystemd {
		t.Fatalf("enable on systemd host must replace the stale entry: %+v err=%v", state, err)
	}
	st, _ = platformReadAutostart()
	if !st.Enabled || st.Mechanism != autostartMechanismSystemd {
		t.Fatalf("status after enable: %+v", st)
	}
	if _, statErr := os.Stat(xdg); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatal("stale desktop entry must be removed by enable")
	}
	// A foreign desktop entry makes disable refuse before touching anything:
	// the enabled unit must survive.
	if writeErr := os.WriteFile(xdg, []byte("[Desktop Entry]\nType=Application\n"), 0o644); writeErr != nil {
		t.Fatal(writeErr)
	}
	_, _, err = platformRemoveAutostart()
	if !errors.Is(err, errAutostartUnmanaged) {
		t.Fatalf("foreign desktop entry must be refused like a foreign unit: %v", err)
	}
	if _, statErr := os.Stat(xdg); statErr != nil {
		t.Fatal("foreign desktop entry was deleted")
	}
	if _, statErr := os.Stat(unit); statErr != nil {
		t.Fatal("disable must be all-or-nothing: unit was removed despite the refused desktop entry")
	}
	if st, _ := platformReadAutostart(); !st.Enabled {
		t.Fatalf("unit must still be enabled after a refused disable: %+v", st)
	}
	if rmErr := os.Remove(xdg); rmErr != nil {
		t.Fatal(rmErr)
	}
	if _, _, err = platformRemoveAutostart(); err != nil {
		t.Fatalf("disable after clearing the foreign entry: %v", err)
	}
}

func TestCLIEnableHintFollowsMechanism(t *testing.T) {
	isolate(t, false)
	out, err := runCLI(t, "daemon", "autostart", "enable")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "下次登录桌面会话时自动启动") || !strings.Contains(out, "nontica daemon start --foreground") || strings.Contains(out, "autostart start") {
		t.Fatalf("xdg enable hint must not advertise the systemd-only start command: %q", out)
	}
}

func TestCLIUnmanagedErrorNamesTheFile(t *testing.T) {
	isolate(t, true)
	unit, _ := systemdUnitPath()
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unit, []byte("[Unit]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := runCLI(t, "daemon", "autostart", "enable")
	if err == nil || !strings.Contains(err.Error(), unit) || !errors.Is(err, errAutostartUnmanaged) {
		t.Fatalf("error must name the refused file and wrap errAutostartUnmanaged: %v", err)
	}
	_, err = runCLI(t, "daemon", "autostart", "disable")
	if err == nil || !strings.Contains(err.Error(), unit) {
		t.Fatalf("disable error must name the refused file: %v", err)
	}
}
