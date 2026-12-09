package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"

	"nontica/internal/protocol"
)

// daemon_register_version_test.go（12-09-release-version-foundation，AC7）：
// 注册体新增的 daemon_version（nontica daemon 自身版本）落库 agent_runtime.
// daemon_version 并经 GET .../runtimes 的 daemon_version 键暴露；cli_version
// 语义不变，永远是 pi 版本。旧 daemon 不发该字段 → 键缺省（列 NULL）。

// TestDaemonRegisterStoresDaemonVersion：带 daemon_version 注册 → runtime 行
// 与 runtimes 列表都带 "0.2.0"；不带 → 键缺省。cli_version 全程为传入的 pi 版本。
func TestDaemonRegisterStoresDaemonVersion(t *testing.T) {
	pool := newTestPool(t)
	h, _, _ := newDaemonHandler(t, pool, noopNotifier{})
	// 只挂本测试需要的两条路由（newDaemonHandler 的 router 只含 heartbeat）。
	router := chi.NewRouter()
	router.Post("/api/daemon/register", h.DaemonRegister)
	router.Get("/api/runtimes", h.ListRuntimes)
	daemonID := "test-register-version-" + t.Name() + "-" + uuid.NewString()
	t.Cleanup(func() { _ = h.DB.DeleteAgentRuntime(context.Background(), daemonID) })

	// 1. 带 daemon_version="0.2.0" 注册。
	rec := postBody(t, router, "/api/daemon/register", protocol.DaemonRegisterRequest{
		DaemonID:      daemonID,
		DeviceName:    "host-a",
		CLIVersion:    "pi-5.0.1",
		DaemonVersion: "0.2.0",
		Runtimes:      []protocol.DaemonRegisterRuntime{{Provider: "pi", MaxConcurrentTasks: 2}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("register status = %d, body %s", rec.Code, rec.Body.String())
	}
	var reg protocol.DaemonRegisterResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &reg); err != nil {
		t.Fatal(err)
	}
	if len(reg.Runtimes) != 1 {
		t.Fatalf("register response: %+v", reg)
	}

	// 2. runtimes 列表：daemon_version="0.2.0"，cli_version 仍是 pi 版本。
	list := requestJSON(t, router, http.MethodGet, "/api/runtimes", "")
	if list.Code != http.StatusOK {
		t.Fatalf("list runtimes status = %d, body %s", list.Code, list.Body.String())
	}
	var out struct {
		Runtimes []runtimeResponse `json:"runtimes"`
	}
	if err := json.Unmarshal(list.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	var found *runtimeResponse
	for i := range out.Runtimes {
		if out.Runtimes[i].DaemonID == daemonID {
			found = &out.Runtimes[i]
			break
		}
	}
	if found == nil {
		t.Fatalf("runtime for %s not in list: %+v", daemonID, out.Runtimes)
	}
	if found.DaemonVersion == nil || *found.DaemonVersion != "0.2.0" {
		t.Fatalf("daemon_version = %+v, want \"0.2.0\"", found.DaemonVersion)
	}
	if found.CliVersion == nil || *found.CliVersion != "pi-5.0.1" {
		t.Fatalf("cli_version = %+v, want \"pi-5.0.1\"", found.CliVersion)
	}

	// 3. 列是数据库里的真值：直接读行再核对响应映射。
	runtimeID, parseErr := parseUUID(reg.Runtimes[0].ID)
	if parseErr != nil {
		t.Fatal(parseErr)
	}
	row, err := h.DB.GetAgentRuntime(context.Background(), runtimeID)
	if err != nil {
		t.Fatal(err)
	}
	if !row.DaemonVersion.Valid || row.DaemonVersion.String != "0.2.0" {
		t.Fatalf("column daemon_version = %+v, want valid \"0.2.0\"", row.DaemonVersion)
	}
	resp := newRuntimeResponse(row)
	if resp.DaemonVersion == nil || *resp.DaemonVersion != "0.2.0" {
		t.Fatalf("response daemon_version = %+v, want \"0.2.0\"", resp.DaemonVersion)
	}

	// 4. 不带 daemon_version 重新注册（旧 daemon 形状）→ 覆盖为 NULL，键缺省。
	rec = postBody(t, router, "/api/daemon/register", protocol.DaemonRegisterRequest{
		DaemonID:   daemonID,
		DeviceName: "host-a",
		CLIVersion: "pi-5.0.1",
		Runtimes:   []protocol.DaemonRegisterRuntime{{Provider: "pi", MaxConcurrentTasks: 2}},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("re-register status = %d, body %s", rec.Code, rec.Body.String())
	}
	row, err = h.DB.GetAgentRuntime(context.Background(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	if row.DaemonVersion.Valid {
		t.Fatalf("column daemon_version = %+v, want NULL after downgrade-style register", row.DaemonVersion)
	}
	raw, err := json.Marshal(newRuntimeResponse(row))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	if _, ok := m["daemon_version"]; ok {
		t.Fatalf("daemon_version key present for unknown version: %s", raw)
	}
	if m["cli_version"] == nil || string(m["cli_version"]) != `"pi-5.0.1"` {
		t.Fatalf("cli_version = %s, want \"pi-5.0.1\"", m["cli_version"])
	}
}
