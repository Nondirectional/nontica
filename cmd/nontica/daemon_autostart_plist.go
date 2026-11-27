// Adapted from multica server/cmd/multica/cmd_daemon_autostart_darwin.go (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited. Licensed under the Multica License; see LICENSE.

package main

import (
	"encoding/xml"
	"fmt"
	"strings"
)

// LaunchAgent ownership marker. launchd ignores unknown keys, so a
// key/value pair survives re-formatting and is readable with encoding/xml.
const (
	launchAgentLabel = "ai.nontica.daemon"
	plistMarkerKey   = "ManagedBy"
	plistMarkerValue = "nontica-daemon-autostart"
)

func plistEscape(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s))
	return b.String()
}

// launchAgentPlistContent renders the LaunchAgent for spec.
func launchAgentPlistContent(spec autostartSpec) string {
	home := expandHome("~")
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	b.WriteString("<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n")
	b.WriteString("<plist version=\"1.0\">\n<dict>\n")
	writePlistEntry(&b, plistMarkerKey, plistMarkerValue)
	writePlistEntry(&b, "Label", launchAgentLabel)
	b.WriteString("\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, arg := range append([]string{spec.Exe}, spec.Args...) {
		fmt.Fprintf(&b, "\t\t<string>%s</string>\n", plistEscape(arg))
	}
	b.WriteString("\t</array>\n")
	if spec.PathEnv != "" {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n")
		writePlistEntry(&b, "PATH", spec.PathEnv)
		b.WriteString("\t</dict>\n")
	}
	b.WriteString("\t<key>RunAtLoad</key>\n\t<true/>\n\t<key>KeepAlive</key>\n\t<true/>\n")
	b.WriteString("\t<key>ProcessType</key>\n\t<string>Background</string>\n")
	b.WriteString("\t<key>WorkingDirectory</key>\n\t<string>" + plistEscape(home) + "</string>\n")
	b.WriteString("\t<key>StandardOutPath</key>\n\t<string>" + plistEscape(home+"/.nontica/daemon.out.log") + "</string>\n")
	b.WriteString("\t<key>StandardErrorPath</key>\n\t<string>" + plistEscape(home+"/.nontica/daemon.err.log") + "</string>\n")
	b.WriteString("</dict>\n</plist>\n")
	return b.String()
}

func writePlistEntry(b *strings.Builder, key, value string) {
	fmt.Fprintf(b, "\t<key>%s</key>\n\t<string>%s</string>\n", plistEscape(key), plistEscape(value))
}

type plistDoc struct {
	Dict struct {
		Keys    []string `xml:"key"`
		Strings []string `xml:"string"`
		Arrays  []struct {
			Strings []string `xml:"string"`
		} `xml:"array"`
	} `xml:"dict"`
}

// launchAgentManaged reports whether the plist carries the ownership marker.
func launchAgentManaged(content []byte) bool {
	var doc plistDoc
	if err := xml.Unmarshal(content, &doc); err != nil {
		return false
	}
	for i, k := range doc.Dict.Keys {
		if k == plistMarkerKey && i < len(doc.Dict.Strings) && doc.Dict.Strings[i] == plistMarkerValue {
			return true
		}
	}
	return false
}

// launchAgentStoredCommand extracts ProgramArguments so status reports the
// command as stored.
func launchAgentStoredCommand(content []byte) string {
	var doc plistDoc
	if err := xml.Unmarshal(content, &doc); err != nil || len(doc.Dict.Arrays) == 0 {
		return ""
	}
	return strings.Join(doc.Dict.Arrays[0].Strings, " ")
}
