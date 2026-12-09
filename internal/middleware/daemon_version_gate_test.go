package middleware

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nontica/internal/version"
)

// daemon_version_gate_test.go（12-09-release-version-foundation，AC6）：
// DaemonVersionGate 决策表逐行覆盖 + 60s 日志限流 + 426 响应头契约。

// gateHandler builds a gated handler writing "ok" with the given minimum, and
// returns the log buffer so rate-limit assertions can count lines.
func gateHandler(t *testing.T, min string) (http.Handler, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	return DaemonVersionGate(min, log)(next), &buf
}

func serve(h http.Handler, version string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/daemon/heartbeat", nil)
	if version != "" {
		req.Header.Set("X-Client-Version", version)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestDaemonVersionGate_DecisionTable(t *testing.T) {
	t.Run("min empty: gate closed, everything passes", func(t *testing.T) {
		h, buf := gateHandler(t, "")
		for _, v := range []string{"0.1.0", "dev", "" /* no header */, "garbage"} {
			if rec := serve(h, v); rec.Code != http.StatusOK {
				t.Fatalf("min=%q header=%q: status = %d, want 200", "", v, rec.Code)
			}
		}
		if buf.Len() != 0 {
			t.Fatalf("closed gate logged: %s", buf.String())
		}
	})

	t.Run("min 0.2.0: equal or newer passes silently", func(t *testing.T) {
		h, buf := gateHandler(t, "0.2.0")
		for _, v := range []string{"0.2.0", "0.3.0", "1.0.0", "10.0.1"} {
			if rec := serve(h, v); rec.Code != http.StatusOK {
				t.Fatalf("header %q: status = %d, want 200", v, rec.Code)
			}
		}
		if buf.Len() != 0 {
			t.Fatalf("passing versions logged: %s", buf.String())
		}
	})

	t.Run("min 0.2.0: older rejected with 426", func(t *testing.T) {
		h, buf := gateHandler(t, "0.2.0")
		for _, v := range []string{"0.1.0", "0.1.9", "0.0.1"} {
			rec := serve(h, v)
			if rec.Code != http.StatusUpgradeRequired {
				t.Fatalf("header %q: status = %d, want 426", v, rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("Content-Type = %q", got)
			}
			if got := rec.Header().Get("Retry-After"); got != "60" {
				t.Errorf("Retry-After = %q, want 60", got)
			}
			if got := rec.Header().Get("X-Nontica-Min-Daemon-Version"); got != "0.2.0" {
				t.Errorf("X-Nontica-Min-Daemon-Version = %q, want 0.2.0", got)
			}
			want := `{"error":"daemon version ` + v + ` is too old; minimum is 0.2.0"}`
			if got := strings.TrimSpace(rec.Body.String()); got != want {
				t.Errorf("body = %s, want %s", got, want)
			}
		}
		// 每个不同旧版本各一条（首条不受限流压制）。
		if lines := strings.Count(buf.String(), "\n"); lines != 3 {
			t.Fatalf("log lines = %d, want 3 (one per distinct old version): %s", lines, buf.String())
		}
	})

	t.Run("min 0.2.0: dev and unparsable pass with warn", func(t *testing.T) {
		h, buf := gateHandler(t, "0.2.0")
		for _, v := range []string{"dev", "", "garbage", "v0.3.0"} {
			if rec := serve(h, v); rec.Code != http.StatusOK {
				t.Fatalf("header %q: status = %d, want 200 (unknown is not old)", v, rec.Code)
			}
		}
		if lines := strings.Count(buf.String(), "\n"); lines != 4 {
			t.Fatalf("log lines = %d, want 4 (one warn per unknown value): %s", lines, buf.String())
		}
		if !strings.Contains(buf.String(), "daemon_version=dev") {
			t.Errorf("warn should carry the raw value: %s", buf.String())
		}
	})

	t.Run("ordering: min 0.10.0 rejects 0.9.9 (numeric compare, not string)", func(t *testing.T) {
		h, _ := gateHandler(t, "0.10.0")
		if rec := serve(h, "0.9.9"); rec.Code != http.StatusUpgradeRequired {
			t.Fatalf("0.9.9 vs 0.10.0: status = %d, want 426", rec.Code)
		}
		if rec := serve(h, "0.10.0"); rec.Code != http.StatusOK {
			t.Fatalf("0.10.0 vs 0.10.0: status = %d, want 200", rec.Code)
		}
	})
}

// TestDaemonVersionGate_LogRateLimit：同一旧版本连打 3 次（< 60s 内）只产生
// 1 条 warn——旧 daemon 无退避无限重试（PRD F4），不限流会打爆日志。
func TestDaemonVersionGate_LogRateLimit(t *testing.T) {
	h, buf := gateHandler(t, "0.2.0")
	for i := 0; i < 3; i++ {
		if rec := serve(h, "0.1.0"); rec.Code != http.StatusUpgradeRequired {
			t.Fatalf("request %d: status = %d, want 426", i, rec.Code)
		}
	}
	if lines := strings.Count(buf.String(), "\n"); lines != 1 {
		t.Fatalf("log lines = %d, want 1 (rate-limited): %s", lines, buf.String())
	}

	// 同样限流「未知值」的放行 warn。
	h2, buf2 := gateHandler(t, "0.2.0")
	for i := 0; i < 3; i++ {
		if rec := serve(h2, "dev"); rec.Code != http.StatusOK {
			t.Fatalf("request %d: status = %d, want 200", i, rec.Code)
		}
	}
	if lines := strings.Count(buf2.String(), "\n"); lines != 1 {
		t.Fatalf("unknown-value log lines = %d, want 1: %s", lines, buf2.String())
	}
}

// TestDaemonVersionGate_DevBuildNeverRejected：闸门自身按 D7 永远放行 dev，
// 无论 min 配成什么（压成一行防止将来有人加「拒绝 dev」开关时无测试兜底）。
func TestDaemonVersionGate_DevBuildNeverRejected(t *testing.T) {
	for _, min := range []string{"", "0.0.1", "99.99.99"} {
		h, _ := gateHandler(t, min)
		if rec := serve(h, "dev"); rec.Code != http.StatusOK {
			t.Fatalf("min=%q: dev status = %d, want 200", min, rec.Code)
		}
	}
}

// 防止 version 包 API 变化悄悄破坏闸门语义：Parse 拒绝的值一律不比较。
func TestDaemonVersionGate_ParseContract(t *testing.T) {
	for _, bad := range []string{"", "dev", "0.2", "0.2.0-rc1", "v0.2.0", "01.2.0"} {
		if _, ok := version.Parse(bad); ok {
			t.Fatalf("version.Parse(%q) = ok, gate treats it as unknown", bad)
		}
	}
}
