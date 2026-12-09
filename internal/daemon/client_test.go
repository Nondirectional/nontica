package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"nontica/internal/protocol"
	"nontica/internal/version"
)

func TestClientProtocol(t *testing.T) {
	var (
		registerReq  protocol.DaemonRegisterRequest
		heartbeatReq protocol.DaemonHeartbeatRequestPayload
		claimReq     protocol.ClaimTasksRequest
		startReq     protocol.StartTaskRequest
		messagesReq  protocol.ReportTaskMessagesRequest
		completeReq  protocol.TaskCompleteRequest
		failReq      protocol.TaskFailRequest
		cancelReq    protocol.TaskCancelAckRequest
		ackReq       protocol.AckSupplementRequest
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			t.Errorf("%s %s authorization = %q", r.Method, r.URL.Path, got)
		}
		if got := r.Header.Get("X-Client-Platform"); got != clientPlatform {
			t.Errorf("X-Client-Platform = %q", got)
		}
		if got := r.Header.Get("X-Client-Capabilities"); got != clientCapabilities {
			t.Errorf("X-Client-Capabilities = %q", got)
		}
		if got := r.Header.Get("X-Client-OS"); got == "" {
			t.Error("X-Client-OS is empty")
		}
		// 版本头是构建时注入的 real version（R2.1），dev 构建下就是 "dev"；
		// 非空即通过 —— 具体值由 upgrade_wait_test.go 用包级变量赋值钉死。
		if got := r.Header.Get("X-Client-Version"); got != version.Version {
			t.Errorf("X-Client-Version = %q, want %q", got, version.Version)
		}

		decode := func(dst any) {
			if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
				t.Errorf("%s %s decode: %v", r.Method, r.URL.Path, err)
			}
		}
		w.Header().Set("Content-Type", "application/json")

		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/register":
			decode(&registerReq)
			_ = json.NewEncoder(w).Encode(protocol.DaemonRegisterResponse{Runtimes: []protocol.RegisteredRuntime{
				{ID: "runtime-1", Provider: "pi", Status: "online", MaxConcurrentTasks: 2},
			}})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/heartbeat":
			decode(&heartbeatReq)
			_ = json.NewEncoder(w).Encode(protocol.DaemonHeartbeatAckPayload{
				RuntimeID: "runtime-1", Status: "ok", CancelTaskIDs: []string{"cancel-me"},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/claim":
			decode(&claimReq)
			_ = json.NewEncoder(w).Encode(protocol.ClaimTasksResponse{Tasks: []protocol.ClaimedTask{{
				ID: "task-1", RuntimeID: "runtime-1", Prompt: "hi", Cwd: "/tmp", DispatchedAt: "2026-01-01T00:00:00.000000Z",
			}}})

		case r.Method == http.MethodGet && r.URL.Path == "/api/daemon/tasks/task-1/status":
			_ = json.NewEncoder(w).Encode(protocol.TaskStatusResponse{
				TaskID: "task-1", Status: "running", CancelRequested: true, SupplementsPending: 2,
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-1/start":
			decode(&startReq)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "task-1"})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/stale/start":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":"task claim is stale"}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-1/messages":
			decode(&messagesReq)
			_ = json.NewEncoder(w).Encode(protocol.ReportTaskMessagesResponse{Created: 1})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-1/supplements/claim":
			_ = json.NewEncoder(w).Encode(protocol.SupplementsResponse{
				Supplements: []protocol.Supplement{{ID: "supp-1", Message: "keep going"}},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-1/supplements/supp-1/ack":
			decode(&ackReq)
			_ = json.NewEncoder(w).Encode(map[string]string{"status": ackReq.Status})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-1/complete":
			decode(&completeReq)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "task-1"})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-1/fail":
			decode(&failReq)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "task-1"})

		case r.Method == http.MethodPost && r.URL.Path == "/api/daemon/tasks/task-1/cancel-ack":
			decode(&cancelReq)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "task-1"})

		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))
		}
	}))
	defer server.Close()

	cfg := Config{ServerURL: server.URL + "/", DaemonToken: "test-token"}
	client := NewClient(cfg, "daemon-1", server.Client())
	ctx := context.Background()

	registered, regErr := client.Register(ctx, protocol.DaemonRegisterRequest{
		DaemonID: "daemon-1", DeviceName: "host", CLIVersion: "v1",
		Runtimes: []protocol.DaemonRegisterRuntime{{Provider: "pi", MaxConcurrentTasks: 2}},
	})
	if regErr != nil {
		t.Fatalf("register: %v", regErr)
	}
	if len(registered.Runtimes) != 1 || registered.Runtimes[0].ID != "runtime-1" {
		t.Fatalf("register response: %+v", registered)
	}
	if registerReq.DaemonID != "daemon-1" || len(registerReq.Runtimes) != 1 {
		t.Fatalf("register request: %+v", registerReq)
	}

	ack, hbErr := client.Heartbeat(ctx, "runtime-1", nil)
	if hbErr != nil {
		t.Fatalf("heartbeat: %v", hbErr)
	}
	if heartbeatReq.RuntimeID != "runtime-1" || len(ack.CancelTaskIDs) != 1 {
		t.Fatalf("heartbeat: req=%+v ack=%+v", heartbeatReq, ack)
	}

	claim, claimErr := client.ClaimTasks(ctx, []string{"runtime-1"}, 3)
	if claimErr != nil {
		t.Fatalf("claim: %v", claimErr)
	}
	if claimReq.DaemonID != "daemon-1" || claimReq.MaxTasks != 3 || len(claim.Tasks) != 1 {
		t.Fatalf("claim: req=%+v resp=%+v", claimReq, claim)
	}

	status, statusErr := client.GetTaskStatus(ctx, "task-1")
	if statusErr != nil {
		t.Fatalf("status: %v", statusErr)
	}
	if !status.CancelRequested || status.SupplementsPending != 2 {
		t.Fatalf("status: %+v", status)
	}

	if err := client.StartTask(ctx, "task-1", "runtime-1", "2026-01-01T00:00:00.000000Z"); err != nil {
		t.Fatalf("start: %v", err)
	}
	if startReq.RuntimeID != "runtime-1" || startReq.DispatchedAt == "" {
		t.Fatalf("start request: %+v", startReq)
	}

	if err := client.StartTask(ctx, "stale", "runtime-1", "2026-01-01T00:00:00.000000Z"); !errors.Is(err, ErrStaleClaim) {
		t.Fatalf("stale start error = %v, want ErrStaleClaim", err)
	}

	truncated := true
	if err := client.ReportTaskMessages(ctx, "task-1", []protocol.TaskMessage{{
		IdempotencyKey: "task-1:1", Seq: 1, Type: "tool_result", Tool: "bash",
		Output: "hi", OutputTruncated: &truncated,
	}}); err != nil {
		t.Fatalf("messages: %v", err)
	}
	if len(messagesReq.Messages) != 1 || messagesReq.Messages[0].IdempotencyKey != "task-1:1" ||
		messagesReq.Messages[0].OutputTruncated == nil || !*messagesReq.Messages[0].OutputTruncated {
		t.Fatalf("messages request: %+v", messagesReq)
	}

	supplements, err := client.ClaimSupplements(ctx, "task-1")
	if err != nil {
		t.Fatalf("claim supplements: %v", err)
	}
	if len(supplements) != 1 || supplements[0].ID != "supp-1" {
		t.Fatalf("supplements: %+v", supplements)
	}
	if err := client.AckSupplement(ctx, "task-1", "supp-1", "delivered"); err != nil {
		t.Fatalf("ack supplement: %v", err)
	}
	if ackReq.Status != "delivered" {
		t.Fatalf("ack supplement request: %+v", ackReq)
	}

	if err := client.CompleteTask(ctx, "task-1", protocol.TaskCompleteRequest{Output: "done", SessionID: "s", WorkDir: "/w"}); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if completeReq.Output != "done" {
		t.Fatalf("complete request: %+v", completeReq)
	}

	if err := client.FailTask(ctx, "task-1", protocol.TaskFailRequest{Error: "bad", FailureReason: "agent_error"}); err != nil {
		t.Fatalf("fail: %v", err)
	}
	if failReq.FailureReason != "agent_error" {
		t.Fatalf("fail request: %+v", failReq)
	}

	if err := client.AckCancelled(ctx, "task-1", protocol.TaskCancelAckRequest{WorkDir: "/w"}); err != nil {
		t.Fatalf("cancel-ack: %v", err)
	}
	if cancelReq.WorkDir != "/w" {
		t.Fatalf("cancel-ack request: %+v", cancelReq)
	}
}

func TestIsPermanent(t *testing.T) {
	tests := []struct {
		name      string
		err       error
		permanent bool
	}{
		{"nil", nil, false},
		{"bad request", &requestError{StatusCode: http.StatusBadRequest}, true},
		{"unauthorized", &requestError{StatusCode: http.StatusUnauthorized}, true},
		{"timeout", &requestError{StatusCode: http.StatusRequestTimeout}, false},
		{"rate limit", &requestError{StatusCode: http.StatusTooManyRequests}, false},
		{"server error", &requestError{StatusCode: http.StatusInternalServerError}, false},
		{"transport", &requestError{Err: errors.New("connection refused")}, false},
		{"plain error", errors.New("boom"), false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsPermanent(tc.err); got != tc.permanent {
				t.Fatalf("IsPermanent = %v, want %v", got, tc.permanent)
			}
		})
	}
}
