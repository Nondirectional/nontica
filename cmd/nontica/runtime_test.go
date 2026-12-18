package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func TestRuntimeModelJSONDistinguishesEmptyAndMissingThinkingLevels(t *testing.T) {
	var out struct {
		Runtimes []runtimeView `json:"runtimes"`
	}
	raw := `{"runtimes":[{"id":"rt-codex","provider":"codex","models":[
		{"id":"explicit-none","thinking_levels":[]},
		{"id":"legacy"},
		{"id":"supports-high","default":true,"thinking_levels":["low","high"]}
	]}]}`
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatalf("unmarshal runtimes: %v", err)
	}
	models := out.Runtimes[0].Models
	if len(models) != 3 {
		t.Fatalf("models = %d, want 3", len(models))
	}
	if models[0].ThinkingLevels == nil || len(models[0].ThinkingLevels) != 0 {
		t.Fatalf("explicit [] decoded as %#v, want non-nil empty", models[0].ThinkingLevels)
	}
	if models[1].ThinkingLevels != nil {
		t.Fatalf("missing thinking_levels decoded as %#v, want nil", models[1].ThinkingLevels)
	}
	explicit := formatRuntimeModel("codex", models[0])
	if !strings.Contains(explicit, "thinking_levels=[]（只可留空）") || strings.Contains(explicit, "旧服务端") {
		t.Fatalf("explicit empty format = %q", explicit)
	}
	legacy := formatRuntimeModel("codex", models[1])
	if !strings.Contains(legacy, "thinking_levels=未上报（旧服务端）") {
		t.Fatalf("legacy format = %q", legacy)
	}
	supported := formatRuntimeModel("codex", models[2])
	if !strings.Contains(supported, "default") || !strings.Contains(supported, "thinking_levels=low,high") {
		t.Fatalf("supported format = %q", supported)
	}
}

func TestFormatRuntimeModelMetadata(t *testing.T) {
	codex := runtimeModelView{
		ID:             "gpt-5",
		Name:           "GPT-5",
		Provider:       "openai",
		Reasoning:      true,
		Input:          []string{"text", "image"},
		Default:        true,
		ThinkingLevels: []string{"low", "high"},
	}
	got := formatRuntimeModel("codex", codex)
	for _, want := range []string{
		"gpt-5",
		"default",
		"name=GPT-5",
		"vendor=openai",
		"reasoning",
		"input=text,image",
		"thinking_levels=low,high",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("codex model = %q, missing %q", got, want)
		}
	}

	pi := runtimeModelView{ID: "sonnet", Provider: "anthropic"}
	if got := formatRuntimeModel("pi", pi); !strings.HasPrefix(got, "anthropic/sonnet") {
		t.Fatalf("pi model selector = %q, want anthropic/sonnet", got)
	}
}

func TestRuntimeBlockedReasonsAndPolicyCopy(t *testing.T) {
	reasons := []string{
		"session_unrecoverable",
		"bound_runtime_offline",
		"original_runtime_offline",
		"runtime_provider_mismatch",
		"model_unavailable",
		"credentials_required",
		"runtime_offline",
		"models_unavailable",
		"thinking_level_unavailable",
	}
	for _, reason := range reasons {
		got := formatBlockedReason(reason)
		if !strings.Contains(got, reason) || !strings.Contains(got, "—") {
			t.Errorf("formatBlockedReason(%q) = %q, want reason plus explanation", reason, got)
		}
	}
	if got := formatBlockedReason("future_reason"); got != "future_reason" {
		t.Fatalf("unknown blocked reason = %q, want server text verbatim", got)
	}
	if got := formatBlockedReason("original_runtime_offline"); !strings.Contains(got, "原执行机") || !strings.Contains(got, "等待原机上线") {
		t.Fatalf("original runtime reason = %q, want explicit original-runtime copy", got)
	}
	if got := formatBlockedReason("bound_runtime_offline"); !strings.Contains(got, "等待该机器") {
		t.Fatalf("bound runtime reason = %q, want explicit bound-runtime copy", got)
	}

	wantCodexPolicy := "人工发起的 Codex 任务使用 YOLO（关闭沙箱与审批，拥有执行机当前用户的文件与网络访问权限）；闲时自动任务仅工作区可写、无额外网络、不等待人工"
	if got := runtimePolicyDetail("codex"); got != wantCodexPolicy {
		t.Fatalf("codex policy = %q, want %q", got, wantCodexPolicy)
	}
	if got := taskPolicyShort("codex", "auto"); got != "工作区可写" {
		t.Fatalf("auto Codex short policy = %q, want 工作区可写", got)
	}
	wantAutoCodexPolicy := "Codex 闲时自动运行：工作区可写沙箱，无额外网络，不等待人工"
	if got := taskPolicyDetail("codex", "auto"); got != wantAutoCodexPolicy {
		t.Fatalf("auto Codex detail = %q, want %q", got, wantAutoCodexPolicy)
	}
	if got := taskPolicyShort("codex", "cli"); got != "YOLO" {
		t.Fatalf("manual Codex short policy = %q, want YOLO", got)
	}
	wantManualCodexPolicy := "人工 Codex 运行：YOLO（danger-full-access，关闭沙箱与审批，拥有执行机当前用户的文件与网络访问权限）"
	if got := taskPolicyDetail("codex", "cli"); got != wantManualCodexPolicy {
		t.Fatalf("manual Codex detail = %q, want %q", got, wantManualCodexPolicy)
	}
	for _, unknown := range []string{"", "  ", "future_source"} {
		if got := taskPolicyShort("codex", unknown); got != "未知来源" {
			t.Errorf("taskPolicyShort(%q) = %q, want 未知来源", unknown, got)
		}
		if got := taskPolicyDetail("codex", unknown); !strings.Contains(got, "权限策略待确认") || strings.Contains(got, "YOLO（") {
			t.Errorf("taskPolicyDetail(%q) = %q, want undecided policy without YOLO", unknown, got)
		}
	}
}

func TestRuntimeListShowsPolicyBlockedReasonAndModels(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/workspaces":
			writeJSONResponse(w, http.StatusOK, map[string]any{
				"workspaces": []workspaceView{{ID: "ws1", Name: "solo"}},
			})
		case "/api/workspaces/ws1/runtimes":
			var out struct {
				Runtimes []runtimeView `json:"runtimes"`
			}
			raw := `{"runtimes":[
				{"id":"rt-codex","daemon_id":"d1","provider":"codex","device_name":"builder","status":"online","max_concurrent_tasks":2,"blocked_reason":"credentials_required","models":[
					{"id":"gpt-5","name":"GPT-5","provider":"openai","reasoning":true,"input":["text","image"],"default":true,"thinking_levels":["low","high"]},
					{"id":"plain","thinking_levels":[]},
					{"id":"legacy"}
				]},
				{"id":"rt-pi","daemon_id":"d2","provider":"pi","status":"offline","max_concurrent_tasks":1,"blocked_reason":"runtime_offline","models":[]}
			]}`
			if err := json.Unmarshal([]byte(raw), &out); err != nil {
				t.Fatalf("unmarshal runtimes: %v", err)
			}
			writeJSONResponse(w, http.StatusOK, out)
		default:
			writeJSONResponse(w, http.StatusNotFound, map[string]any{"error": "not found"})
		}
	})

	out, err := runHTTPCLI(t, handler, "runtime", "list")
	if err != nil {
		t.Fatalf("runtime list: %v", err)
	}
	for _, want := range []string{
		"rt-codex",
		"builder",
		"permissions: 人工发起的 Codex 任务使用 YOLO（关闭沙箱与审批，拥有执行机当前用户的文件与网络访问权限）；闲时自动任务仅工作区可写、无额外网络、不等待人工",
		"blocked_reason: credentials_required —",
		"gpt-5",
		"default",
		"name=GPT-5",
		"vendor=openai",
		"reasoning",
		"input=text,image",
		"thinking_levels=low,high",
		"thinking_levels=[]（只可留空）",
		"thinking_levels=未上报（旧服务端）",
		"blocked_reason: runtime_offline —",
		"models: 未上报可用模型",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("runtime list output missing %q:\n%s", want, out)
		}
	}
}

func TestTaskWaitingAndRuntimeColumn(t *testing.T) {
	target := "runtime-original-123456789"
	actual := "runtime-actual-123456789"
	cancelAt := "2026-11-30T02:00:00Z"

	queuedTarget := taskView{Provider: "codex", Status: "queued", TargetRuntimeID: &target}
	if got := taskRuntimeColumn(queuedTarget); !strings.HasPrefix(got, "wait:") {
		t.Fatalf("queued target column = %q, want wait:", got)
	}
	if got := taskWaitingDetail(queuedTarget); !strings.Contains(got, target) || !strings.Contains(got, "等待指定执行机") {
		t.Fatalf("queued target wait = %q", got)
	}

	queuedAny := taskView{Provider: "codex", Status: "queued"}
	if got := taskRuntimeColumn(queuedAny); got != "any" {
		t.Fatalf("queued any column = %q, want any", got)
	}
	if got := taskWaitingDetail(queuedAny); got != "等待任一在线 codex 执行机" {
		t.Fatalf("queued any wait = %q", got)
	}

	runningWithCancel := taskView{
		Provider:          "codex",
		Status:            "running",
		RuntimeID:         &actual,
		CancelRequestedAt: &cancelAt,
	}
	if got := taskWaitingDetail(runningWithCancel); got != "已请求取消，等待执行机确认" {
		t.Fatalf("cancel wait = %q", got)
	}
	if got := taskRuntimeColumn(runningWithCancel); got != "runtime-" {
		t.Fatalf("running runtime column = %q, want first 8 chars", got)
	}
	if got := taskWaitingDetail(taskView{Status: "dispatched"}); !strings.Contains(got, "等待执行机开始运行") {
		t.Fatalf("dispatched wait = %q", got)
	}
	if got := taskWaitingDetail(taskView{Status: "completed", CancelRequestedAt: &cancelAt}); got != "" {
		t.Fatalf("terminal task wait = %q, want empty", got)
	}
}
