package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nontica/internal/protocol"
)

// writeFakePi writes an executable shell script and returns its path. Tests
// must never depend on a real pi binary.
func writeFakePi(t *testing.T, body string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fake pi is unix only")
	}
	path := filepath.Join(t.TempDir(), "fake-pi")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRPCModelProbeListsModelsSorted(t *testing.T) {
	// A noise frame comes first, as real pi emits extension/session frames
	// before answering the command. Models arrive unsorted.
	script := writeFakePi(t, strings.Join([]string{
		`echo '{"type":"extension_ui_request","method":"setWidget"}'`,
		`echo '{"type":"response","command":"get_available_models","success":true,"data":{"models":[{"id":"b","provider":"p"},{"id":"a","provider":"p"}]}}'`,
	}, "\n"))

	got, err := (&rpcModelProbe{}).ListModels(context.Background(), script)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 models, got %d: %+v", len(got), got)
	}
	if got[0].ID != "a" || got[1].ID != "b" {
		t.Fatalf("expected sorted [a b], got [%s %s]", got[0].ID, got[1].ID)
	}
	if sel := got[0].Selector(); sel != "p/a" {
		t.Fatalf("Selector = %q, want p/a", sel)
	}
}

func TestRPCModelProbeSortsByProviderThenID(t *testing.T) {
	script := writeFakePi(t, `echo '{"type":"response","command":"get_available_models","success":true,"data":{"models":[{"id":"1","provider":"z"},{"id":"9","provider":"a"},{"id":"0","provider":"a"}]}}'`)

	got, err := (&rpcModelProbe{}).ListModels(context.Background(), script)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	want := []string{"a/0", "a/9", "z/1"}
	for i, sel := range want {
		if got[i].Selector() != sel {
			t.Fatalf("got[%d] = %s, want %s", i, got[i].Selector(), sel)
		}
	}
}

func TestRPCModelProbeDecodesRealPiKeys(t *testing.T) {
	// Golden sample of pi 1.6.1 get_available_models output: the keys are
	// camelCase (contextWindow / maxTokens), and the frame carries fields this
	// daemon ignores (baseUrl, cost, compat, inputLimits, type). The decode
	// must map to the snake_case wire shape and never leave the limits at 0.
	script := writeFakePi(t, `echo '{"type":"response","command":"get_available_models","success":true,"data":{"models":[{"id":"gpt-5","name":"GPT-5","api":"openai-responses","provider":"openai","baseUrl":"https://api.openai.com/v1","reasoning":true,"input":["text","image"],"cost":{"input":1.25,"output":10,"cacheRead":0.125,"cacheWrite":1.25},"contextWindow":400000,"maxTokens":128000,"compat":{"supportsStrictMode":true},"inputLimits":{"maxSystemK":"32"},"type":"chat"},{"id":"gpt-4.1","name":"GPT-4.1","api":"openai-responses","provider":"openai","baseUrl":"https://api.openai.com/v1","reasoning":false,"input":["text","image"],"cost":{"input":2,"output":8,"cacheRead":0.5,"cacheWrite":0.5},"contextWindow":1047576,"maxTokens":32768,"type":"chat"}]}}'`)

	got, err := (&rpcModelProbe{}).ListModels(context.Background(), script)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 models, got %d", len(got))
	}
	// Sorted by provider then id: "gpt-4.1" < "gpt-5".
	m := got[0]
	if m.ID != "gpt-4.1" || m.Selector() != "openai/gpt-4.1" {
		t.Fatalf("unexpected first model %+v", m)
	}
	if m.ContextWindow != 1047576 || m.MaxTokens != 32768 {
		t.Fatalf("limits not decoded: context=%d max=%d", m.ContextWindow, m.MaxTokens)
	}
	if m.Reasoning || m.API != "openai-responses" || len(m.Input) != 2 {
		t.Fatalf("unexpected fields %+v", m)
	}
	if got[1].ContextWindow != 400000 || got[1].MaxTokens != 128000 || !got[1].Reasoning {
		t.Fatalf("unexpected second model %+v", got[1])
	}
}

func TestRPCModelProbeNoModelsReported(t *testing.T) {
	script := writeFakePi(t, `echo '{"type":"extension_ui_request","method":"setWidget"}'`)

	_, err := (&rpcModelProbe{}).ListModels(context.Background(), script)
	if err == nil || !strings.Contains(err.Error(), "did not report models") {
		t.Fatalf("expected did-not-report error, got %v", err)
	}
}

func TestRPCModelProbeCommandFailed(t *testing.T) {
	script := writeFakePi(t, `echo '{"type":"response","command":"get_available_models","success":false,"error":"boom"}'`)

	_, err := (&rpcModelProbe{}).ListModels(context.Background(), script)
	if err == nil || !strings.Contains(err.Error(), "get_available_models failed: boom") {
		t.Fatalf("expected pi's error text, got %v", err)
	}
}

func TestRPCModelProbeIgnoresOtherResponses(t *testing.T) {
	// A response to a different command must not be mistaken for ours.
	script := writeFakePi(t, strings.Join([]string{
		`echo '{"type":"response","command":"get_state","success":true,"data":{"models":[{"id":"x","provider":"p"}]}}'`,
		`echo '{"type":"response","command":"get_available_models","success":true,"data":{"models":[{"id":"y","provider":"p"}]}}'`,
	}, "\n"))

	got, err := (&rpcModelProbe{}).ListModels(context.Background(), script)
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(got) != 1 || got[0].ID != "y" {
		t.Fatalf("expected only y, got %+v", got)
	}
}

func TestRPCModelProbeContextTimeoutKillsProcess(t *testing.T) {
	script := writeFakePi(t, "sleep 30")

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := (&rpcModelProbe{}).ListModels(ctx, script)
	elapsed := time.Since(start)

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded, got %v", err)
	}
	// CommandContext kills the child on ctx done; WaitDelay is 10s so the
	// process must be reaped well before that.
	if elapsed > 5*time.Second {
		t.Fatalf("probe took %s, process was not killed promptly", elapsed)
	}
}

func TestRPCModelProbeExecutableNotFound(t *testing.T) {
	_, err := (&rpcModelProbe{}).ListModels(context.Background(), filepath.Join(t.TempDir(), "missing-pi"))
	if err == nil || !strings.Contains(err.Error(), "pi executable not found") {
		t.Fatalf("expected not-found error, got %v", err)
	}
}

func TestRPCModelProbeRejectsNonExecutable(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "noexec")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (&rpcModelProbe{}).ListModels(context.Background(), path); err == nil || !strings.Contains(err.Error(), "pi executable not found") {
		t.Fatalf("expected not-found error for non-executable file, got %v", err)
	}
}

func TestSetModelsChangeDetection(t *testing.T) {
	d := &Daemon{}
	if d.pendingModels() != nil {
		t.Fatal("never probed: pendingModels must be nil")
	}

	first := []protocol.RuntimeModel{{ID: "a", Provider: "p"}}
	if !d.setModels(first) {
		t.Fatal("first list must count as changed")
	}
	raw := d.pendingModels()
	if len(raw) == 0 || !strings.Contains(string(raw), `"id":"a"`) {
		t.Fatalf("pendingModels = %s, want one p/a", raw)
	}

	// Same content in a different order is the same list (sorted before
	// comparing) and must not be resent.
	d.markModelsReported(raw)
	if d.setModels([]protocol.RuntimeModel{{ID: "a", Provider: "p"}}) {
		t.Fatal("identical list must not count as changed")
	}
	if d.pendingModels() != nil {
		t.Fatalf("reported list must not be pending, got %s", d.pendingModels())
	}

	// A changed list becomes pending again.
	if !d.setModels([]protocol.RuntimeModel{{ID: "b", Provider: "p"}}) {
		t.Fatal("changed list must count as changed")
	}
	pending := d.pendingModels()
	if !strings.Contains(string(pending), `"id":"b"`) {
		t.Fatalf("pendingModels = %s, want one p/b", pending)
	}

	d.markModelsReported(pending)
	if d.pendingModels() != nil {
		t.Fatalf("after markModelsReported pendingModels = %s, want nil", d.pendingModels())
	}
}

func TestMarkModelsReportedIsCompareAndSet(t *testing.T) {
	// B2: a stale ack (list changed between send and ack) must not clear the
	// newer list, and an empty send (nothing was pending) must be a no-op.
	d := &Daemon{}
	d.setModels([]protocol.RuntimeModel{{ID: "a", Provider: "p"}})
	stale := d.pendingModels()

	d.setModels([]protocol.RuntimeModel{{ID: "b", Provider: "p"}})
	d.markModelsReported(stale)
	if d.pendingModels() == nil {
		t.Fatal("stale ack cleared the newer list; it would never be sent")
	}
	d.markModelsReported(nil)
	if d.pendingModels() == nil {
		t.Fatal("nil ack cleared the pending list")
	}
	d.markModelsReported(d.pendingModels())
	if d.pendingModels() != nil {
		t.Fatal("matching ack must clear the pending list")
	}
	// Re-registration produces the same list again: a fresh setModels on an
	// already-reported identical list keeps modelsSent, so the loop relies on
	// reregister() calling notifyModelsProbe… which alone is not enough. The
	// heartbeat path covers it instead: the gone ack never marks the list.
	d.markModelsReported(nil)
}

func TestGoneAckKeepsModelsPending(t *testing.T) {
	// The tick goroutine only marks the list reported on a non-gone ack. The
	// server returns gone before writing anything, so the same bytes must stay
	// pending for the runtime id the re-registration hands out.
	d := &Daemon{}
	d.setModels([]protocol.RuntimeModel{{ID: "a", Provider: "p"}})
	raw := d.pendingModels()
	// Simulates the tick: gone ack → no markModelsReported call.
	d.markModelsReported(nil)
	if string(d.pendingModels()) != string(raw) {
		t.Fatal("gone ack must leave the list pending")
	}
}

func TestSetModelsSortsBeforeCompare(t *testing.T) {
	d := &Daemon{}
	d.setModels([]protocol.RuntimeModel{{ID: "a", Provider: "p"}, {ID: "b", Provider: "q"}})
	d.markModelsReported(d.pendingModels())
	if d.setModels([]protocol.RuntimeModel{{ID: "b", Provider: "q"}, {ID: "a", Provider: "p"}}) {
		t.Fatal("same set in different order must compare equal")
	}
}

func TestModelProbeLoopKeepsOldListOnFailure(t *testing.T) {
	called := make(chan struct{}, 4)
	d := &Daemon{
		logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		models: stubModelLister(func(context.Context, string) ([]protocol.RuntimeModel, error) {
			called <- struct{}{}
			return nil, errors.New("pi down")
		}),
	}
	d.setModels([]protocol.RuntimeModel{{ID: "old", Provider: "p"}})
	d.markModelsReported(d.pendingModels())

	// One immediate probe runs before the loop blocks on the long interval;
	// wait for it instead of sleeping so the assertion cannot pass because
	// the probe never ran.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.modelProbeLoop(ctx)
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("probe loop never ran the probe")
	}
	cancel()

	pending := d.pendingModels()
	if pending != nil {
		t.Fatalf("failed probe must keep the reported list (pending %s)", pending)
	}
	if got := string(d.modelsJSON); !strings.Contains(got, `"old"`) {
		t.Fatalf("modelsJSON = %s, want old list kept", got)
	}
}

func TestNotifyModelsProbeDoesNotBlock(t *testing.T) {
	d := &Daemon{modelsCond: make(chan struct{}, 1)}
	// Capacity 1: two notifications in a row must not block or panic.
	d.notifyModelsProbe()
	d.notifyModelsProbe()
	if len(d.modelsCond) != 1 {
		t.Fatalf("expected one coalesced wake, got %d", len(d.modelsCond))
	}
}

type stubModelLister func(context.Context, string) ([]protocol.RuntimeModel, error)

func (f stubModelLister) ListModels(ctx context.Context, executable string) ([]protocol.RuntimeModel, error) {
	return f(ctx, executable)
}
