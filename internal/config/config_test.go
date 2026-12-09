package config

import (
	"strings"
	"testing"
)

func TestIsLoopbackBind(t *testing.T) {
	cases := []struct {
		addr string
		want bool
	}{
		{"127.0.0.1", true},
		{"127.5.4.3", true},
		{"::1", true},
		{"[::1]", false}, // net.Listen would build "[[::1]]:port"; fail at Load instead
		{"[[::1]]", false},
		{"]::1[", false},
		{"[127.0.0.1]", false},
		{"", false},
		{"0.0.0.0", false},
		{"::", false},
		{"[::]", false},
		{"10.147.17.10", false},
		{"192.168.1.2", false},
		{"localhost", false},
		{"myhost.localhost", false},
		{"myhost", false},
		{"garbage", false},
	}
	for _, tc := range cases {
		if got := IsLoopbackBind(tc.addr); got != tc.want {
			t.Errorf("IsLoopbackBind(%q) = %v, want %v", tc.addr, got, tc.want)
		}
	}
}

// clearEnv removes every variable Load() reads so cases do not leak into each
// other (t.Setenv restores the previous value on cleanup).
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"DATABASE_URL", "BIND_ADDR", "PORT", "DAEMON_TOKEN", "HUMAN_TOKEN",
		"RUNTIME_STALE_SECONDS", "RUNTIME_RECONNECT_GRACE_SECONDS", "RUNNING_STALE_SECONDS",
	} {
		t.Setenv(k, "")
	}
}

func TestLoad_BindAddrRequiresToken(t *testing.T) {
	cases := []struct {
		name     string
		bindAddr string
		token    string
		wantErr  string
	}{
		{"loopback without token", "127.0.0.1", "", ""},
		{"ipv6 loopback without token", "::1", "", ""},
		{"lan ip without token", "10.147.17.10", "", "BIND_ADDR \"10.147.17.10\" is not loopback"},
		{"localhost without token", "localhost", "", "BIND_ADDR \"localhost\" is not loopback"},
		{"lan ip with token", "10.147.17.10", "x", ""},
		{"wildcard with token", "0.0.0.0", "x", ""},
		{"wildcard without token", "0.0.0.0", "", "BIND_ADDR \"0.0.0.0\" is not loopback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
			t.Setenv("BIND_ADDR", tc.bindAddr)
			t.Setenv("HUMAN_TOKEN", tc.token)
			_, err := Load()
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("Load() error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Load() error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestLoad_RunningStaleSeconds(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RunningStaleSeconds != defaultRunningStaleSeconds {
			t.Errorf("RunningStaleSeconds = %v, want %v", cfg.RunningStaleSeconds, defaultRunningStaleSeconds)
		}
		if cfg.RuntimeReconnectGraceSeconds != defaultRuntimeReconnectGraceSeconds {
			t.Errorf("RuntimeReconnectGraceSeconds = %v, want %v", cfg.RuntimeReconnectGraceSeconds, defaultRuntimeReconnectGraceSeconds)
		}
	})

	t.Run("override", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
		t.Setenv("RUNNING_STALE_SECONDS", "300")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.RunningStaleSeconds != 300 {
			t.Errorf("RunningStaleSeconds = %v, want 300", cfg.RunningStaleSeconds)
		}
	})

	for _, bad := range []string{"0", "-1", "abc"} {
		t.Run("invalid "+bad, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
			t.Setenv("RUNNING_STALE_SECONDS", bad)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), "RUNNING_STALE_SECONDS") {
				t.Fatalf("Load() error = %v, want RUNNING_STALE_SECONDS error", err)
			}
		})
	}
}

func TestLoad_RequiresDatabaseURL(t *testing.T) {
	clearEnv(t)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "DATABASE_URL is required") {
		t.Fatalf("Load() error = %v, want DATABASE_URL is required", err)
	}
}

// TestLoad_VersionEnv（12-09-release-version-foundation，AC5）：四个兼容闸门
// env 各自的合法值落到对应字段；非法值（0.2 / abc）让 Load 返回错误且文案含
// env 名——错字要在启动时暴露，而不是静默关掉闸门（D8）。
func TestLoad_VersionEnv(t *testing.T) {
	keys := []string{
		"NONTICA_MIN_DAEMON_VERSION",
		"NONTICA_LATEST_DAEMON_VERSION",
		"NONTICA_MIN_CLIENT_VERSION",
		"NONTICA_LATEST_CLIENT_VERSION",
	}

	t.Run("unset leaves gates closed", func(t *testing.T) {
		clearEnv(t)
		t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.MinDaemonVersion != "" || cfg.LatestDaemonVersion != "" ||
			cfg.MinClientVersion != "" || cfg.LatestClientVersion != "" {
			t.Fatalf("all four gate fields = %q/%q/%q/%q, want empty",
				cfg.MinDaemonVersion, cfg.LatestDaemonVersion, cfg.MinClientVersion, cfg.LatestClientVersion)
		}
	})

	for _, key := range keys {
		t.Run("valid "+key, func(t *testing.T) {
			clearEnv(t)
			t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
			t.Setenv(key, "0.2.0")
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			got := map[string]string{
				"NONTICA_MIN_DAEMON_VERSION":    cfg.MinDaemonVersion,
				"NONTICA_LATEST_DAEMON_VERSION": cfg.LatestDaemonVersion,
				"NONTICA_MIN_CLIENT_VERSION":    cfg.MinClientVersion,
				"NONTICA_LATEST_CLIENT_VERSION": cfg.LatestClientVersion,
			}[key]
			if got != "0.2.0" {
				t.Fatalf("%s loaded as %q, want %q", key, got, "0.2.0")
			}
		})

		for _, bad := range []string{"0.2", "abc"} {
			t.Run("invalid "+key+"="+bad, func(t *testing.T) {
				clearEnv(t)
				t.Setenv("DATABASE_URL", "postgres://u:p@localhost/db")
				t.Setenv(key, bad)
				_, err := Load()
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Fatalf("Load() error = %v, want error naming %s", err, key)
				}
			})
		}
	}
}
