package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
)

var (
	// ErrCodexLoginRequired is distinct from a transport or protocol failure:
	// account/read reported that OpenAI authentication is required.
	ErrCodexLoginRequired = errors.New("codex login required")
	// ErrCodexCatalogChanged means the acknowledged model catalog became
	// unusable before a turn was submitted. The task is safe to retry.
	ErrCodexCatalogChanged = errors.New("codex model catalog changed during dispatch")

	errCodexAccountFieldMissing = errors.New("codex account/read response has no requiresOpenaiAuth")
	errCodexModelIDMissing      = errors.New("codex model/list returned a model without an id")
	errCodexModelNameMissing    = errors.New("codex model/list returned a model without a name")
)

// CodexModel is one entry of the app-server's model catalog. ID is the bare
// value for thread/start; Name is the human-readable display name.
type CodexModel struct {
	ID             string
	Name           string
	Input          []string
	Reasoning      bool
	Default        bool
	ThinkingLevels *[]string
}

type codexAccountResponse struct {
	// The schema marks this required; a pointer distinguishes a missing field
	// (a protocol error) from an explicit false (a provider that needs no
	// OpenAI credentials).
	RequiresOpenaiAuth *bool          `json:"requiresOpenaiAuth"`
	Account            map[string]any `json:"account"`
}

type codexRPCModel struct {
	// The generated v2 schema has both id and model as required strings.
	// model is the catalog slug; id is the opaque bare selector.
	ID               string                  `json:"id"`
	Model            string                  `json:"model"`
	DisplayName      string                  `json:"displayName"`
	InputModalities  []string                `json:"inputModalities"`
	IsDefault        bool                    `json:"isDefault"`
	ReasoningEfforts *[]codexReasoningEffort `json:"supportedReasoningEfforts"`
}

type codexReasoningEffort struct {
	ReasoningEffort string `json:"reasoningEffort"`
}

type codexModelPage struct {
	Data       []codexRPCModel `json:"data"`
	NextCursor *string         `json:"nextCursor"`
}

type codexModelListParams struct {
	Cursor *string `json:"cursor,omitempty"`
	Limit  int     `json:"limit"`
}

var codexThinkingLevelOrder = []string{"off", "minimal", "low", "medium", "high", "xhigh"}

func codexThinkingLevels(efforts *[]codexReasoningEffort) *[]string {
	if efforts == nil {
		return nil
	}
	supported := make(map[string]bool, len(*efforts))
	for _, effort := range *efforts {
		value := strings.ToLower(strings.TrimSpace(effort.ReasoningEffort))
		for _, level := range codexThinkingLevelOrder {
			if codexThinkingEffort[level] == value {
				supported[level] = true
				break
			}
		}
	}
	levels := make([]string, 0, len(supported))
	for _, level := range codexThinkingLevelOrder {
		if supported[level] {
			levels = append(levels, level)
		}
	}
	return &levels
}

// ListCodexModels probes one app-server in a temporary neutral cwd so repo
// config cannot affect the catalog. It checks account readiness separately
// from model discovery and never treats a readable catalog as a login proof.
func ListCodexModels(ctx context.Context, executable string) ([]CodexModel, error) {
	probeDir, err := os.MkdirTemp("", "nontica-codex-models-")
	if err != nil {
		return nil, fmt.Errorf("create codex probe dir: %w", err)
	}
	defer func() {
		if cleanupErr := os.RemoveAll(probeDir); cleanupErr != nil {
			slog.Error("remove codex model probe directory", "error", cleanupErr)
		}
	}()

	rpc, err := startCodexRPC(ctx, executable, probeDir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cleanupErr := rpc.Close(); cleanupErr != nil {
			slog.Error("close codex model probe rpc", "error", cleanupErr)
		}
	}()

	var account codexAccountResponse
	if err := rpc.Call(ctx, "account/read", map[string]any{"refreshToken": false}, &account); err != nil {
		var rpcErr codexRPCError
		if errors.As(err, &rpcErr) && isCodexLoginError(rpcErr) {
			return nil, ErrCodexLoginRequired
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		reportCodexAccountRPCError(rpcErr)
		return nil, fmt.Errorf("codex account/read failed: %w", errCodexAccountUnavailable)
	}
	if account.RequiresOpenaiAuth == nil {
		return nil, errCodexAccountFieldMissing
	}
	if *account.RequiresOpenaiAuth && len(account.Account) == 0 {
		return nil, ErrCodexLoginRequired
	}

	models := make([]CodexModel, 0)
	seenCursors := make(map[string]bool)
	var cursor *string
	for {
		params := codexModelListParams{Cursor: cursor, Limit: 100}
		var page codexModelPage
		if err := rpc.Call(ctx, "model/list", params, &page); err != nil {
			return nil, fmt.Errorf("codex model/list: %w", err)
		}
		if page.Data == nil {
			return nil, errors.New("codex model/list response has no data field")
		}
		for _, item := range page.Data {
			// Use id for thread/start; model exists too but may be a provider
			// slug instead of the bare selector accepted by app-server.
			id := strings.TrimSpace(item.ID)
			if id == "" {
				return nil, errCodexModelIDMissing
			}
			name := strings.TrimSpace(item.DisplayName)
			if name == "" {
				name = strings.TrimSpace(item.Model)
			}
			if name == "" {
				return nil, errCodexModelNameMissing
			}
			input := append([]string(nil), item.InputModalities...)
			sort.Strings(input)
			models = append(models, CodexModel{
				ID:             id,
				Name:           name,
				Input:          input,
				Reasoning:      item.ReasoningEfforts != nil && len(*item.ReasoningEfforts) > 0,
				Default:        item.IsDefault,
				ThinkingLevels: codexThinkingLevels(item.ReasoningEfforts),
			})
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			break
		}
		next := *page.NextCursor
		if seenCursors[next] {
			return nil, errors.New("codex model/list repeated a pagination cursor")
		}
		seenCursors[next] = true
		cursor = &next
	}
	return models, nil
}

var errCodexAccountUnavailable = errors.New("codex account/read unavailable")

func reportCodexAccountRPCError(err codexRPCError) {
	if err.Message == "" {
		return
	}
	// The provider message may be sensitive. Log only its coarse marker and
	// RPC code; callers get a stable error they can classify.
	marker := "other"
	message := strings.ToLower(err.Message)
	for _, candidate := range []string{"login", "auth", "unauthorized", "quota", "rate", "network"} {
		if strings.Contains(message, candidate) {
			marker = candidate
			break
		}
	}
	slog.Warn("codex account/read failed", "code", err.Code, "kind", marker)
}

func isCodexLoginError(err codexRPCError) bool {
	message := strings.ToLower(err.Message)
	for _, marker := range []string{"login", "unauthorized", "unauthenticated", "not authenticated", "not logged in"} {
		if strings.Contains(message, marker) {
			return true
		}
	}
	return false
}
