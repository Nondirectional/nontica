package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"nontica/internal/protocol"
)

func TestRuntimeModelsAreIndependent(t *testing.T) {
	first := newRuntimeModels()
	second := newRuntimeModels()
	piModel := []protocol.RuntimeModel{{ID: "pi-model", Provider: "fake"}}
	codexModel := []protocol.RuntimeModel{{ID: "codex-model", Provider: "openai"}}

	if !first.setModels(piModel) || !second.setModels(codexModel) {
		t.Fatal("first list for each runtime must count as changed")
	}
	firstRaw := first.pendingModels()
	secondRaw := second.pendingModels()
	if string(firstRaw) == string(secondRaw) {
		t.Fatal("two runtimes must not share model bytes")
	}

	first.markModelsReported(secondRaw)
	if first.pendingModels() == nil {
		t.Fatal("ack from one runtime must not mark another runtime's list reported")
	}
	first.markModelsReported(firstRaw)
	if first.pendingModels() != nil || second.pendingModels() == nil {
		t.Fatal("ack must only affect its own runtime")
	}
}

func TestRuntimeModelsEmptySuccessClearsOldList(t *testing.T) {
	cache := newRuntimeModels()
	cache.setModels([]protocol.RuntimeModel{{ID: "old", Provider: "fake"}})
	if !cache.setModels(nil) {
		t.Fatal("clearing a non-empty list must count as changed")
	}
	if available, probed := cache.hasModel("fake/old", protocol.ProviderPi); available || !probed {
		t.Fatalf("cleared list still has the old model: available=%v probed=%v", available, probed)
	}
	if raw := string(cache.pendingModels()); raw != "[]" {
		t.Fatalf("pendingModels = %q, want JSON [] for an empty result", raw)
	}
}

func TestRuntimeModelsPendingBytesAreCopied(t *testing.T) {
	cache := newRuntimeModels()
	cache.setModels([]protocol.RuntimeModel{{ID: "a", Provider: "p"}})
	pending := cache.pendingModels()
	pending[0] = 'X'
	if got := string(cache.pendingModels()); got[0] != '[' {
		t.Fatalf("caller mutated cached models: %q", got)
	}
}

func TestRuntimeModelsHasModelKeepsPiSelectorStrict(t *testing.T) {
	cache := newRuntimeModels()
	cache.setModels([]protocol.RuntimeModel{
		{ID: "gpt-5", Provider: "openai"},
		{ID: "pi-model", Provider: "fake"},
	})
	for _, selector := range []string{"openai/gpt-5", " fake/pi-model "} {
		if available, probed := cache.hasModel(selector, protocol.ProviderPi); !available || !probed {
			t.Fatalf("hasModel(%q): available=%v probed=%v, want true/true", selector, available, probed)
		}
	}
	for _, selector := range []string{"gpt-5", "pi-model", "openai/pi-model"} {
		if available, probed := cache.hasModel(selector, protocol.ProviderPi); available || !probed {
			t.Fatalf("Pi hasModel(%q): available=%v probed=%v, want false/true", selector, available, probed)
		}
	}
}

func TestRuntimeModelsHasCodexBareID(t *testing.T) {
	cache := newRuntimeModels()
	cache.setModels([]protocol.RuntimeModel{
		{ID: "gpt-5", Provider: "openai"},
		{ID: "codex-model", Provider: "openai"},
	})
	for _, selector := range []string{"gpt-5", "codex-model"} {
		if available, probed := cache.hasModel(selector, protocol.ProviderCodex); !available || !probed {
			t.Fatalf("Codex hasModel(%q): available=%v probed=%v, want true/true", selector, available, probed)
		}
	}
	if available, probed := cache.hasModel("openai/codex-model", protocol.ProviderCodex); available || !probed {
		t.Fatalf("Codex missing model: available=%v probed=%v, want false/true", available, probed)
	}
}

func TestRuntimeModelsCodexReadyRequiresConfirmedValidModel(t *testing.T) {
	var nilCache *runtimeModels
	if nilCache.codexReady("") || nilCache.codexReady("gpt-5") {
		t.Fatal("nil cache must never be ready")
	}

	cache := newRuntimeModels()
	if cache.codexReady("") || cache.codexReady("gpt-5") {
		t.Fatal("unprobed cache must never be ready")
	}

	cache.setModels([]protocol.RuntimeModel{
		{ID: "gpt-5", Provider: "openai"},
		{ID: "  ", Provider: "openai"},
		{ID: "", Provider: "openai"},
	})
	if cache.codexReady("") || cache.codexReady("gpt-5") {
		t.Fatal("unacknowledged models must not be ready")
	}

	cache.markModelsReported(cache.pendingModels())
	if !cache.codexReady("gpt-5") || !cache.codexReady("") {
		t.Fatal("confirmed exact id and empty default must be ready")
	}
	if cache.codexReady("gpt-5.1") || cache.codexReady(" ") || cache.codexReady("openai/gpt-5") {
		t.Fatal("unknown, whitespace, and provider-qualified ids must not be ready")
	}

	cache.setModels([]protocol.RuntimeModel{{ID: "other", Provider: "openai"}})
	if cache.codexReady("") || cache.codexReady("gpt-5") || cache.codexReady("other") {
		t.Fatal("changed but unacknowledged models must not be ready")
	}
	cache.markModelsReported(cache.pendingModels())
	if !cache.codexReady("other") {
		t.Fatal("new confirmed model must be ready")
	}
}

func TestProbeLoopRejectsNilLister(t *testing.T) {
	cache := newRuntimeModels()
	cache.setModels([]protocol.RuntimeModel{{ID: "old", Provider: "fake"}})
	cache.markModelsReported(cache.pendingModels())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cache.probeLoop(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), nil, "fake-pi", time.Millisecond)
	if available, probed := cache.hasModel("fake/old", protocol.ProviderPi); !available || !probed {
		t.Fatalf("nil lister changed the cache: available=%v probed=%v", available, probed)
	}
}

func TestProbeLoopAppliesSuccessAndKeepsOldListOnFailure(t *testing.T) {
	var mu sync.Mutex
	thirdProbe := make(chan struct{}, 1)
	index := 0
	lister := stubModelLister(func(context.Context, string) ([]protocol.RuntimeModel, error) {
		mu.Lock()
		index++
		call := index
		mu.Unlock()
		if call == 1 {
			return []protocol.RuntimeModel{{ID: "new", Provider: "fake"}}, nil
		}
		if call == 3 {
			select {
			case thirdProbe <- struct{}{}:
			default:
			}
		}
		return nil, errors.New("pi down")
	})

	cache := newRuntimeModels()
	cache.setModels([]protocol.RuntimeModel{{ID: "old", Provider: "fake"}})
	cache.markModelsReported(cache.pendingModels())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cache.probeLoop(ctx, slog.New(slog.NewTextHandler(io.Discard, nil)), lister, "fake-pi", 10*time.Millisecond)

	select {
	case <-thirdProbe:
	case <-time.After(5 * time.Second):
		t.Fatal("third probe never ran")
	}
	if available, probed := cache.hasModel("fake/new", protocol.ProviderPi); !available || !probed {
		t.Fatalf("failed probe discarded the new list: available=%v probed=%v", available, probed)
	}
}
