package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Run a copy of the test binary as a deterministic stdio peer. No installed
// Codex, account, shell commands from a model, or external network required.
func codexPeer(t *testing.T, scenario string) ExecOptions {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Unix launcher")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "codex")
	script := fmt.Sprintf("#!/bin/sh\nexport GORACE=atexit_sleep_ms=0 P2_TEST_SCENARIO=%s\nexec \"$P2_TEST_BIN\" -test.run '^TestCodexPeerProcess$'\n", scenario)
	if err = os.WriteFile(path, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("P2_TEST_BIN", exe)
	return ExecOptions{ExecutablePath: path, Source: "api", Cwd: dir, Model: "demo", Timeout: 10 * time.Second}
}

func TestCodexPeerProcess(t *testing.T) {
	scenario := os.Getenv("P2_TEST_SCENARIO")
	if scenario == "" {
		return
	}
	defer os.Exit(0)
	emit := func(v any) {
		if err := json.NewEncoder(os.Stdout).Encode(v); err != nil {
			os.Exit(2)
		}
	}
	end := func(status string) {
		emit(map[string]any{"method": "turn/completed", "params": map[string]any{"threadId": "thread", "turn": map[string]any{"id": "turn", "status": status}}})
	}
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		var req struct {
			ID     any
			Method string
			Params json.RawMessage
		}
		if json.Unmarshal(scanner.Bytes(), &req) != nil {
			os.Exit(3)
		}
		var params struct {
			ThreadID, TurnID, ExpectedTurnID, ClientUserMessageID string
			ApprovalPolicy, Sandbox, Model, Effort                string
			SandboxPolicy                                         struct {
				Type          string
				NetworkAccess *bool
			}
			Cwd string
		}
		if len(req.Params) != 0 && json.Unmarshal(req.Params, &params) != nil {
			os.Exit(3)
		}
		reply := func(result any) { emit(map[string]any{"id": req.ID, "result": result}) }
		switch req.Method {
		case "initialize":
			reply(map[string]string{"userAgent": "test"})
		case "initialized":
		case "config/read":
			reply(map[string]any{"config": safeCodexTestConfig()})
		case "thread/resume":
			if scenario != "auto" || params.ThreadID != "thread" || params.ApprovalPolicy != "never" || params.Sandbox != "workspace-write" {
				os.Exit(7)
			}
			reply(map[string]any{"thread": map[string]string{"id": "thread"}, "cwd": params.Cwd, "approvalPolicy": "never", "sandbox": map[string]any{"type": "workspaceWrite", "networkAccess": false, "writableRoots": []string{}, "excludeTmpdirEnvVar": true, "excludeSlashTmp": true}, "model": "demo"})
		case "thread/start":
			if params.ApprovalPolicy != "never" || (params.Sandbox != "danger-full-access" && params.Sandbox != "workspace-write") {
				os.Exit(8)
			}
			if params.Sandbox == "workspace-write" {
				sandbox := map[string]any{"type": "workspaceWrite", "networkAccess": false, "writableRoots": []string{}, "excludeTmpdirEnvVar": true, "excludeSlashTmp": true}
				switch scenario {
				case "missing_roots":
					delete(sandbox, "writableRoots")
				case "null_roots":
					sandbox["writableRoots"] = nil
				}
				reply(map[string]any{"thread": map[string]string{"id": "thread"}, "cwd": params.Cwd, "approvalPolicy": "never", "sandbox": sandbox, "model": "demo"})
				continue
			}
			reply(map[string]any{"thread": map[string]string{"id": "thread"}, "cwd": params.Cwd, "approvalPolicy": "never", "sandbox": map[string]string{"type": "dangerFullAccess"}, "model": "demo"})
		case "turn/start":
			if params.ThreadID != "thread" || params.Model != "demo" || params.ApprovalPolicy != "never" {
				os.Exit(9)
			}
			policy := params.SandboxPolicy
			if scenario == "auto" || scenario == "guard" {
				if policy.Type != "workspaceWrite" || policy.NetworkAccess == nil || *policy.NetworkAccess {
					os.Exit(10)
				}
			} else if policy.Type != "dangerFullAccess" {
				os.Exit(11)
			}
			reply(map[string]any{"turn": map[string]string{"id": "turn", "status": "inProgress"}})
			switch scenario {
			case "noise":
				go func() {
					for {
						time.Sleep(10 * time.Millisecond)
						fmt.Println(`{"method":"item/agentMessage/delta","params":{"threadId":"other","turnId":"turn","itemId":"a","delta":"unused"}}`)
						fmt.Println(`{"method":"unknown/notification"}`)
					}
				}()
			case "eof":
				return
			case "complete", "auto", "guard":
				end("completed")
			case "error":
				end("failed")
			}
		case "turn/steer":
			if params.ThreadID != "thread" || params.ExpectedTurnID != "turn" || params.ClientUserMessageID == "" {
				os.Exit(4)
			}
			reply(map[string]string{"turnId": "turn"})
			turn := "turn"
			if scenario == "unconsumed" {
				turn = "other"
			}
			fmt.Printf(`{"method":"item/completed","params":{"threadId":"thread","turnId":%q,"item":{"type":"userMessage","id":"in","clientId":%q,"content":[{"type":"text","text":"next"}]}}}`+"\n", turn, params.ClientUserMessageID)
			fmt.Println(`{"method":"item/agentMessage/delta","params":{"threadId":"thread","turnId":"turn","itemId":"a","delta":"好"}}`)
			fmt.Println(`{"method":"item/completed","params":{"threadId":"thread","turnId":"turn","item":{"type":"agentMessage","id":"a","text":"好的"}}}`)
			end("completed")
		case "turn/interrupt":
			if params.ThreadID != "thread" || params.TurnID != "turn" {
				os.Exit(5)
			}
			reply(map[string]any{})
			if scenario == "ignore" {
				continue
			}
			if scenario == "win" {
				end("completed")
			} else {
				end("interrupted")
			}
		default:
			os.Exit(6)
		}
	}
}

func codexTestSession(t *testing.T, ctx context.Context, opts ExecOptions) *Session {
	t.Helper()
	session, err := NewCodexBackend().Execute(ctx, "start", opts)
	if err != nil {
		t.Fatal(err)
	}
	if session.Pid <= 0 {
		t.Fatalf("missing app-server pid")
	}
	return session
}

func codexTestResult(t *testing.T, s *Session, want Status) Result {
	t.Helper()
	select {
	case result, ok := <-s.Result:
		if !ok || result.Status != want || !s.TerminalObserved() || s.SupplementReady() {
			t.Fatalf("want %s, got %+v", want, result)
		}
		if _, open := <-s.Result; open {
			t.Fatal("duplicate result")
		}
		return result
	case <-time.After(9 * time.Second):
		t.Fatal("no terminal result after cleanup")
	}
	return Result{}
}

func TestCodexParallelTurnsSteerAndInterrupt(t *testing.T) {
	first, second := codexPeer(t, "wait"), codexPeer(t, "wait")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a := codexTestSession(t, ctx, first)
	b := codexTestSession(t, t.Context(), second)
	if a.Pid == b.Pid {
		t.Fatal("shared process")
	}
	cancel()
	codexTestResult(t, a, StatusAborted)
	if err := b.Supplement(t.Context(), "next"); err != nil {
		t.Fatal(err)
	}
	result := codexTestResult(t, b, StatusCompleted)
	var text, user strings.Builder
	for m := range b.Messages {
		if m.Type == MessageText {
			text.WriteString(m.Content)
		}
		if m.Type == MessageUser {
			user.WriteString(m.Content)
		}
	}
	if result.Output != "好的" || text.String() != result.Output || user.String() != "next" {
		t.Fatalf("text=%q user=%q result=%+v", text.String(), user.String(), result)
	}
	if err := b.Supplement(t.Context(), "late"); err == nil {
		t.Fatal("steered a completed turn")
	}
}

func TestCodexAcceptedSteerIsNotConsumption(t *testing.T) {
	s := codexTestSession(t, t.Context(), codexPeer(t, "unconsumed"))
	if err := s.Supplement(t.Context(), "next"); err == nil {
		t.Fatal("accepted unrelated userMessage")
	}
	codexTestResult(t, s, StatusCompleted)
}

func TestCodexTerminalAndCancellation(t *testing.T) {
	for _, tc := range []struct {
		name string
		want Status
	}{
		{"complete", StatusCompleted}, {"error", StatusFailed}, {"eof", StatusFailed}, {"win", StatusCompleted}, {"timeout", StatusTimeout}, {"ignore", StatusAborted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := codexPeer(t, tc.name)
			if tc.name == "timeout" {
				opts.IdleWatchdogTimeout = 50 * time.Millisecond
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s := codexTestSession(t, ctx, opts)
			start := time.Now()
			if tc.name == "win" || tc.name == "ignore" {
				cancel()
			}
			codexTestResult(t, s, tc.want)
			if tc.name == "ignore" && time.Since(start) < codexInterruptGrace {
				t.Fatal("interrupt acceptance treated as terminal")
			}
		})
	}
}

func TestCodexResumeFromManualResetsPolicy(t *testing.T) {
	opts := codexPeer(t, "auto")
	opts.Source, opts.CodexThreadID, opts.ThinkingLevel = "auto", "thread", "high"
	codexTestResult(t, codexTestSession(t, t.Context(), opts), StatusCompleted)
	opts.Source = "unknown"
	if _, err := NewCodexBackend().Execute(t.Context(), "test", opts); err == nil || !strings.Contains(err.Error(), "source") {
		t.Fatalf("unknown task origin accepted: %v", err)
	}
}

func TestCodexUnsupportedThinkingStopsBeforeTurnStart(t *testing.T) {
	opts := codexPeer(t, "complete")
	opts.ThinkingLevel = "high"
	var lookedUp string
	opts.CodexModelCapabilities = func(model string) (CodexModelCapabilities, error) {
		lookedUp = model
		return CodexModelCapabilities{ThinkingLevelsKnown: true}, nil
	}

	result := codexTestResult(t, codexTestSession(t, t.Context(), opts), StatusFailed)
	if lookedUp != "demo" {
		t.Fatalf("thinking capability looked up for model %q, want actual thread model", lookedUp)
	}
	if result.FailureReason != "agent_error" {
		t.Fatalf("FailureReason = %q, want non-retryable agent_error", result.FailureReason)
	}
	if !strings.Contains(result.Error, `codex model "demo" does not support thinking level "high"`) {
		t.Fatalf("error = %q, want unsupported model/effort diagnostic", result.Error)
	}
}

func TestCodexLocalCapabilityErrorsStayAgentError(t *testing.T) {
	const model = "network-demo/401"
	image := ImageContent{Type: "image", Data: "YWJj", MimeType: "image/png"}
	for _, tc := range []struct {
		name string
		opts ExecOptions
	}{
		{
			name: "unsupported thinking level",
			opts: ExecOptions{
				ThinkingLevel: "high",
				CodexModelCapabilities: func(string) (CodexModelCapabilities, error) {
					return CodexModelCapabilities{ThinkingLevels: []string{"low"}, ThinkingLevelsKnown: true}, nil
				},
			},
		},
		{
			name: "unsupported image",
			opts: ExecOptions{
				Images: []ImageContent{image},
				CodexModelCapabilities: func(string) (CodexModelCapabilities, error) {
					return CodexModelCapabilities{}, nil
				},
			},
		},
		{
			name: "unknown thinking level",
			opts: ExecOptions{ThinkingLevel: "ultra"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := tc.opts
			opts.Source = "api"
			opts.Cwd = "/tmp/work"
			opts.Model = model
			_, err := codexTurnParams(codexTestThreadID, "hello", opts)
			if err == nil {
				t.Fatal("local unsupported capability accepted")
			}
			if !errors.Is(err, errCodexCapabilityUnsupported) {
				t.Fatalf("error = %v, want capability-unsupported marker", err)
			}
			result := codexFailure(Result{}, err)
			if result.Status != StatusFailed || result.FailureReason != "agent_error" {
				t.Fatalf("result = %+v, want failed agent_error for %q", result, err)
			}
		})
	}
}

func TestCodexUnsupportedImageStaysAgentError(t *testing.T) {
	opts := codexPeer(t, "complete")
	opts.Images = []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}}
	var lookedUp string
	opts.CodexModelCapabilities = func(model string) (CodexModelCapabilities, error) {
		lookedUp = model
		return CodexModelCapabilities{}, nil
	}

	result := codexTestResult(t, codexTestSession(t, t.Context(), opts), StatusFailed)
	if lookedUp != "demo" {
		t.Fatalf("image capability looked up for model %q, want actual thread model", lookedUp)
	}
	if result.FailureReason != "agent_error" {
		t.Fatalf("FailureReason = %q, want non-retryable agent_error", result.FailureReason)
	}
	if !strings.Contains(result.Error, "does not support images") {
		t.Fatalf("error = %q, want unsupported image diagnostic", result.Error)
	}
}

func TestCodexCatalogInvalidationStopsBeforeTurnStart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		level  string
		images []ImageContent
	}{
		{name: "default text"},
		{name: "explicit thinking", level: "high"},
		{name: "images", images: []ImageContent{{Type: "image", Data: "YWJj", MimeType: "image/png"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opts := codexPeer(t, "complete")
			opts.ThinkingLevel = tc.level
			opts.Images = tc.images
			lookups := 0
			opts.CodexModelCapabilities = func(string) (CodexModelCapabilities, error) {
				lookups++
				return CodexModelCapabilities{}, ErrCodexCatalogChanged
			}

			result := codexTestResult(t, codexTestSession(t, t.Context(), opts), StatusFailed)
			if lookups != 1 {
				t.Fatalf("catalog lookups = %d, want 1", lookups)
			}
			if result.FailureReason != "runtime_recovery" {
				t.Fatalf("FailureReason = %q, want runtime_recovery", result.FailureReason)
			}
			if !strings.Contains(result.Error, ErrCodexCatalogChanged.Error()) {
				t.Fatalf("error = %q, want catalog invalidation diagnostic", result.Error)
			}
		})
	}
}

func TestCodexUnrelatedActivityDoesNotPostponeTimeout(t *testing.T) {
	opts := codexPeer(t, "noise")
	opts.IdleWatchdogTimeout = 100 * time.Millisecond
	opts.Timeout = 0
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	codexTestResult(t, codexTestSession(t, ctx, opts), StatusTimeout)
	if ctx.Err() != nil {
		t.Fatal("unrelated events defeated the idle watchdog")
	}
}
