package handler

import (
	"strings"
	"testing"

	// The test binary is not a `package main`, so it does not inherit the
	// blank import each cmd/* main now carries; mirror it here so this test
	// exercises the embedded tz database exactly like production.
	_ "time/tzdata"
)

// TestValidateAutoRunConfigWorksOfflineTZData pins the
// 12-04-embed-tzdata-fix-auto-run-timezone regression: validateAutoRunConfig
// must resolve IANA zones from the database embedded via time/tzdata, with no
// system zoneinfo database and no GOROOT zoneinfo.zip to fall back on — the
// prod container (alpine:3.22, CGO_ENABLED=0 binaries) ships neither.
//
// ZONEINFO is prepended to (not substituted for) the platform zone sources,
// and a full red/green control therefore also needs an environment without
// /usr/share/zoneinfo (see the task notes): with the import removed this test
// fails inside `alpine:3.22` with `unknown time zone Asia/Shanghai` and
// passes with it.
func TestValidateAutoRunConfigWorksOfflineTZData(t *testing.T) {
	// Point ZONEINFO at a nonexistent path so a stray env cannot satisfy the
	// lookup, and poison GOROOT so runtime.GOROOT()'s lib/time/zoneinfo.zip
	// fallback is dead too — the only remaining source is the embedded db.
	t.Setenv("ZONEINFO", "/nonexistent/zoneinfo")
	t.Setenv("GOROOT", "/nonexistent/goroot")

	cfg, err := validateAutoRunConfig([]byte(`{"enabled":true,"timezone":"Asia/Shanghai"}`))
	if err != nil {
		t.Fatalf("validateAutoRunConfig(Asia/Shanghai) with embedded tzdata: %v", err)
	}
	if cfg.Timezone != "Asia/Shanghai" {
		t.Fatalf("cfg.Timezone = %q, want %q", cfg.Timezone, "Asia/Shanghai")
	}

	// A zone the embedded db does not know must still be rejected.
	_, err = validateAutoRunConfig([]byte(`{"enabled":true,"timezone":"Mars/Olympus"}`))
	if err == nil {
		t.Fatal("validateAutoRunConfig(Mars/Olympus) = nil error, want unknown-timezone error")
	}
	if !strings.Contains(err.Error(), "unknown timezone") {
		t.Fatalf("error = %v, want it to contain %q", err, "unknown timezone")
	}
}
