package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nontica/internal/protocol"
	"nontica/internal/version"
)

// client_test.go 426 用例 + upgrade_wait_test.go（12-09-release-version-foundation，
// AC10）：闸门 426 的错误映射、registerWithRetry / wakeup 的升级等待、软提示去重。
//
// 铁律（design §6.2）：daemon 遇 426 绝不退出进程 —— systemd Restart=on-failure
// 会拉起形成风暴；所以 registerWithRetry 必须不返回错误、按 Retry-After 等待。

// setBuildVersion assigns version.Version for a test and restores it on
// cleanup. The test using it must NOT call t.Parallel (package-level var).
func setBuildVersion(t *testing.T, v string) {
	t.Helper()
	old := version.Version
	version.Version = v
	t.Cleanup(func() { version.Version = old })
}

// new426RegisterServer returns a test server that 426s every /api/daemon/register
// (with the gate's headers) and counts register hits. Other paths get 404.
func new426RegisterServer(t *testing.T, retryAfter string) (*httptest.Server, *int64) {
	t.Helper()
	var hits int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/daemon/register" {
			atomic.AddInt64(&hits, 1)
			if retryAfter != "" {
				w.Header().Set("Retry-After", retryAfter)
			}
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Nontica-Min-Daemon-Version", "9.9.9")
			w.WriteHeader(http.StatusUpgradeRequired)
			_, _ = w.Write([]byte(`{"error":"daemon version 0.1.0 is too old; minimum is 9.9.9"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

// TestDoJSON_426：doJSON 汇合点把 426 映射成 *upgradeRequiredError，三个字段
// 分别来自 X-Nontica-Min-Daemon-Version 头、body 的 error 字段、Retry-After 秒；
// 头缺失时 RetryAfter 缺省 60s；errors.Is 命中哨兵；postJSONRetry 对 426 只发
// 1 次请求（IsPermanent 对 4xx 为真，claim 不做 3 次快速重试）。
func TestDoJSON_426(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Retry-After", "7")
		w.Header().Set("X-Nontica-Min-Daemon-Version", "0.2.0")
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"error":"daemon version 0.1.0 is too old; minimum is 0.2.0"}`))
	}))
	defer srv.Close()

	client := NewClient(Config{ServerURL: srv.URL, DaemonToken: "tok"}, "d1", srv.Client())

	var out protocol.DaemonRegisterResponse
	err := client.postJSON(context.Background(), "/api/daemon/register", protocol.DaemonRegisterRequest{}, &out)
	if !errors.Is(err, ErrUpgradeRequired) {
		t.Fatalf("err = %v, want ErrUpgradeRequired", err)
	}
	var up *upgradeRequiredError
	if !errors.As(err, &up) {
		t.Fatalf("err = %T, want *upgradeRequiredError", err)
	}
	if up.Version != "0.2.0" {
		t.Errorf("Version = %q, want 0.2.0 (from header)", up.Version)
	}
	if up.Message != "daemon version 0.1.0 is too old; minimum is 0.2.0" {
		t.Errorf("Message = %q", up.Message)
	}
	if up.RetryAfter != 7*time.Second {
		t.Errorf("RetryAfter = %v, want 7s (from Retry-After)", up.RetryAfter)
	}
	if !strings.Contains(up.Error(), "0.2.0") {
		t.Errorf("Error() = %q, should mention the floor", up.Error())
	}

	// 无 Retry-After 头 → 缺省 60s；body 非 JSON → Message 用原文。
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte("plain text body"))
	}))
	defer srv2.Close()
	client2 := NewClient(Config{ServerURL: srv2.URL}, "d1", srv2.Client())
	err = client2.postJSON(context.Background(), "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{}, nil)
	if !errors.Is(err, ErrUpgradeRequired) {
		t.Fatalf("err = %v, want ErrUpgradeRequired", err)
	}
	var up2 *upgradeRequiredError
	if !errors.As(err, &up2) {
		t.Fatalf("err = %T", err)
	}
	if up2.RetryAfter != 60*time.Second {
		t.Errorf("RetryAfter = %v, want default 60s", up2.RetryAfter)
	}
	if up2.Message != "plain text body" {
		t.Errorf("Message = %q, want raw body", up2.Message)
	}
	if up2.Version != "unknown" {
		t.Errorf("Version = %q, want unknown (header missing)", up2.Version)
	}
}

// TestPostJSONRetry_426SingleRequest：426 属 permanent（4xx 非 408/429），claim
// 的 postJSONRetry 必须立即返回，不做 3 次快速重试（R4.3）。
func TestPostJSONRetry_426SingleRequest(t *testing.T) {
	var hits int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt64(&hits, 1)
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"error":"too old"}`))
	}))
	defer srv.Close()

	client := NewClient(Config{ServerURL: srv.URL}, "d1", srv.Client())
	err := client.postJSONRetry(context.Background(), "/api/daemon/tasks/claim", protocol.ClaimTasksRequest{}, nil)
	if !errors.Is(err, ErrUpgradeRequired) {
		t.Fatalf("err = %v, want ErrUpgradeRequired", err)
	}
	if got := atomic.LoadInt64(&hits); got != 1 {
		t.Fatalf("requests = %d, want 1 (426 is permanent, no fast retry)", got)
	}
}

// TestRegisterWithRetry_WaitsOn426（AC10）：register 返回 426 →
// registerWithRetry 不返回错误、恰打 1 条 Error、按 Retry-After: 1 在 1.5s 内
// 发出 ≥2 次 register。
func TestRegisterWithRetry_WaitsOn426(t *testing.T) {
	setBuildVersion(t, "0.1.0")
	srv, hits := new426RegisterServer(t, "1")

	var buf strings.Builder
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	d := New(Config{
		ServerURL:    srv.URL,
		DaemonToken:  "tok",
		DeviceName:   "host",
		PollInterval: 5 * time.Second,
	}, logger, nil)
	// 绕过 probeBackend（pi 探测）：直接构造 client 并跑 registerWithRetry。
	d.daemonID = "test-daemon"
	d.client = NewClient(d.cfg, d.daemonID, srv.Client())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := d.registerWithRetry(ctx, protocol.ProviderPi, "pi-test"); done <- err }()

	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if atomic.LoadInt64(hits) >= 2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	// 426 场景下函数必须仍在等待（未返回）。
	select {
	case err := <-done:
		t.Fatalf("registerWithRetry returned %v; must keep waiting on 426", err)
	default:
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancelled ctx should end registerWithRetry with ctx.Err, got nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("registerWithRetry did not stop after ctx cancel")
	}

	if got := atomic.LoadInt64(hits); got < 2 {
		t.Fatalf("register hits = %d, want >= 2 within 1.5s (Retry-After: 1)", got)
	}
	if n := strings.Count(buf.String(), "version rejected"); n != 1 {
		t.Fatalf("version-rejected log lines = %d, want 1: %s", n, buf.String())
	}
	if !strings.Contains(buf.String(), "minimum=9.9.9") {
		t.Errorf("log should carry the server's floor: %s", buf.String())
	}
	if !strings.Contains(buf.String(), "retry_after=1s") {
		t.Errorf("log should carry the parsed Retry-After: %s", buf.String())
	}
}

// TestNoteUpgradeAvailable（AC10 软提示）：self=0.1.0 时 latest=9.9.9 恰打 1 条
// Info；重复 ack 不再打；latest 变化后再打 1 条；自身是 dev 时永不打。
func TestNoteUpgradeAvailable(t *testing.T) {
	cases := []struct {
		name     string
		self     string
		sequence []string // successive latest values fed through noteUpgradeAvailable
		want     int
	}{
		{"first hit logs once", "0.1.0", []string{"9.9.9", "9.9.9", "9.9.9"}, 1},
		{"changed latest logs again", "0.1.0", []string{"9.9.9", "9.9.9", "10.0.0", "10.0.0"}, 2},
		{"self up-to-date is silent", "9.9.9", []string{"9.9.9", "9.9.9"}, 0},
		{"older latest is silent", "9.9.9", []string{"0.1.0", "0.1.0"}, 0},
		{"empty latest is silent", "0.1.0", []string{"", "9.9.9"}, 1},
		{"garbage latest is silent", "0.1.0", []string{"not-a-version", "9.9.9"}, 1},
		{"dev self never logs", "dev", []string{"9.9.9", "9.9.9", "10.0.0"}, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setBuildVersion(t, tc.self)
			var buf strings.Builder
			d := New(Config{ServerURL: "http://x"}, slog.New(slog.NewTextHandler(&buf, nil)), nil)
			for _, latest := range tc.sequence {
				d.noteUpgradeAvailable(latest)
			}
			if got := strings.Count(buf.String(), "daemon update available"); got != tc.want {
				t.Fatalf("update-available logs = %d, want %d: %s", got, tc.want, buf.String())
			}
		})
	}
}

// TestHeartbeatAckFeedsNoteUpgrade：两条心跳通道的 ack 都流经
// handleHeartbeatAck → noteUpgradeAvailable（R4.5），去重后只打一次。
func TestHeartbeatAckFeedsNoteUpgrade(t *testing.T) {
	setBuildVersion(t, "0.1.0")
	var buf strings.Builder
	d := New(Config{ServerURL: "http://x"}, slog.New(slog.NewTextHandler(&buf, nil)), nil)

	d.handleHeartbeatAck(protocol.DaemonHeartbeatAckPayload{LatestDaemonVersion: "9.9.9"})
	d.handleHeartbeatAck(protocol.DaemonHeartbeatAckPayload{LatestDaemonVersion: "9.9.9"})
	// WS 通道同形状。
	d.handleHeartbeatAck(protocol.DaemonHeartbeatAckPayload{
		RuntimeID: "rt", Status: "ok", LatestDaemonVersion: "9.9.9",
	})
	if got := strings.Count(buf.String(), "daemon update available"); got != 1 {
		t.Fatalf("update-available logs = %d, want 1 across both channels: %s", got, buf.String())
	}
}

// TestRegisterRequestCarriesDaemonVersion：注册体带 nontica 版本（R2.2），
// cli_version 仍是 pi 版本 —— 两个字段不能混。
func TestRegisterRequestCarriesDaemonVersion(t *testing.T) {
	setBuildVersion(t, "0.2.0")
	d := New(Config{ServerURL: "http://x", DeviceName: "host"}, nil, nil)

	req := d.registerRequest(protocol.ProviderPi, "pi-5.0.1")
	if req.DaemonVersion != "0.2.0" {
		t.Fatalf("daemon_version = %q, want 0.2.0", req.DaemonVersion)
	}
	if req.CLIVersion != "pi-5.0.1" {
		t.Fatalf("cli_version = %q, want pi-5.0.1 (pi version, untouched)", req.CLIVersion)
	}
}

// TestUpgradeRequiredJSONShape：426 错误进 JSON 日志时字段可读（排障用）。
func TestUpgradeRequiredJSONShape(t *testing.T) {
	up := &upgradeRequiredError{Version: "0.2.0", Message: "too old", RetryAfter: 60 * time.Second}
	if _, err := json.Marshal(map[string]any{
		"err": up.Error(), "minimum": up.Version, "retry_after": up.RetryAfter,
	}); err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if unwrapped := errors.Unwrap(up); unwrapped != ErrUpgradeRequired {
		t.Fatalf("Unwrap = %v, want ErrUpgradeRequired", unwrapped)
	}
	if fmt.Sprint(up) != up.Error() {
		t.Fatal("Error() not stable")
	}
}
