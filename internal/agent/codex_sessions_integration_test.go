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
	"sync/atomic"
	"testing"
	"time"
)

type codexIntegrationReports struct {
	mu     sync.Mutex
	states []string
	ids    []string
}

func (r *codexIntegrationReports) callback(_ context.Context, threadID, state string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.states = append(r.states, state)
	r.ids = append(r.ids, threadID)
	return nil
}

func (r *codexIntegrationReports) snapshot() ([]string, []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.states...), append([]string(nil), r.ids...)
}

func collectCodexIntegrationSession(t *testing.T, session *Session) (Result, string) {
	t.Helper()
	deadline := time.After(30 * time.Second)
	var text strings.Builder
	for {
		select {
		case message, ok := <-session.Messages:
			if !ok {
				select {
				case result, ok := <-session.Result:
					if !ok {
						t.Fatal("session result closed without a value")
					}
					return result, text.String()
				case <-deadline:
					t.Fatal("timed out waiting for session result")
				}
			}
			if message.Type == MessageText {
				text.WriteString(message.Content)
			}
		case <-deadline:
			t.Fatal("timed out waiting for session messages")
		}
	}
}

func findCodexSessionsDir(t *testing.T, codexHome string) string {
	t.Helper()
	var found string
	err := filepath.WalkDir(codexHome, func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if entry.IsDir() && entry.Name() == "sessions" {
			found = path
			return filepath.SkipDir
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if found == "" {
		t.Fatalf("no sessions directory under %s", codexHome)
	}
	return found
}

// TestCodexPersistentLocalIntegration drives the installed Codex CLI through
// two separate app-server processes against a loopback-only Responses mock,
// then moves the isolated rollout files away and asserts a proven loss maps to
// session_unrecoverable instead of agent_error.
//
// Run with NONTICA_CODEX_INTEGRATION=1. The child runs under env -i with its
// own HOME/CODEX_HOME and no inherited credentials.
func TestCodexPersistentLocalIntegration(t *testing.T) {
	if os.Getenv("NONTICA_CODEX_INTEGRATION") != "1" || runtime.GOOS == "windows" {
		t.Skip("requires opt-in and the local Codex CLI")
	}
	cli, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	var requestCount atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected provider credentials")
		}
		_, _ = io.Copy(io.Discard, r.Body)
		turn := requestCount.Add(1)
		output := fmt.Sprintf("P3_TURN_%d", turn)
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event, data string) {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q,%s}\n\n", event, event, data)
			w.(http.Flusher).Flush()
		}
		send("response.created", `"response":{"id":"resp_local","object":"response","status":"in_progress"}`)
		send("response.output_item.added", `"output_index":0,"item":{"type":"message","id":"msg_local","role":"assistant","content":[],"status":"in_progress"}`)
		send("response.output_text.delta", fmt.Sprintf(`"output_index":0,"content_index":0,"item_id":"msg_local","delta":%q`, output))
		item := fmt.Sprintf(`{"type":"message","id":"msg_local","role":"assistant","status":"completed","content":[{"type":"output_text","text":%q,"annotations":[]}]}`, output)
		send("response.output_item.done", `"output_index":0,"item":`+item)
		send("response.completed", `"response":{"id":"resp_local","object":"response","status":"completed","output":[`+item+`],"usage":{"input_tokens":12,"output_tokens":2,"total_tokens":14}}`)
	}))
	defer mock.Close()

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	codexHome := filepath.Join(root, "codex-home")
	if err = os.Mkdir(codexHome, 0700); err != nil {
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
	if err = os.WriteFile(filepath.Join(codexHome, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_CODEX_CLI", cli)
	t.Setenv("TEST_CODEX_ROOT", root)
	launcher := filepath.Join(root, "local-codex")
	if err = os.WriteFile(launcher, []byte(`#!/bin/sh
exec /usr/bin/env -i PATH="$PATH" HOME="$TEST_CODEX_ROOT" CODEX_HOME="$TEST_CODEX_ROOT/codex-home" HTTPS_PROXY=http://127.0.0.1:1 HTTP_PROXY=http://127.0.0.1:1 NO_PROXY=localhost,127.0.0.1 "$TEST_CODEX_CLI" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	baseOpts := ExecOptions{
		ExecutablePath:  launcher,
		Cwd:             root,
		Source:          "api",
		Model:           "gpt-5.4",
		CodexPersistent: true,
		Timeout:         30 * time.Second,
	}

	// Process 1: a fresh persistent thread reports candidate, submitted and
	// confirmed and completes its first turn.
	firstReports := &codexIntegrationReports{}
	firstOpts := baseOpts
	firstOpts.CodexThreadState = "fresh"
	firstOpts.OnCodexThread = firstReports.callback
	firstSession, err := NewCodexBackend().Execute(ctx, "first", firstOpts)
	if err != nil {
		t.Fatalf("first Execute: %v", err)
	}
	firstResult, firstText := collectCodexIntegrationSession(t, firstSession)
	if firstResult.Status != StatusCompleted || !strings.Contains(firstText, "P3_TURN_1") {
		t.Fatalf("first result=%+v text=%q", firstResult, firstText)
	}
	firstStates, firstIDs := firstReports.snapshot()
	if strings.Join(firstStates, ",") != "candidate,submitted,confirmed" {
		t.Fatalf("first reports = %v, want candidate,submitted,confirmed", firstStates)
	}
	if len(firstIDs) == 0 || firstIDs[0] == "" {
		t.Fatalf("first reports missing thread id: %v", firstIDs)
	}
	threadID := firstIDs[0]
	for _, id := range firstIDs {
		if id != threadID {
			t.Fatalf("first report ids = %v, want %q", firstIDs, threadID)
		}
	}

	// Process 2: a new app-server resumes the confirmed thread from disk.
	secondReports := &codexIntegrationReports{}
	secondOpts := baseOpts
	secondOpts.Source = "auto"
	secondOpts.CodexThreadID = threadID
	secondOpts.CodexThreadState = "confirmed"
	secondOpts.OnCodexThread = secondReports.callback
	secondSession, err := NewCodexBackend().Execute(ctx, "second", secondOpts)
	if err != nil {
		t.Fatalf("second Execute: %v", err)
	}
	secondResult, secondText := collectCodexIntegrationSession(t, secondSession)
	if secondResult.Status != StatusCompleted || !strings.Contains(secondText, "P3_TURN_2") {
		t.Fatalf("second result=%+v text=%q", secondResult, secondText)
	}
	secondStates, secondIDs := secondReports.snapshot()
	if strings.Join(secondStates, ",") != "confirmed,submitted,confirmed" {
		t.Fatalf("second reports = %v, want confirmed,submitted,confirmed", secondStates)
	}
	for _, id := range secondIDs {
		if id != threadID {
			t.Fatalf("second report ids = %v, want resumed %q", secondIDs, threadID)
		}
	}

	// Resume manually again. checkCodexThread must see full access after the
	// previous process confirmed the restricted unattended sandbox.
	thirdOpts := secondOpts
	thirdOpts.Source = "api"
	thirdReports := &codexIntegrationReports{}
	thirdOpts.OnCodexThread = thirdReports.callback
	thirdSession, err := NewCodexBackend().Execute(ctx, "third", thirdOpts)
	if err != nil {
		t.Fatal(err)
	}
	thirdResult, thirdText := collectCodexIntegrationSession(t, thirdSession)
	if thirdResult.Status != StatusCompleted || !strings.Contains(thirdText, "P3_TURN_3") || requestCount.Load() != 3 {
		t.Fatalf("manual resume after auto: %+v", thirdResult)
	}

	// An inherited MCP server must be refused before any turn is submitted.
	configPath := filepath.Join(codexHome, "config.toml")
	if err = os.WriteFile(configPath, []byte(config+`[mcp_servers.inherited]
command = "/usr/bin/true"
`), 0600); err != nil {
		t.Fatal(err)
	}
	denied, err := NewCodexBackend().Execute(ctx, "denied", secondOpts)
	if err != nil {
		t.Fatal(err)
	}
	refusal, _ := collectCodexIntegrationSession(t, denied)
	if refusal.FailureReason != "agent_error" || !strings.Contains(refusal.Error, "inherited MCP") || requestCount.Load() != 3 {
		t.Fatalf("unexpected inherited MCP result: %+v", refusal)
	}
	if err = os.WriteFile(configPath, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}

	// Move the isolated rollout files away. The next process must prove the
	// history is gone, report lost, and fail with session_unrecoverable.
	sessionsDir := findCodexSessionsDir(t, codexHome)
	if err = os.Rename(sessionsDir, sessionsDir+".moved"); err != nil {
		t.Fatal(err)
	}
	lostReports := &codexIntegrationReports{}
	lostOpts := baseOpts
	lostOpts.CodexThreadID = threadID
	lostOpts.CodexThreadState = "confirmed"
	lostOpts.OnCodexThread = lostReports.callback
	lostSession, err := NewCodexBackend().Execute(ctx, "lost", lostOpts)
	if err != nil {
		t.Fatalf("lost Execute returned a pre-session error: %v", err)
	}
	lostResult, _ := collectCodexIntegrationSession(t, lostSession)
	if lostResult.Status != StatusFailed || lostResult.FailureReason != SessionUnrecoverableReason {
		t.Fatalf("lost result = %+v, want failed with %q", lostResult, SessionUnrecoverableReason)
	}
	if !strings.Contains(lostResult.Error, "missing source rollout") && !strings.Contains(lostResult.Error, "no rollout found") {
		t.Fatalf("lost error = %q, want a missing-rollout diagnostic", lostResult.Error)
	}
	lostStates, lostIDs := lostReports.snapshot()
	if strings.Join(lostStates, ",") != "lost" || len(lostIDs) != 1 || lostIDs[0] != threadID {
		t.Fatalf("lost reports = %v ids = %v, want lost for %q", lostStates, lostIDs, threadID)
	}
}
