package main

import (
	"strings"
	"testing"
)

func TestLaunchAgentPlistContent(t *testing.T) {
	spec := autostartSpec{Exe: "/usr/local/bin/nontica", Args: []string{"daemon", "start", "--foreground"}, PathEnv: "/usr/bin:/bin"}
	content := launchAgentPlistContent(spec)
	for _, want := range []string{
		"<key>" + plistMarkerKey + "</key>", "<string>" + plistMarkerValue + "</string>",
		"<key>Label</key>", "<string>ai.nontica.daemon</string>",
		"<key>ProgramArguments</key>", "<string>/usr/local/bin/nontica</string>", "<string>--foreground</string>",
		"<key>EnvironmentVariables</key>", "<string>/usr/bin:/bin</string>",
		"<key>RunAtLoad</key>", "<key>KeepAlive</key>", "<key>WorkingDirectory</key>",
		"<key>StandardOutPath</key>", "<key>StandardErrorPath</key>",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("plist missing %q\n%s", want, content)
		}
	}
	if !launchAgentManaged([]byte(content)) {
		t.Fatal("generated plist is not recognised as managed")
	}
	if got := launchAgentStoredCommand([]byte(content)); got != "/usr/local/bin/nontica daemon start --foreground" {
		t.Fatalf("stored command = %q", got)
	}
}

func TestLaunchAgentManagedRejectsForeign(t *testing.T) {
	foreign := `<?xml version="1.0"?><plist version="1.0"><dict><key>Label</key><string>ai.nontica.daemon</string></dict></plist>`
	if launchAgentManaged([]byte(foreign)) {
		t.Fatal("foreign plist reported as managed")
	}
	if launchAgentManaged([]byte("not xml")) {
		t.Fatal("garbage reported as managed")
	}
	if got := launchAgentStoredCommand([]byte(foreign)); got != "" {
		t.Fatalf("stored command of plist without ProgramArguments = %q", got)
	}
}

func TestPlistEscape(t *testing.T) {
	if got := plistEscape(`a&b<c>"d"`); got != "a&amp;b&lt;c&gt;&#34;d&#34;" {
		t.Fatalf("plistEscape = %q", got)
	}
}
