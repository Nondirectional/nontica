package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

type codexModelProbe struct{}

func (codexModelProbe) ListModels(ctx context.Context, executable string) ([]protocol.RuntimeModel, error) {
	entries, err := agent.ListCodexModels(ctx, executable)
	if err != nil {
		return nil, err
	}
	return codexRuntimeModels(entries), nil
}

func codexRuntimeModels(entries []agent.CodexModel) []protocol.RuntimeModel {
	out := make([]protocol.RuntimeModel, 0, len(entries))
	for _, m := range entries {
		out = append(out, protocol.RuntimeModel{
			ID:             m.ID,
			Name:           m.Name,
			API:            "codex-app-server",
			Reasoning:      m.Reasoning,
			Input:          m.Input,
			Default:        m.Default,
			ThinkingLevels: m.ThinkingLevels,
		})
	}
	return out
}

// runtimeModels owns the model state of one registered runtime. Runtimes can
// be replaced during re-registration, so storing the cache beside the runtime
// id prevents a heartbeat for one runtime from marking another runtime's list
// as reported.
type runtimeModels struct {
	mu           sync.Mutex
	json         []byte
	modelIDs     map[string]bool      // bare ID -> image support
	thinkingByID map[string]*[]string // bare ID -> acknowledged thinking levels
	sent         bool
}

func newRuntimeModels() *runtimeModels {
	return &runtimeModels{}
}

// setModels stores a freshly probed list. An empty result is still a valid
// probe result and clears the old list. It reports whether the list changed:
// an unchanged list keeps sent as it is so the heartbeat does not resend what
// the server has already accepted.
func (r *runtimeModels) setModels(models []protocol.RuntimeModel) bool {
	if models == nil {
		models = []protocol.RuntimeModel{}
	}
	raw, err := json.Marshal(sortModels(models))
	if err != nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if string(raw) == string(r.json) {
		return false
	}
	r.json = raw
	r.modelIDs = validModelIDs(models)
	r.thinkingByID = validThinkingLevels(models)
	r.sent = false
	return true
}

// pendingModels returns the list the server has not accepted yet as the exact
// bytes to send, or nil when there is nothing new. The caller hands the same
// bytes back to markModelsReported so a list that changed in between is not
// mistaken for delivered.
func (r *runtimeModels) pendingModels() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.json == nil || r.sent {
		return nil
	}
	return append([]byte(nil), r.json...)
}

// markModelsReported records that the server accepted raw. It is a
// compare-and-set: only the list actually sent clears the pending flag, so a
// newer list stored by the probe loop meanwhile stays pending.
func (r *runtimeModels) markModelsReported(raw []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(raw) == 0 || string(raw) != string(r.json) {
		return
	}
	r.sent = true
}

// validModelIDs keeps the exact bare id of every probed model. Empty and
// whitespace-only ids cannot be selected by a Codex task and are excluded, so
// model=="" cannot be satisfied by a malformed probe result.
func validModelIDs(models []protocol.RuntimeModel) map[string]bool {
	ids := make(map[string]bool, len(models))
	for _, model := range models {
		if id := strings.TrimSpace(model.ID); id != "" {
			ids[id] = slices.Contains(model.Input, "image")
		}
	}
	return ids
}

func validThinkingLevels(models []protocol.RuntimeModel) map[string]*[]string {
	levelsByID := make(map[string]*[]string, len(models))
	for _, model := range models {
		id := strings.TrimSpace(model.ID)
		if id == "" || model.ThinkingLevels == nil {
			continue
		}
		levels := make([]string, len(*model.ThinkingLevels))
		copy(levels, *model.ThinkingLevels)
		levelsByID[id] = &levels
	}
	return levelsByID
}

// codexReady reports whether a Codex task may claim using this runtime's
// confirmed model list. A list is usable only after the heartbeat has
// acknowledged it; otherwise a locally probed model could claim before the
// server knows that this runtime offers it. Only the exact empty string means
// "any valid probed id"; every non-empty value, including whitespace, must
// match one bare id exactly.
func (r *runtimeModels) codexReady(model string) bool {
	if r == nil {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.json == nil || !r.sent || len(r.modelIDs) == 0 {
		return false
	}
	if model == "" {
		return true
	}
	_, ok := r.modelIDs[model]
	return ok
}

// modelCapabilities returns one copy of the acknowledged catalog entry for the
// actual thread model. A missing/unusable catalog is an error so execution
// stops instead of treating invalidated state as an old capability report.
func (r *runtimeModels) modelCapabilities(model string) (agent.CodexModelCapabilities, error) {
	if r == nil {
		return agent.CodexModelCapabilities{}, errCatalogChanged
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.json == nil || !r.sent {
		return agent.CodexModelCapabilities{}, errCatalogChanged
	}
	supportsImages, ok := r.modelIDs[model]
	if !ok {
		return agent.CodexModelCapabilities{}, errCatalogChanged
	}
	capabilities := agent.CodexModelCapabilities{SupportsImages: supportsImages}
	reported, ok := r.thinkingByID[model]
	if !ok || reported == nil {
		return capabilities, nil
	}
	levels := make([]string, len(*reported))
	copy(levels, *reported)
	capabilities.ThinkingLevels = levels
	capabilities.ThinkingLevelsKnown = true
	return capabilities, nil
}

// hasModel reports whether the last probe offers selector and whether a probe
// result exists at all. Pi keeps its historical `provider/id` selector. The
// Codex app server reports bare ids, so a selector without "/" is matched by
// that id alone; it never broadens Pi's matching.
func (r *runtimeModels) hasModel(selector string, provider string) (available, probed bool) {
	selector = strings.TrimSpace(selector)
	if selector == "" {
		return false, false
	}
	r.mu.Lock()
	raw := r.json
	r.mu.Unlock()
	if len(raw) == 0 {
		return false, false
	}
	var models []protocol.RuntimeModel
	if err := json.Unmarshal(raw, &models); err != nil {
		return false, false
	}
	for _, model := range models {
		if model.SelectorFor(provider) == selector {
			return true, true
		}
	}
	return false, true
}

// probeLoop keeps one runtime's cached model list fresh: one probe right away
// and then every interval. Registration and re-registration replace both the
// cache and this loop, so a wake-up channel is neither needed nor desirable.
// The caller must supply a lister for the runtime's provider; there is no
// silent fallback to Pi because a missing lister would bring back the global
// cache this type replaced.
func (r *runtimeModels) probeLoop(
	ctx context.Context,
	logger *slog.Logger,
	lister modelLister,
	executable string,
	interval time.Duration,
) {
	if logger == nil {
		logger = slog.Default()
	}
	if lister == nil {
		logger.Error("model probe skipped: no lister for runtime")
		return
	}
	refresh := func() {
		probeCtx, cancel := context.WithTimeout(ctx, modelProbeTimeout)
		defer cancel()
		models, err := lister.ListModels(probeCtx, executable)
		if err != nil {
			// Logout invalidates the previous catalog. A transient transport
			// error still leaves the last successful probe intact.
			if errors.Is(err, agent.ErrCodexLoginRequired) {
				r.setModels(nil)
			}
			if ctx.Err() == nil {
				logger.Warn("probe models failed", "error", err)
			}
			return
		}
		if r.setModels(models) {
			logger.Info("runtime models updated", "models", len(models))
		}
	}
	refresh()

	if interval <= 0 {
		interval = DefaultModelsRefreshInterval
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			refresh()
		}
	}
}
