package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const codexTestThreadID = "thread-1"

func TestCodexThreadParamsPolicyAndResume(t *testing.T) {
	tests := []struct {
		name       string
		opts       ExecOptions
		wantResume bool
		wantParams map[string]any
	}{
		{
			name: "api start",
			opts: ExecOptions{Source: "api", Cwd: "/tmp/work", Model: "m1"},
			wantParams: map[string]any{
				"approvalPolicy":        "never",
				"sandbox":               "danger-full-access",
				"cwd":                   "/tmp/work",
				"model":                 "m1",
				"ephemeral":             true,
				"developerInstructions": "",
			},
		},
		{
			name:       "auto resume",
			opts:       ExecOptions{Source: "auto", Cwd: "/tmp/work", CodexThreadID: codexTestThreadID},
			wantResume: true,
			wantParams: map[string]any{
				"approvalPolicy":        "never",
				"sandbox":               "workspace-write",
				"cwd":                   "/tmp/work",
				"threadId":              codexTestThreadID,
				"developerInstructions": "",
			},
		},
		{
			name:       "cli resume",
			opts:       ExecOptions{Source: "cli", Cwd: "/tmp/work", CodexThreadID: codexTestThreadID},
			wantResume: true,
			wantParams: map[string]any{
				"approvalPolicy":        "never",
				"sandbox":               "danger-full-access",
				"cwd":                   "/tmp/work",
				"threadId":              codexTestThreadID,
				"developerInstructions": "",
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			params, err := codexThreadParams(tc.opts)
			if err != nil {
				t.Fatalf("codexThreadParams: %v", err)
			}
			if !reflect.DeepEqual(params, tc.wantParams) {
				t.Fatalf("params = %#v, want %#v", params, tc.wantParams)
			}
			_, resume := params["threadId"]
			if resume != tc.wantResume {
				t.Fatalf("resume = %v, want %v", resume, tc.wantResume)
			}
			if tc.wantResume && params["ephemeral"] != nil {
				t.Fatalf("resume params must not set ephemeral: %#v", params)
			}
		})
	}
}

func TestCodexThreadParamsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts ExecOptions
	}{
		{"unknown source", ExecOptions{Source: "background", Cwd: "/tmp/work"}},
		{"empty source", ExecOptions{Cwd: "/tmp/work"}},
		{"relative cwd", ExecOptions{Source: "api", Cwd: "work"}},
		{"empty cwd", ExecOptions{Source: "api"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if params, err := codexThreadParams(tc.opts); err == nil {
				t.Fatalf("codexThreadParams = %#v, want error", params)
			}
		})
	}
}

func TestCodexDeveloperInstructionsOrder(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "brief.md")
	second := filepath.Join(dir, "agent.md")
	missing := filepath.Join(dir, "missing.md")
	empty := filepath.Join(dir, "empty.md")
	partial := []string{first, missing}
	for path, content := range map[string]string{
		first:  "brief text",
		second: "agent text",
		empty:  "  \n",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	params, err := codexThreadParams(ExecOptions{
		Source:              "api",
		Cwd:                 "/tmp/work",
		AppendSystemPrompts: []string{first, empty, second},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := params["developerInstructions"]; got != "brief text\n\nagent text" {
		t.Fatalf("developerInstructions = %q", got)
	}
	if _, err := codexThreadParams(ExecOptions{
		Source:              "api",
		Cwd:                 "/tmp/work",
		AppendSystemPrompts: partial,
	}); err == nil || !strings.Contains(err.Error(), "read codex developer instruction") {
		t.Fatalf("missing instruction file error = %v", err)
	}
}

func TestCheckCodexThread(t *testing.T) {
	response := json.RawMessage(`{"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"},"thread":{"id":"thread-1"},"model":"m1"}`)
	threadID, model, err := checkCodexThread(ExecOptions{Source: "api"}, response)
	if err != nil {
		t.Fatalf("checkCodexThread: %v", err)
	}
	if threadID != codexTestThreadID || model != "m1" {
		t.Fatalf("threadID=%q model=%q", threadID, model)
	}

	autoResponse := json.RawMessage(`{"approvalPolicy":"never","sandbox":{"type":"workspaceWrite","networkAccess":false,"writableRoots":[]},"thread":{"id":"thread-2"},"model":"m2"}`)
	threadID, model, err = checkCodexThread(ExecOptions{Source: "auto"}, autoResponse)
	if err != nil {
		t.Fatalf("checkCodexThread(auto): %v", err)
	}
	if threadID != "thread-2" || model != "m2" {
		t.Fatalf("threadID=%q model=%q", threadID, model)
	}

	resumeOpts := ExecOptions{Source: "cli", Cwd: "/tmp/work", CodexThreadID: codexTestThreadID}
	if _, _, err := checkCodexThread(resumeOpts, response); err != nil {
		t.Fatalf("matching resume response: %v", err)
	}
	resumeMismatch := json.RawMessage(`{"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"},"thread":{"id":"other-thread"},"model":"m1"}`)
	if _, _, err := checkCodexThread(resumeOpts, resumeMismatch); err == nil || !strings.Contains(err.Error(), "thread id") {
		t.Fatalf("mismatched resume response error = %v", err)
	}

	for _, tc := range []struct {
		name     string
		source   string
		response string
	}{
		{"invalid json", "api", `{"thread":`},
		{"unknown source", "background", string(response)},
		{"wrong approval", "api", `{"approvalPolicy":"on-request","sandbox":{"type":"dangerFullAccess"},"thread":{"id":"thread-1"},"model":"m1"}`},
		{"wrong sandbox", "api", `{"approvalPolicy":"never","sandbox":{"type":"workspaceWrite"},"thread":{"id":"thread-1"},"model":"m1"}`},
		{"auto inherits yolo sandbox", "auto", string(response)},
		{"auto network enabled", "auto", `{"approvalPolicy":"never","sandbox":{"type":"workspaceWrite","networkAccess":true,"writableRoots":[]},"thread":{"id":"thread-2"},"model":"m2"}`},
		{"auto writable roots", "auto", `{"approvalPolicy":"never","sandbox":{"type":"workspaceWrite","networkAccess":false,"writableRoots":["/tmp"]},"thread":{"id":"thread-2"},"model":"m2"}`},
		{"missing thread id", "api", `{"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"},"thread":{},"model":"m1"}`},
		{"missing model", "api", `{"approvalPolicy":"never","sandbox":{"type":"dangerFullAccess"},"thread":{"id":"thread-1"},"model":""}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := checkCodexThread(ExecOptions{Source: tc.source}, json.RawMessage(tc.response)); err == nil {
				t.Fatal("checkCodexThread succeeded, want error")
			}
		})
	}
}

func TestCodexTurnParams(t *testing.T) {
	params, err := codexTurnParams(codexTestThreadID, "hello", ExecOptions{
		Source:        "auto",
		Cwd:           "/tmp/work",
		Model:         "m1",
		ThinkingLevel: "high",
	})
	if err != nil {
		t.Fatalf("codexTurnParams: %v", err)
	}
	want := map[string]any{
		"threadId":       codexTestThreadID,
		"input":          []map[string]any{{"type": "text", "text": "hello"}},
		"approvalPolicy": "never",
		"sandboxPolicy":  map[string]any{"type": "workspaceWrite", "networkAccess": false, "writableRoots": []string{}},
		"cwd":            "/tmp/work",
		"model":          "m1",
		"effort":         "high",
	}
	if !reflect.DeepEqual(params, want) {
		t.Fatalf("params = %#v, want %#v", params, want)
	}
	yolo, err := codexTurnParams(codexTestThreadID, "hello", ExecOptions{Source: "cli", Cwd: "/tmp/work"})
	if err != nil {
		t.Fatal(err)
	}
	if got := yolo["sandboxPolicy"]; !reflect.DeepEqual(got, map[string]any{"type": "dangerFullAccess"}) {
		t.Fatalf("cli sandboxPolicy = %#v", got)
	}
	if _, hasEffort := yolo["effort"]; hasEffort || yolo["model"] != nil {
		t.Fatalf("unset model/effort must be omitted: %#v", yolo)
	}
	off, err := codexTurnParams(codexTestThreadID, "hello", ExecOptions{Source: "api", Cwd: "/tmp/work", ThinkingLevel: "off"})
	if err != nil {
		t.Fatal(err)
	}
	if off["effort"] != "none" {
		t.Fatalf("off effort = %v, want none", off["effort"])
	}
}

func TestCodexTurnParamsImages(t *testing.T) {
	image := ImageContent{Type: "image", Data: "YWJj", MimeType: "image/png"}
	params, err := codexTurnParams(codexTestThreadID, "look", ExecOptions{
		Source: "api",
		Cwd:    "/tmp/work",
		Model:  "vision-model",
		Images: []ImageContent{image},
		CodexSupportsImages: func(model string) bool {
			return model == "vision-model"
		},
	})
	if err != nil {
		t.Fatalf("codexTurnParams: %v", err)
	}
	wantInput := []map[string]any{
		{"type": "text", "text": "look"},
		{"type": "image", "url": "data:image/png;base64,YWJj"},
	}
	if !reflect.DeepEqual(params["input"], wantInput) {
		t.Fatalf("input = %#v, want %#v", params["input"], wantInput)
	}

	unsupported, err := codexTurnParams(codexTestThreadID, "look", ExecOptions{
		Source: "api",
		Cwd:    "/tmp/work",
		Model:  "vision-model",
		Images: []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/bmp"}},
		CodexSupportsImages: func(string) bool {
			return true
		},
	})
	if err == nil {
		t.Fatalf("unsupported image accepted: %#v", unsupported)
	}
}

func TestCodexTurnParamsFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts ExecOptions
	}{
		{"unknown source", ExecOptions{Source: "auto-run", Cwd: "/tmp/work"}},
		{"relative cwd", ExecOptions{Source: "api", Cwd: "work"}},
		{"unknown thinking level", ExecOptions{Source: "api", Cwd: "/tmp/work", ThinkingLevel: "ultra"}},
		{"images without capability", ExecOptions{Source: "api", Cwd: "/tmp/work", Images: []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}}}},
		{"images unsupported by model", ExecOptions{
			Source: "api",
			Cwd:    "/tmp/work",
			Model:  "text-only",
			Images: []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}},
			CodexSupportsImages: func(string) bool {
				return false
			},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if params, err := codexTurnParams(codexTestThreadID, "hello", tc.opts); err == nil {
				t.Fatalf("codexTurnParams = %#v, want error", params)
			}
		})
	}
	if params, err := codexTurnParams("  ", "hello", ExecOptions{Source: "api", Cwd: "/tmp/work"}); err == nil {
		t.Fatalf("empty thread id accepted: %#v", params)
	}
}

func TestCodexEffortMapping(t *testing.T) {
	for level, want := range map[string]string{
		"":        "",
		"off":     "none",
		"minimal": "minimal",
		" LOW ":   "low",
		"medium":  "medium",
		"high":    "high",
		"xhigh":   "xhigh",
	} {
		got, err := codexEffort(level)
		if err != nil || got != want {
			t.Fatalf("codexEffort(%q) = %q, %v; want %q", level, got, err, want)
		}
	}
	for _, level := range []string{"ultra", "unknown"} {
		if _, err := codexEffort(level); err == nil || !strings.Contains(err.Error(), "thinking level") {
			t.Fatalf("codexEffort(%q) error = %v", level, err)
		}
	}
}
