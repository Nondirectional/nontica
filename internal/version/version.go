// Package version is the single source of the nontica binary version.
//
// The value is injected at build time with
// `-ldflags -X nontica/internal/version.Version=<v>` from a git tag
// (`x.y.z`, no "v" prefix) by the Makefile and scripts/deploy.sh. Anything
// built outside a release tag — local builds, dirty workspaces, CI checkouts
// without a tag — stays "dev".
//
// Version/Commit are plain vars (not consts) precisely so ldflags can set
// them; tests that need a specific value may assign them (and must restore).
package version

import (
	"strconv"
	"strings"
)

// Version is the release version ("x.y.z") or "dev" for non-release builds.
// Injected via -ldflags -X.
var Version = "dev"

// Commit is the short git commit hash of the build; empty when unknown.
// Injected via -ldflags -X.
var Commit = ""

// V is a parsed x.y.z version. Parse is strict, so two different strings
// never parse to the same V (leading zeros are rejected).
type V struct{ Major, Minor, Patch uint64 }

// Parse strictly accepts x.y.z: exactly three non-negative integer segments,
// no "v" prefix, no pre-release / build metadata, no surrounding whitespace,
// no leading zeros. Rules are deliberately tighter than semver: the release
// process only ever creates plain three-segment tags, and a loose parser
// would let a typo like "v0.2.0" slip through every gate as a valid version.
func Parse(s string) (V, bool) {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return V{}, false
	}
	var out V
	fields := []*uint64{&out.Major, &out.Minor, &out.Patch}
	for i, seg := range parts {
		// Reject leading zeros ("01.2.0") so two distinct strings can never
		// parse to equal values yet display differently.
		if len(seg) > 1 && seg[0] == '0' {
			return V{}, false
		}
		n, err := strconv.ParseUint(seg, 10, 64)
		if err != nil {
			// Covers "", signs, whitespace, "+1", overflow — anything that is
			// not a plain digit run.
			return V{}, false
		}
		*fields[i] = n
	}
	return out, true
}

// Compare returns -1, 0 or 1 as a sorts before, equal to, or after b.
func Compare(a, b V) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	return 0
}

// String renders the parsed value back to its canonical x.y.z form.
func (v V) String() string {
	return strconv.FormatUint(v.Major, 10) + "." +
		strconv.FormatUint(v.Minor, 10) + "." +
		strconv.FormatUint(v.Patch, 10)
}

// String returns the build version for display: "dev" when the ldflags
// injection left the variable empty (the zero value is still a dev build).
func String() string {
	if Version == "" {
		return "dev"
	}
	return Version
}

// Line renders the --version output line shared by all three binaries:
// "<name> <version>" plus " (commit <c>)" when the commit is known.
func Line(name string) string {
	if Commit == "" {
		return name + " " + String()
	}
	return name + " " + String() + " (commit " + Commit + ")"
}

// IsVersionFlag reports whether args ask for the version (any element equal
// to --version or -v). --version=1 is deliberately false: cobra-style
// binaries parse --version themselves; server/migrate use this with a plain
// os.Args scan before flag.Parse. "-v" matches the docker-run convention.
func IsVersionFlag(args []string) bool {
	for _, a := range args {
		if a == "--version" || a == "-v" {
			return true
		}
	}
	return false
}
