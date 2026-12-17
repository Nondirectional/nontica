package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

const codexSkillIntegrationSentinel = "NONTICA_P6_SKILL_SENTINEL_9A7C"

func collectCodexSkillIntegrationResult(t *testing.T, session *Session) Result {
	t.Helper()
	deadline := time.After(60 * time.Second)
	for {
		select {
		case _, ok := <-session.Messages:
			if !ok {
				select {
				case result, open := <-session.Result:
					if !open {
						t.Fatal("session result closed without a value")
					}
					return result
				case <-deadline:
					t.Fatal("timed out waiting for session result after messages closed")
				}
			}
		case result, open := <-session.Result:
			if !open {
				t.Fatal("session result closed without a value")
			}
			return result
		case <-deadline:
			t.Fatal("timed out waiting for session completion")
		}
	}
}

// TestCodexSkillLocalIntegration drives the installed Codex CLI with a
// loopback-only Responses fixture and an isolated HOME/CODEX_HOME. It proves
// skills/list discovery, skill delivery in turn/start, no management/provider
// credentials, and fail-closed behavior for a stale skill path containing a
// misleading "network" keyword.
func TestCodexSkillLocalIntegration(t *testing.T) {
	if os.Getenv("NONTICA_CODEX_INTEGRATION") != "1" || runtime.GOOS == "windows" {
		t.Skip("requires opt-in and the local Codex CLI")
	}
	cli, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}

	var mu sync.Mutex
	var bodies []string
	var authSeen bool
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(raw))
		if r.Header.Get("Authorization") != "" {
			authSeen = true
		}
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event, data string) {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q,%s}\n\n", event, event, data)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
		}
		send("response.created", `"response":{"id":"resp_skill_local","object":"response","status":"in_progress"}`)
		send("response.output_item.added", `"output_index":0,"item":{"type":"message","id":"msg_skill_local","role":"assistant","content":[],"status":"in_progress"}`)
		send("response.output_text.delta", `"output_index":0,"content_index":0,"item_id":"msg_skill_local","delta":"P6_SKILL_OK"`)
		item := `{"type":"message","id":"msg_skill_local","role":"assistant","status":"completed","content":[{"type":"output_text","text":"P6_SKILL_OK","annotations":[]}]}`
		send("response.output_item.done", `"output_index":0,"item":`+item)
		send("response.completed", `"response":{"id":"resp_skill_local","object":"response","status":"completed","output":[`+item+`],"usage":{"input_tokens":12,"output_tokens":2,"total_tokens":14}}`)
	}))
	defer mock.Close()

	snapshotBodies := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), bodies...)
	}
	authObserved := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return authSeen
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	codexHome := filepath.Join(root, "codex-home")
	if err = os.Mkdir(codexHome, 0o700); err != nil {
		t.Fatal(err)
	}
	skillName := "nontica-p6-review"
	skillFile := filepath.Join(root, ".codex", "skills", skillName, "SKILL.md")
	if err = os.MkdirAll(filepath.Dir(skillFile), 0o700); err != nil {
		t.Fatal(err)
	}
	skillBody := fmt.Sprintf("---\nname: %s\ndescription: Nontica P6 integration fixture\n---\n\n# Review fixture\n\n%s\n",
		skillName, codexSkillIntegrationSentinel)
	if err = os.WriteFile(skillFile, []byte(skillBody), 0o600); err != nil {
		t.Fatal(err)
	}

	config := fmt.Sprintf(`model = "gpt-5.4"
model_provider = "localmock"
[model_providers.localmock]
name = "Local Mock"
wire_api = "responses"
base_url = "%s/v1"
requires_openai_auth = false
[projects.%q]
trust_level = "trusted"
`, mock.URL, root)
	if err = os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_CODEX_CLI", cli)
	t.Setenv("TEST_CODEX_ROOT", root)
	launcher := filepath.Join(root, "local-codex")
	script := `#!/bin/sh
exec /usr/bin/env -i PATH="$PATH" HOME="$TEST_CODEX_ROOT" CODEX_HOME="$TEST_CODEX_ROOT/codex-home" HTTPS_PROXY=http://127.0.0.1:1 HTTP_PROXY=http://127.0.0.1:1 NO_PROXY=localhost,127.0.0.1 "$TEST_CODEX_CLI" "$@"
`
	if err = os.WriteFile(launcher, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()

	commands, err := ListCodexSkills(ctx, launcher, ExecOptions{Cwd: root})
	if err != nil {
		t.Fatalf("ListCodexSkills: %v", err)
	}
	var selected *CommandInfo
	for i := range commands {
		if commands[i].Name == skillName && commands[i].Path == skillFile {
			selected = &commands[i]
			break
		}
	}
	if selected == nil {
		t.Fatalf("skills/list did not return %q at %q: %+v", skillName, skillFile, commands)
	}
	if selected.Source != "skill" || selected.Origin != "codex" || selected.Scope != "repo" ||
		!filepath.IsAbs(selected.Path) || filepath.Base(selected.Path) != "SKILL.md" ||
		strings.HasPrefix(selected.Name, "$") || strings.HasPrefix(selected.Name, "/") {
		t.Fatalf("selected skill = %+v", selected)
	}

	baseOpts := ExecOptions{
		ExecutablePath: launcher,
		Source:         "api",
		Cwd:            root,
		Model:          "gpt-5.4",
		CodexSkill:     &CodexSkill{Name: selected.Name, Path: selected.Path},
		Timeout:        30 * time.Second,
	}
	session, err := NewCodexBackend().Execute(ctx, "Use the selected skill to inspect the workspace.", baseOpts)
	if err != nil {
		t.Fatalf("Execute with valid skill: %v", err)
	}
	result := collectCodexSkillIntegrationResult(t, session)
	if result.Status != StatusCompleted || result.FailureReason != "" {
		t.Fatalf("valid skill result = %+v", result)
	}
	if authObserved() {
		t.Fatal("loopback provider request carried Authorization credentials")
	}
	requestBodies := snapshotBodies()
	if len(requestBodies) == 0 {
		t.Fatal("loopback provider received no Responses request")
	}
	if !strings.Contains(strings.Join(requestBodies, "\n"), codexSkillIntegrationSentinel) {
		t.Fatalf("Responses request did not contain the selected SKILL.md body")
	}

	beforeStale := len(requestBodies)
	staleOpts := baseOpts
	staleOpts.CodexSkill = &CodexSkill{
		Name: selected.Name,
		Path: filepath.Join(root, "missing-network", "SKILL.md"),
	}
	staleSession, err := NewCodexBackend().Execute(ctx, "This turn must not fall back to plain text.", staleOpts)
	if err != nil {
		t.Fatalf("Execute with stale skill returned a pre-session error: %v", err)
	}
	staleResult := collectCodexSkillIntegrationResult(t, staleSession)
	if staleResult.Status != StatusFailed || staleResult.FailureReason != "agent_error" {
		t.Fatalf("stale skill result = %+v, want failed agent_error", staleResult)
	}
	if strings.Contains(strings.ToLower(staleResult.Error), "network") {
		t.Fatalf("stale skill error leaked keyword into classification: %q", staleResult.Error)
	}
	if afterStale := snapshotBodies(); len(afterStale) != beforeStale {
		t.Fatalf("stale skill reached model Responses endpoint: before=%d after=%d", beforeStale, len(afterStale))
	}
}
