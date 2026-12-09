package version

import "testing"

func TestParse(t *testing.T) {
	// AC1: strict x.y.z — accept, and reject every non-release spelling.
	accept := []string{"0.2.0", "10.0.1", "0.0.0", "1.2.3"}
	for _, s := range accept {
		v, ok := Parse(s)
		if !ok {
			t.Errorf("Parse(%q) rejected, want ok", s)
			continue
		}
		if got := v.String(); got != s {
			t.Errorf("Parse(%q).String() = %q, want %q", s, got, s)
		}
	}

	reject := []string{
		"v0.2.0",                   // tag prefix
		"0.2",                      // two segments
		"0.2.0-1",                  // pre-release
		"0.2.0+build",              // build metadata
		"dev",                      // non-release builds are not parseable
		"",                         // empty
		"0.2.0 ",                   // trailing whitespace
		" 0.2.0",                   // leading whitespace
		"01.2.0",                   // leading zero
		"0.02.0",                   // leading zero
		"1.2.3.4",                  // four segments
		".2.0",                     // empty major
		"1..0",                     // empty minor
		"1.2.",                     // empty patch
		"1.2.x",                    // non-numeric
		"-1.2.0",                   // sign on major
		"1.-2.0",                   // sign on minor
		"18446744073709551616.0.0", // uint64 overflow
	}
	for _, s := range reject {
		if _, ok := Parse(s); ok {
			t.Errorf("Parse(%q) accepted, want rejected", s)
		}
	}
}

func TestParseOverflowBoundary(t *testing.T) {
	// The largest uint64 segment parses; one more digit overflows.
	max := "18446744073709551615"
	v, ok := Parse(max + ".0.0")
	if !ok {
		t.Fatalf("Parse(max uint64) rejected")
	}
	if v.Major != ^uint64(0) {
		t.Errorf("Major = %d, want max uint64", v.Major)
	}
}

func TestCompare(t *testing.T) {
	// AC1 ordering cases plus the per-segment tie-breaks.
	cases := []struct {
		a, b string
		want int
	}{
		{"0.2.0", "0.10.0", -1},
		{"1.0.0", "1.0.0", 0},
		{"0.10.0", "0.2.0", 1},
		{"0.1.9", "0.1.10", -1},
		{"1.0.0", "0.9.9", 1},
		{"2.0.0", "1.99.99", 1},
		{"0.0.1", "0.0.0", 1},
	}
	for _, tc := range cases {
		a, okA := Parse(tc.a)
		b, okB := Parse(tc.b)
		if !okA || !okB {
			t.Fatalf("fixture %q/%q must parse", tc.a, tc.b)
		}
		if got := Compare(a, b); got != tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
		// Symmetry sanity check.
		if got := Compare(b, a); got != -tc.want {
			t.Errorf("Compare(%q, %q) = %d, want %d", tc.b, tc.a, got, -tc.want)
		}
	}
}

func TestStringDefaultsToDev(t *testing.T) {
	old := Version
	t.Cleanup(func() { Version = old })

	Version = ""
	if String() != "dev" {
		t.Errorf("String() with empty Version = %q, want dev", String())
	}
	Version = "1.2.3"
	if String() != "1.2.3" {
		t.Errorf("String() with 1.2.3 = %q, want 1.2.3", String())
	}
}

func TestLine(t *testing.T) {
	oldV, oldC := Version, Commit
	t.Cleanup(func() { Version, Commit = oldV, oldC })

	Version = "9.9.9"
	Commit = "abc1234"
	if got, want := Line("nontica"), "nontica 9.9.9 (commit abc1234)"; got != want {
		t.Errorf("Line with commit = %q, want %q", got, want)
	}
	Commit = ""
	if got, want := Line("nontica-server"), "nontica-server 9.9.9"; got != want {
		t.Errorf("Line without commit = %q, want %q", got, want)
	}
	Version = "dev"
	if got, want := Line("nontica"), "nontica dev"; got != want {
		t.Errorf("Line dev = %q, want %q", got, want)
	}
}

func TestIsVersionFlag(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"serve"}, false},
		{[]string{"--version"}, true},
		{[]string{"-v"}, true},
		{[]string{"--dsn", "x", "--version"}, true},
		{[]string{"--version=1"}, false}, // cobra-style flag with value is not ours
		{[]string{"-vv"}, false},
	}
	for _, tc := range cases {
		if got := IsVersionFlag(tc.args); got != tc.want {
			t.Errorf("IsVersionFlag(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}
