package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func codexSkillPeer(t *testing.T, scenario string) (ExecOptions, string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd := filepath.Join(root, "network-workspace")
	if err = os.MkdirAll(cwd, 0o700); err != nil {
		t.Fatal(err)
	}
	events := filepath.Join(root, "skill-events.log")
	launcher := filepath.Join(root, "codex")
	script := `#!/bin/sh
printf 'launch %s\n' "$$" >> "$P6_SKILL_EVENTS"
exec "$P6_SKILL_BIN" -test.run '^TestCodexSkillPeerProcess$'
`
	if err = os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("P6_SKILL_BIN", exe)
	t.Setenv("P6_SKILL_EVENTS", events)
	t.Setenv("P6_SKILL_SCENARIO", scenario)
	// Codex RPC strips both the NONTICA_* namespace and the two legacy token
	// names. The child peer fails if any management credential survives.
	t.Setenv("NONTICA_DAEMON_TOKEN", "management-secret")
	t.Setenv("NONTICA_HUMAN_TOKEN", "management-secret")
	t.Setenv("NONTICA_SERVER_URL", "http://127.0.0.1:9")
	t.Setenv("HUMAN_TOKEN", "legacy-secret")
	t.Setenv("DAEMON_TOKEN", "legacy-secret")
	return ExecOptions{
		ExecutablePath: launcher,
		Source:         "api",
		Cwd:            cwd,
		Model:          "demo",
		Timeout:        10 * time.Second,
	}, cwd, events
}

func codexSkillPath(cwd string) string {
	return filepath.Join(cwd, ".codex", "skills", "review", "SKILL.md")
}

func TestCodexSkillPeerProcess(t *testing.T) {
	scenario := os.Getenv("P6_SKILL_SCENARIO")
	if scenario == "" {
		return
	}
	defer os.Exit(0)

	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "NONTICA_") || upper == "HUMAN_TOKEN" || upper == "DAEMON_TOKEN" {
			os.Exit(20)
		}
	}
	events, err := os.OpenFile(os.Getenv("P6_SKILL_EVENTS"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		os.Exit(21)
	}
	defer func() { _ = events.Close() }()

	emit := func(v any) {
		if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
			os.Exit(22)
		}
	}
	logRPC := func(method string, params json.RawMessage) {
		var compact bytes.Buffer
		if len(params) > 0 {
			_ = json.Compact(&compact, params)
		}
		_, _ = fmt.Fprintf(events, "rpc %s %s\n", method, compact.String())
	}
	skillMeta := func(name, path string, enabled any) map[string]any {
		return map[string]any{
			"name":        name,
			"description": "Review changes",
			"path":        path,
			"scope":       "repo",
			"enabled":     enabled,
		}
	}
	var currentThread string
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			os.Exit(23)
		}
		logRPC(req.Method, req.Params)
		reply := func(result any) {
			emit(map[string]any{"id": req.ID, "result": result})
		}
		replyErr := func(code int, message string) {
			emit(map[string]any{"id": req.ID, "error": map[string]any{"code": code, "message": message}})
		}

		switch req.Method {
		case "initialize":
			reply(map[string]string{"userAgent": "skill-peer"})
		case "initialized":
		case "thread/start":
			currentThread = "thread-skill"
			reply(map[string]any{
				"thread":         map[string]string{"id": currentThread},
				"approvalPolicy": "never",
				"sandbox":        map[string]string{"type": "dangerFullAccess"},
				"model":          "demo",
			})
		case "skills/list":
			var params struct {
				Cwds        []string `json:"cwds"`
				ForceReload bool     `json:"forceReload"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil || len(params.Cwds) != 1 || params.Cwds[0] == "" || !params.ForceReload {
				os.Exit(24)
			}
			cwd := params.Cwds[0]
			path := codexSkillPath(cwd)
			skills := []any{skillMeta("review", path, true)}
			switch scenario {
			case "empty":
				skills = []any{}
			case "disabled":
				skills = []any{skillMeta("review", path, false)}
			case "missing":
				skills = []any{skillMeta("other", filepath.Join(cwd, ".codex", "skills", "other", "SKILL.md"), true)}
			case "mismatch-name":
				skills = []any{skillMeta("other", path, true)}
			case "mismatch-path":
				skills = []any{skillMeta("review", filepath.Join(cwd, ".codex", "skills", "other", "SKILL.md"), true)}
			case "malformed":
				reply(map[string]any{"data": "not-an-array"})
				continue
			case "hang":
				continue
			}
			reply(map[string]any{"data": []any{map[string]any{
				"cwd":    cwd,
				"skills": skills,
				"errors": []any{},
			}}})
		case "turn/start":
			reply(map[string]any{"turn": map[string]any{"id": "turn-skill", "status": "inProgress"}})
			emit(map[string]any{"method": "turn/completed", "params": map[string]any{
				"threadId": currentThread,
				"turn":     map[string]any{"id": "turn-skill", "status": "completed"},
			}})
		case "thread/read":
			var params struct {
				ThreadID string `json:"threadId"`
			}
			_ = json.Unmarshal(req.Params, &params)
			reply(map[string]any{"thread": map[string]any{
				"id": params.ThreadID,
				"turns": []any{map[string]any{
					"id":     "turn-skill",
					"status": "completed",
					"items":  []any{map[string]any{"type": "userMessage", "id": "item-1"}},
				}},
			}})
		default:
			replyErr(-32601, "unexpected method")
		}
	}
}

func readSkillEvents(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func findSkillEventLine(t *testing.T, events []string, prefix string) (int, string) {
	t.Helper()
	for i, line := range events {
		if strings.HasPrefix(line, prefix) {
			return i, strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("missing %q in events: %v", prefix, events)
	return -1, ""
}

func boolPointer(v bool) *bool { return &v }

func TestDecodeCodexSkills(t *testing.T) {
	const cwd = "/repo/project"
	const path = "/repo/project/.codex/skills/review/SKILL.md"
	tests := []struct {
		name    string
		raw     string
		want    []codexSkillMetadata
		wantErr bool
	}{
		{
			name: "matching cwd only",
			raw:  fmt.Sprintf(`{"data":[{"cwd":%q,"skills":[{"name":"review","description":"d","path":%q,"scope":"repo","enabled":true}]},{"cwd":"/other","skills":[{"name":"other","description":"","path":"/other/SKILL.md","scope":"repo","enabled":true}]}]}`, cwd, path),
			want: []codexSkillMetadata{{
				Name: "review", Description: "d", Path: path, Scope: "repo", Enabled: boolPointer(true),
			}},
		},
		{
			name: "empty result",
			raw:  fmt.Sprintf(`{"data":[{"cwd":%q,"skills":[]}]}`, cwd),
			want: []codexSkillMetadata{},
		},
		{
			name:    "missing cwd",
			raw:     `{"data":[{"cwd":"/other","skills":[]}]}`,
			wantErr: true,
		},
		{
			name:    "relative entry cwd",
			raw:     `{"data":[{"cwd":"repo/project","skills":[]}]}`,
			wantErr: true,
		},
		{
			name:    "duplicate cwd",
			raw:     fmt.Sprintf(`{"data":[{"cwd":%q,"skills":[]},{"cwd":%q,"skills":[]}]}`, cwd, cwd+"/"),
			wantErr: true,
		},
		{
			name:    "top level array",
			raw:     `[]`,
			wantErr: true,
		},
		{
			name:    "missing data",
			raw:     `{}`,
			wantErr: true,
		},
		{
			name:    "null data",
			raw:     `{"data":null}`,
			wantErr: true,
		},
		{
			name:    "object data",
			raw:     `{"data":{}}`,
			wantErr: true,
		},
		{
			name:    "null skills",
			raw:     fmt.Sprintf(`{"data":[{"cwd":%q,"skills":null}]}`, cwd),
			wantErr: true,
		},
		{
			name:    "object skills",
			raw:     fmt.Sprintf(`{"data":[{"cwd":%q,"skills":{}}]}`, cwd),
			wantErr: true,
		},
		{
			name:    "malformed skills elements",
			raw:     fmt.Sprintf(`{"data":[{"cwd":%q,"skills":["bad"]}]}`, cwd),
			wantErr: true,
		},
		{
			name:    "malformed json",
			raw:     `{"data":`,
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := decodeCodexSkills(json.RawMessage(tc.raw), cwd)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("decodeCodexSkills = %+v, want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("decodeCodexSkills: %v", err)
			}
			if got == nil {
				t.Fatal("successful decode returned nil slice")
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("decode = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestCodexSkillCommandsFiltersAndPreservesFields(t *testing.T) {
	skills := []codexSkillMetadata{
		{Name: "review", Description: "Review", Path: "/repo/.codex/skills/review/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "docs", Description: "Docs", Path: "/home/u/.codex/skills/docs/SKILL.md", Scope: "user", Enabled: boolPointer(true)},
		{Name: "disabled", Path: "/repo/.codex/skills/disabled/SKILL.md", Scope: "repo", Enabled: boolPointer(false)},
		{Name: "unknown", Path: "/repo/.codex/skills/unknown/SKILL.md", Scope: "repo"},
		{Name: "$review", Path: "/repo/.codex/skills/prefixed/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "/review", Path: "/repo/.codex/skills/slash/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "review/child", Path: "/repo/.codex/skills/child/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: `review\child`, Path: "/repo/.codex/skills/backslash/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "", Path: "/repo/.codex/skills/empty/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: " review", Path: "/repo/.codex/skills/space/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "re\nview", Path: "/repo/.codex/skills/newline/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "relative", Path: "relative/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "not-skill", Path: "/repo/README.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "unclean", Path: "/repo/a/../b/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
		{Name: "newline-path", Path: "/repo/a\nb/SKILL.md", Scope: "repo", Enabled: boolPointer(true)},
	}
	got := codexSkillCommands(skills)
	want := []CommandInfo{
		{Name: "review", Description: "Review", Source: "skill", Path: "/repo/.codex/skills/review/SKILL.md", Scope: "repo", Origin: "codex"},
		{Name: "docs", Description: "Docs", Source: "skill", Path: "/home/u/.codex/skills/docs/SKILL.md", Scope: "user", Origin: "codex"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %#v, want %#v", got, want)
	}
	if empty := codexSkillCommands(nil); empty == nil || len(empty) != 0 {
		t.Fatalf("nil catalog = %#v, want non-nil empty slice", empty)
	}
}

func TestListCodexSkillsUsesIsolatedShortLivedProbe(t *testing.T) {
	opts, cwd, eventsPath := codexSkillPeer(t, "ok")
	commands, err := ListCodexSkills(t.Context(), opts.ExecutablePath, opts)
	if err != nil {
		t.Fatalf("ListCodexSkills: %v", err)
	}
	want := []CommandInfo{{
		Name:        "review",
		Description: "Review changes",
		Source:      "skill",
		Path:        codexSkillPath(cwd),
		Scope:       "repo",
		Origin:      "codex",
	}}
	if !reflect.DeepEqual(commands, want) {
		t.Fatalf("commands = %#v, want %#v", commands, want)
	}
	events := readSkillEvents(t, eventsPath)
	launches := 0
	for _, line := range events {
		if strings.HasPrefix(line, "launch ") {
			launches++
		}
	}
	if launches != 1 {
		t.Fatalf("process launches = %d, want 1: %v", launches, events)
	}
	initIndex, _ := findSkillEventLine(t, events, "rpc initialize ")
	listIndex, listParams := findSkillEventLine(t, events, "rpc skills/list ")
	if initIndex >= listIndex {
		t.Fatalf("skills/list preceded initialize: %v", events)
	}
	if !strings.Contains(listParams, `"forceReload":true`) || !strings.Contains(listParams, fmt.Sprintf("%q", cwd)) {
		t.Fatalf("skills/list params = %s, want forceReload and cwd %q", listParams, cwd)
	}
	if _, turn := findOptionalSkillEvent(events, "rpc turn/start "); turn {
		t.Fatalf("catalog probe sent turn/start: %v", events)
	}
}

func findOptionalSkillEvent(events []string, prefix string) (int, bool) {
	for i, line := range events {
		if strings.HasPrefix(line, prefix) {
			return i, true
		}
	}
	return -1, false
}

func waitSkillEvent(path, prefix string, timeout time.Duration) ([]string, error) {
	deadline := time.Now().Add(timeout)
	var events []string
	for {
		data, err := os.ReadFile(path)
		if err == nil {
			text := strings.TrimSpace(string(data))
			if text != "" {
				events = strings.Split(text, "\n")
			}
			if _, ok := findOptionalSkillEvent(events, prefix); ok {
				return events, nil
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return events, fmt.Errorf("timed out waiting for %q in events: %v", prefix, events)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestListCodexSkillsEmptyAndMalformedCatalogs(t *testing.T) {
	t.Run("empty result is an empty catalog", func(t *testing.T) {
		opts, _, _ := codexSkillPeer(t, "empty")
		commands, err := ListCodexSkills(t.Context(), opts.ExecutablePath, opts)
		if err != nil {
			t.Fatalf("ListCodexSkills: %v", err)
		}
		if commands == nil || len(commands) != 0 {
			t.Fatalf("commands = %#v, want non-nil empty slice", commands)
		}
	})

	t.Run("malformed result is rejected after cleanup", func(t *testing.T) {
		opts, _, _ := codexSkillPeer(t, "malformed")
		commands, err := ListCodexSkills(t.Context(), opts.ExecutablePath, opts)
		if err == nil || !errors.Is(err, errCodexSkillInvalid) {
			t.Fatalf("ListCodexSkills = %#v, %v; want invalid catalog error", commands, err)
		}
	})

	t.Run("timeout cancels the hung probe after skills/list", func(t *testing.T) {
		opts, cwd, eventsPath := codexSkillPeer(t, "hang")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		safety := time.AfterFunc(10*time.Second, cancel)
		defer safety.Stop()
		type listResult struct {
			commands []CommandInfo
			err      error
		}
		result := make(chan listResult, 1)
		go func() {
			commands, err := ListCodexSkills(ctx, opts.ExecutablePath, opts)
			result <- listResult{commands: commands, err: err}
		}()
		if _, err := waitSkillEvent(eventsPath, "rpc skills/list ", 5*time.Second); err != nil {
			cancel()
			<-result
			t.Fatal(err)
		}
		started := time.Now()
		cancel()
		res := <-result
		commands, err := res.commands, res.err
		elapsed := time.Since(started)
		if err == nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("ListCodexSkills = %#v, %v; want context canceled", commands, err)
		}
		if errors.Is(err, ErrCleanupUnconfirmed) {
			t.Fatalf("ListCodexSkills cleanup was not confirmed: %v", err)
		}
		if elapsed > 2*time.Second {
			t.Fatalf("hung probe cleanup took %s, want bounded cleanup", elapsed)
		}
		events := readSkillEvents(t, eventsPath)
		_, listParams := findSkillEventLine(t, events, "rpc skills/list ")
		if !strings.Contains(listParams, `"forceReload":true`) || !strings.Contains(listParams, fmt.Sprintf("%q", cwd)) {
			t.Fatalf("skills/list params = %s, want forceReload and cwd %q", listParams, cwd)
		}
		var probePID int
		for _, line := range events {
			if pidText, ok := strings.CutPrefix(line, "launch "); ok {
				if _, scanErr := fmt.Sscanf(pidText, "%d", &probePID); scanErr != nil {
					t.Fatalf("parse probe pid from %q: %v", line, scanErr)
				}
			}
		}
		if probePID <= 0 {
			t.Fatalf("missing probe pid in events: %v", events)
		}
		probe := &exec.Cmd{Process: &os.Process{Pid: probePID}}
		if !waitProcessGroupGone(probe, 0) {
			t.Fatalf("probe process group %d remains after timeout cleanup", probePID)
		}
	})

	t.Run("timeout returns deadline exceeded", func(t *testing.T) {
		opts, _, _ := codexSkillPeer(t, "hang")
		ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
		defer cancel()
		if _, err := ListCodexSkills(ctx, opts.ExecutablePath, opts); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("ListCodexSkills error = %v, want deadline exceeded", err)
		}
	})
}

func TestCodexTurnParamsSkillInputOrderAndValidation(t *testing.T) {
	skillPath := "/repo/.codex/skills/review/SKILL.md"
	image := ImageContent{Type: "image", Data: "YWJj", MimeType: "image/png"}
	params, err := codexTurnParams(codexTestThreadID, "inspect", ExecOptions{
		Source:                 "api",
		Cwd:                    "/repo",
		Model:                  "demo",
		Images:                 []ImageContent{image},
		CodexSkill:             &CodexSkill{Name: "review", Path: skillPath},
		CodexModelCapabilities: func(string) (CodexModelCapabilities, error) { return CodexModelCapabilities{SupportsImages: true}, nil },
	})
	if err != nil {
		t.Fatalf("codexTurnParams: %v", err)
	}
	wantInput := []map[string]any{
		{"type": "skill", "name": "review", "path": skillPath},
		{"type": "text", "text": "inspect"},
		{"type": "image", "url": "data:image/png;base64,YWJj"},
	}
	if !reflect.DeepEqual(params["input"], wantInput) {
		t.Fatalf("input = %#v, want %#v", params["input"], wantInput)
	}

	plain, err := codexTurnParams(codexTestThreadID, "inspect", ExecOptions{
		Source:                 "api",
		Cwd:                    "/repo",
		Model:                  "demo",
		Images:                 []ImageContent{image},
		CodexModelCapabilities: func(string) (CodexModelCapabilities, error) { return CodexModelCapabilities{SupportsImages: true}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := plain["input"].([]map[string]any); len(got) != 2 || got[0]["type"] != "text" || got[1]["type"] != "image" {
		t.Fatalf("plain input = %#v, want text then image", got)
	}

	for _, tc := range []struct {
		name string
		opts ExecOptions
	}{
		{"empty name", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "", Path: skillPath}}},
		{"slash name", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "review/child", Path: skillPath}}},
		{"dollar name", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "$review", Path: skillPath}}},
		{"control name", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "re\nview", Path: skillPath}}},
		{"space around name", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: " review", Path: skillPath}}},
		{"relative path", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "review", Path: "network/SKILL.md"}}},
		{"unclean path", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "review", Path: "/repo/a/../b/SKILL.md"}}},
		{"wrong basename", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "review", Path: "/repo/skills/review/README.md"}}},
		{"control path", ExecOptions{Source: "api", Cwd: "/repo", CodexSkill: &CodexSkill{Name: "review", Path: "/repo/network\nx/SKILL.md"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if params, err := codexTurnParams(codexTestThreadID, "inspect", tc.opts); err == nil {
				t.Fatalf("codexTurnParams = %#v, want error", params)
			} else if !errors.Is(err, errCodexSkillInvalid) {
				t.Fatalf("error = %v, want invalid skill marker", err)
			} else if result := codexFailure(Result{}, err); result.FailureReason != "agent_error" {
				t.Fatalf("FailureReason = %q, want agent_error for %v", result.FailureReason, err)
			} else if strings.Contains(strings.ToLower(err.Error()), "network") {
				t.Fatalf("error leaked input keyword into generic classification: %q", err)
			}
		})
	}
}

func codexSkillCatalogJSON(cwd, name, path string, enabled bool) string {
	return fmt.Sprintf(`{"data":[{"cwd":%q,"skills":[{"name":%q,"description":"Review","path":%q,"scope":"repo","enabled":%t}]}]}`,
		cwd, name, path, enabled)
}

func TestVerifyCodexSkillRechecksSameRPC(t *testing.T) {
	const cwd = "/repo/project"
	const path = "/repo/project/.codex/skills/review/SKILL.md"
	const otherPath = "/repo/project/.codex/skills/other/SKILL.md"
	tests := []struct {
		name    string
		result  string
		wantErr bool
	}{
		{"enabled match", codexSkillCatalogJSON(cwd, "review", path, true), false},
		{"disabled match", codexSkillCatalogJSON(cwd, "review", path, false), true},
		{"missing skill", codexSkillCatalogJSON(cwd, "other", otherPath, true), true},
		{"name mismatch", codexSkillCatalogJSON(cwd, "other", path, true), true},
		{"path mismatch", codexSkillCatalogJSON(cwd, "review", otherPath, true), true},
		{"other cwd", codexSkillCatalogJSON("/repo/other", "review", path, true), true},
		{"malformed catalog", `{"data":[]}`, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rpc, server := newCodexRPCPipe(t)
			done := make(chan error, 1)
			go func() {
				done <- verifyCodexSkill(t.Context(), rpc, cwd, &CodexSkill{Name: "review", Path: path})
			}()
			req := server.request()
			if req["method"] != "skills/list" {
				t.Fatalf("method = %v, want skills/list", req["method"])
			}
			params, _ := req["params"].(map[string]any)
			cwds, _ := params["cwds"].([]any)
			if len(cwds) != 1 || cwds[0] != cwd || params["forceReload"] != true {
				t.Fatalf("skills/list params = %#v, want cwd %q and forceReload=true", params, cwd)
			}
			server.reply(req["id"], tc.result)
			err := <-done
			if tc.wantErr {
				if err == nil || !errors.Is(err, errCodexSkillInvalid) {
					t.Fatalf("verify error = %v, want invalid skill marker", err)
				}
				if result := codexFailure(Result{}, err); result.FailureReason != "agent_error" {
					t.Fatalf("FailureReason = %q, want agent_error", result.FailureReason)
				}
				return
			}
			if err != nil {
				t.Fatalf("verifyCodexSkill: %v", err)
			}
		})
	}
}

type skillThreadReports struct {
	mu     sync.Mutex
	states []string
}

func (r *skillThreadReports) callback(_ context.Context, _, state string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states = append(r.states, state)
	return nil
}

func (r *skillThreadReports) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.states...)
}

func TestCodexExecuteSkillRechecksBeforeTurnStart(t *testing.T) {
	t.Run("temporary turn sends skill, text and image in order", func(t *testing.T) {
		opts, cwd, eventsPath := codexSkillPeer(t, "ok")
		opts.CodexSkill = &CodexSkill{Name: "review", Path: codexSkillPath(cwd)}
		opts.Images = []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}}
		opts.CodexModelCapabilities = func(model string) (CodexModelCapabilities, error) {
			if model != "demo" {
				t.Fatalf("capability lookup model = %q", model)
			}
			return CodexModelCapabilities{SupportsImages: true}, nil
		}
		session := codexTestSession(t, t.Context(), opts)
		result := codexTestResult(t, session, StatusCompleted)
		if result.FailureReason != "" {
			t.Fatalf("FailureReason = %q", result.FailureReason)
		}
		events := readSkillEvents(t, eventsPath)
		threadIndex, _ := findSkillEventLine(t, events, "rpc thread/start ")
		listIndex, listParams := findSkillEventLine(t, events, "rpc skills/list ")
		turnIndex, turnParams := findSkillEventLine(t, events, "rpc turn/start ")
		if threadIndex >= listIndex || listIndex >= turnIndex {
			t.Fatalf("RPC order = thread=%d list=%d turn=%d: %v", threadIndex, listIndex, turnIndex, events)
		}
		if !strings.Contains(listParams, `"forceReload":true`) || !strings.Contains(listParams, fmt.Sprintf("%q", cwd)) {
			t.Fatalf("skills/list params = %s", listParams)
		}
		var start struct {
			Input []map[string]any `json:"input"`
		}
		if err := json.Unmarshal([]byte(turnParams), &start); err != nil {
			t.Fatalf("decode turn/start params: %v", err)
		}
		wantInput := []map[string]any{
			{"type": "skill", "name": "review", "path": codexSkillPath(cwd)},
			{"type": "text", "text": "start"},
			{"type": "image", "url": "data:image/png;base64,YWJj"},
		}
		if !reflect.DeepEqual(start.Input, wantInput) {
			t.Fatalf("turn input = %#v, want %#v", start.Input, wantInput)
		}
	})

	t.Run("persistent turn rechecks and checkpoints normally", func(t *testing.T) {
		opts, cwd, eventsPath := codexSkillPeer(t, "ok")
		opts.CodexPersistent = true
		opts.CodexSkill = &CodexSkill{Name: "review", Path: codexSkillPath(cwd)}
		reports := &skillThreadReports{}
		opts.OnCodexThread = reports.callback
		session := codexTestSession(t, t.Context(), opts)
		codexTestResult(t, session, StatusCompleted)
		if got := strings.Join(reports.snapshot(), ","); got != "candidate,submitted,confirmed" {
			t.Fatalf("reports = %q, want candidate,submitted,confirmed", got)
		}
		events := readSkillEvents(t, eventsPath)
		listIndex, _ := findSkillEventLine(t, events, "rpc skills/list ")
		turnIndex, _ := findSkillEventLine(t, events, "rpc turn/start ")
		if listIndex >= turnIndex {
			t.Fatalf("persistent turn did not recheck before turn/start: %v", events)
		}
	})

	for _, scenario := range []string{"disabled", "missing", "mismatch-name", "mismatch-path"} {
		t.Run("stale "+scenario+" blocks turn start", func(t *testing.T) {
			opts, cwd, eventsPath := codexSkillPeer(t, scenario)
			opts.CodexSkill = &CodexSkill{Name: "review", Path: codexSkillPath(cwd)}
			session := codexTestSession(t, t.Context(), opts)
			result := codexTestResult(t, session, StatusFailed)
			if result.FailureReason != "agent_error" {
				t.Fatalf("FailureReason = %q, want agent_error (error %q)", result.FailureReason, result.Error)
			}
			events := readSkillEvents(t, eventsPath)
			if _, hasTurn := findOptionalSkillEvent(events, "rpc turn/start "); hasTurn {
				t.Fatalf("stale skill reached turn/start: %v", events)
			}
			if _, hasList := findOptionalSkillEvent(events, "rpc skills/list "); !hasList {
				t.Fatalf("stale skill was not rechecked: %v", events)
			}
		})
	}

	t.Run("persistent stale skill does not report submitted", func(t *testing.T) {
		opts, cwd, eventsPath := codexSkillPeer(t, "missing")
		opts.CodexPersistent = true
		opts.CodexSkill = &CodexSkill{Name: "review", Path: codexSkillPath(cwd)}
		reports := &skillThreadReports{}
		opts.OnCodexThread = reports.callback
		session := codexTestSession(t, t.Context(), opts)
		result := codexTestResult(t, session, StatusFailed)
		if result.FailureReason != "agent_error" {
			t.Fatalf("FailureReason = %q, want agent_error", result.FailureReason)
		}
		if got := strings.Join(reports.snapshot(), ","); got != "candidate" {
			t.Fatalf("reports = %q, want only candidate", got)
		}
		events := readSkillEvents(t, eventsPath)
		if _, hasTurn := findOptionalSkillEvent(events, "rpc turn/start "); hasTurn {
			t.Fatalf("persistent stale skill reached turn/start: %v", events)
		}
	})
}

func TestCodexInvalidSkillPreflightDoesNotSpawn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher")
	}
	root := t.TempDir()
	logPath := filepath.Join(root, "spawn.log")
	launcher := filepath.Join(root, "codex")
	script := `#!/bin/sh
printf 'spawned\n' >> "$P6_SKILL_PREFLIGHT_LOG"
exit 99
`
	if err := os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("P6_SKILL_PREFLIGHT_LOG", logPath)
	for _, tc := range []struct {
		name  string
		skill *CodexSkill
	}{
		{"invalid name", &CodexSkill{Name: "network/review", Path: "/repo/.codex/skills/review/SKILL.md"}},
		{"relative path", &CodexSkill{Name: "review", Path: "network/SKILL.md"}},
		{"unclean path", &CodexSkill{Name: "review", Path: "/repo/network/../skills/SKILL.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			session, err := NewCodexBackend().Execute(t.Context(), "inspect", ExecOptions{
				ExecutablePath: launcher,
				Source:         "api",
				Cwd:            root,
				Model:          "demo",
				CodexSkill:     tc.skill,
			})
			if session != nil || err == nil {
				t.Fatalf("Execute = %v, %v; want preflight error", session, err)
			}
			if !errors.Is(err, errCodexSkillInvalid) {
				t.Fatalf("error = %v, want invalid skill marker", err)
			}
			if strings.Contains(strings.ToLower(err.Error()), "network") {
				t.Fatalf("invalid skill error = %q leaks keyword into generic classification", err)
			}
			if got := codexFailure(Result{}, err).FailureReason; got != "agent_error" {
				t.Fatalf("FailureReason = %q, want agent_error", got)
			}
		})
	}
	if _, err := os.Stat(logPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid skill spawned app-server: stat error = %v", err)
	}
}
