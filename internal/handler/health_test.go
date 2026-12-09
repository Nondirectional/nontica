package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nontica/internal/config"
	"nontica/internal/daemonws"
	"nontica/internal/protocol"
	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// wsIdentity builds the daemonws.ClientIdentity the WS heartbeat handler
// expects for a seeded runtime's daemon.
func wsIdentity(daemonID string) daemonws.ClientIdentity {
	return daemonws.ClientIdentity{DaemonID: daemonID}
}

// health_test.go + heartbeat ack 用例（12-09-release-version-foundation，AC8/AC9）。

// TestHealth_OK（AC9，db 通）：200 体带身份键 service="nontica" 与 version；
// min_client_version 未配置时键缺省（omitempty），配置后出现。
func TestHealth_OK(t *testing.T) {
	pool := newTestPool(t)
	cfg := config.Config{RuntimeStaleSeconds: 150, RuntimeReconnectGraceSeconds: 150, RunningStaleSeconds: 150}
	h := &Handler{DB: db.New(pool), Svc: service.New(pool), Cfg: cfg}
	r := chi.NewRouter()
	r.Get("/api/health", h.Health)

	rec := requestJSON(t, r, http.MethodGet, "/api/health", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatal(err)
	}
	if string(m["status"]) != `"ok"` {
		t.Errorf("status = %s, want \"ok\"", m["status"])
	}
	if string(m["service"]) != `"nontica"` {
		t.Errorf("service = %s, want \"nontica\"", m["service"])
	}
	if _, ok := m["version"]; !ok {
		t.Errorf("version key missing from %s", rec.Body.String())
	}
	if _, ok := m["min_client_version"]; ok {
		t.Errorf("min_client_version present without config: %s", rec.Body.String())
	}
	if _, ok := m["latest_client_version"]; ok {
		t.Errorf("latest_client_version present without config: %s", rec.Body.String())
	}

	// 配置 min_client_version 后键出现。
	h.Cfg.MinClientVersion = "0.1.0"
	h.Cfg.LatestClientVersion = "0.3.0"
	rec = requestJSON(t, r, http.MethodGet, "/api/health", "")
	var withGates struct {
		MinClientVersion    string `json:"min_client_version"`
		LatestClientVersion string `json:"latest_client_version"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &withGates); err != nil {
		t.Fatal(err)
	}
	if withGates.MinClientVersion != "0.1.0" || withGates.LatestClientVersion != "0.3.0" {
		t.Fatalf("gate fields = %+v, want 0.1.0/0.3.0", withGates)
	}
}

// TestHealth_DBUnavailable（AC9，db 不通）：503 体仍恰为
// {"error":"database unavailable"}——desktop 现有测试钉死的形状（R5.1），
// 不许因为 health 加字段而变化。
func TestHealth_DBUnavailable(t *testing.T) {
	if testDSN() == "" {
		t.Skip("DATABASE_URL not set; nothing to prove a closed pool against")
	}
	// 指向一个已 Close 的池：每次 Ping 都确定性失败，不依赖网络状态。
	pool, err := newUnreachablePool(t)
	if err != nil {
		t.Fatalf("build pool: %v", err)
	}
	h := &Handler{Svc: service.New(pool), Cfg: config.Config{}}
	r := chi.NewRouter()
	r.Get("/api/health", h.Health)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
	if got := strings.TrimSpace(rec.Body.String()); got != `{"error":"database unavailable"}` {
		t.Fatalf("body = %s, want {\"error\":\"database unavailable\"}", got)
	}
}

// newUnreachablePool builds a pgxpool over a control connection that is closed
// immediately, so every Ping fails fast without network flakiness.
func newUnreachablePool(t *testing.T) (*pgxpool.Pool, error) {
	t.Helper()
	pool, err := pgxpool.New(context.Background(), testDSN())
	if err != nil {
		return nil, err
	}
	t.Cleanup(pool.Close)
	// Ping once, then Close: a closed pool fails every subsequent Ping
	// deterministically (pgxpool.ErrClosed), no external state involved.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = pool.Ping(ctx)
	pool.Close()
	return pool, nil
}

// TestHeartbeatAckLatestDaemonVersion（AC8）：NONTICA_LATEST_DAEMON_VERSION 经
// HTTP 心跳 ack 与 WS 心跳 ack 双通道下发；置空后 json.Marshal 不含该键。
func TestHeartbeatAckLatestDaemonVersion(t *testing.T) {
	pool := newTestPool(t)
	h, router, _ := newDaemonHandler(t, pool, noopNotifier{})
	runtime := seedRuntime(t, h.DB)

	t.Run("http ack carries latest when configured", func(t *testing.T) {
		h.Cfg.LatestDaemonVersion = "0.3.0"
		rec := postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
			RuntimeID: uuidString(runtime.ID),
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
		}
		var ack protocol.DaemonHeartbeatAckPayload
		if err := json.Unmarshal(rec.Body.Bytes(), &ack); err != nil {
			t.Fatal(err)
		}
		if ack.LatestDaemonVersion != "0.3.0" {
			t.Fatalf("http ack latest_daemon_version = %q, want 0.3.0", ack.LatestDaemonVersion)
		}
	})

	t.Run("ws ack carries latest when configured", func(t *testing.T) {
		h.Cfg.LatestDaemonVersion = "0.3.0"
		ack, err := h.handleWSHeartbeat(context.Background(), wsIdentity(runtime.DaemonID), uuidString(runtime.ID))
		if err != nil {
			t.Fatal(err)
		}
		if ack.LatestDaemonVersion != "0.3.0" {
			t.Fatalf("ws ack latest_daemon_version = %q, want 0.3.0", ack.LatestDaemonVersion)
		}
	})

	t.Run("unset omits the key on both channels", func(t *testing.T) {
		h.Cfg.LatestDaemonVersion = ""
		rec := postBody(t, router, "/api/daemon/heartbeat", protocol.DaemonHeartbeatRequestPayload{
			RuntimeID: uuidString(runtime.ID),
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		if _, ok := m["latest_daemon_version"]; ok {
			t.Fatalf("http ack carries latest_daemon_version when unset: %s", rec.Body.String())
		}

		ack, err := h.handleWSHeartbeat(context.Background(), wsIdentity(runtime.DaemonID), uuidString(runtime.ID))
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(ack)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "latest_daemon_version") {
			t.Fatalf("ws ack carries latest_daemon_version when unset: %s", raw)
		}
	})
}
