package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const codexApprovalNever = "never"

var errCodexCapabilityUnsupported = errors.New("codex capability unsupported")

// codexCapabilityUnsupportedError preserves a useful user-facing diagnostic
// while making the failure classification independent of words inside a model
// ID or prompt-supplied string.
type codexCapabilityUnsupportedError struct {
	text string
}

func (e codexCapabilityUnsupportedError) Error() string { return e.text }

func (codexCapabilityUnsupportedError) Is(target error) bool {
	return target == errCodexCapabilityUnsupported
}

type codexPermissions struct {
	threadSandbox string
	turnSandbox   map[string]any
}

var codexThinkingEffort = map[string]string{
	"off":     "none",
	"minimal": "minimal",
	"low":     "low",
	"medium":  "medium",
	"high":    "high",
	"xhigh":   "xhigh",
}

var codexImageMIME = map[string]bool{
	"image/png":  true,
	"image/jpeg": true,
	"image/webp": true,
	"image/gif":  true,
}

type codexThreadResponse struct {
	ApprovalPolicy string `json:"approvalPolicy"`
	Sandbox        struct {
		Type                string   `json:"type"`
		NetworkAccess       *bool    `json:"networkAccess"`
		WritableRoots       []string `json:"writableRoots"`
		ExcludeTmpdirEnvVar *bool    `json:"excludeTmpdirEnvVar"`
		ExcludeSlashTmp     *bool    `json:"excludeSlashTmp"`
	} `json:"sandbox"`
	Cwd    string `json:"cwd"`
	Thread struct {
		ID string `json:"id"`
	} `json:"thread"`
	Model string `json:"model"`
}

func codexThreadParams(opts ExecOptions) (map[string]any, error) {
	permissions, err := codexPermissionsFor(opts.Source)
	if err != nil {
		return nil, err
	}
	cwd, err := codexCwd(opts.Cwd)
	if err != nil {
		return nil, err
	}
	instructions, err := codexDeveloperInstructions(opts.AppendSystemPrompts)
	if err != nil {
		return nil, err
	}

	params := map[string]any{
		"approvalPolicy":        codexApprovalNever,
		"sandbox":               permissions.threadSandbox,
		"cwd":                   cwd,
		"developerInstructions": instructions,
	}
	if opts.RunMCPExecutable != "" {
		config, configErr := codexRunMCP(opts)
		if configErr != nil {
			return nil, configErr
		}
		params["config"] = config
	}
	if model := strings.TrimSpace(opts.Model); model != "" {
		params["model"] = model
	}
	if opts.CodexThreadID != "" {
		params["threadId"] = opts.CodexThreadID
		return params, nil
	}
	// Persistent conversations/issues outlive the app-server process. Only
	// standalone runs use an ephemeral thread (the 2/7 behaviour).
	params["ephemeral"] = !opts.CodexPersistent
	return params, nil
}

func checkCodexThread(opts ExecOptions, response json.RawMessage) (threadID, model string, err error) {
	permissions, err := codexPermissionsFor(opts.Source)
	if err != nil {
		return "", "", err
	}
	if opts.RunMCPExecutable != "" && (opts.RunMCPReady == nil || !opts.RunMCPReady()) {
		return "", "", errors.New("nontica MCP unavailable: Codex did not discover the run tools")
	}
	wantSandboxType := permissions.turnSandbox["type"]

	var decoded codexThreadResponse
	if err := json.Unmarshal(response, &decoded); err != nil {
		return "", "", fmt.Errorf("decode codex thread response: %w", err)
	}
	if decoded.ApprovalPolicy != codexApprovalNever {
		return "", "", codexPolicyDenied("codex approvalPolicy is not %q", codexApprovalNever)
	}
	if decoded.Sandbox.Type != wantSandboxType {
		return "", "", codexPolicyDenied("codex sandbox does not match the requested policy")
	}
	if opts.Source == "auto" {
		if decoded.Sandbox.NetworkAccess == nil || *decoded.Sandbox.NetworkAccess {
			return "", "", codexPolicyDenied("codex auto thread network access must be disabled")
		}
		if decoded.Sandbox.ExcludeTmpdirEnvVar == nil || !*decoded.Sandbox.ExcludeTmpdirEnvVar ||
			decoded.Sandbox.ExcludeSlashTmp == nil || !*decoded.Sandbox.ExcludeSlashTmp {
			return "", "", codexPolicyDenied("codex auto thread sandbox must exclude temporary directories")
		}
		if decoded.Sandbox.WritableRoots == nil || len(decoded.Sandbox.WritableRoots) != 0 {
			return "", "", codexPolicyDenied("codex auto thread must confirm an empty writableRoots list")
		}
		if !codexSamePath(decoded.Cwd, opts.Cwd) {
			return "", "", codexPolicyDenied("codex thread cwd differs from the task workspace")
		}
	}

	threadID = strings.TrimSpace(decoded.Thread.ID)
	if threadID == "" {
		return "", "", errors.New("codex thread response has no thread.id")
	}
	if want := strings.TrimSpace(opts.CodexThreadID); want != "" && threadID != want {
		return "", "", fmt.Errorf("codex resumed thread id = %q, want %q", threadID, want)
	}
	model = strings.TrimSpace(decoded.Model)
	if model == "" {
		return "", "", errors.New("codex thread response has no model")
	}
	return threadID, model, nil
}

func codexTurnParams(threadID, prompt string, opts ExecOptions) (map[string]any, error) {
	permissions, err := codexPermissionsFor(opts.Source)
	if err != nil {
		return nil, err
	}
	cwd, err := codexCwd(opts.Cwd)
	if err != nil {
		return nil, err
	}
	threadID = strings.TrimSpace(threadID)
	if threadID == "" {
		return nil, errors.New("codex turn requires a thread id")
	}
	if err = validateCodexSkill(opts.CodexSkill); err != nil {
		return nil, err
	}
	input := make([]map[string]any, 0, len(opts.Images)+2)
	if opts.CodexSkill != nil {
		input = append(input, map[string]any{
			"type": "skill",
			"name": opts.CodexSkill.Name,
			"path": opts.CodexSkill.Path,
		})
	}
	input = append(input, map[string]any{"type": "text", "text": prompt})
	for _, image := range opts.Images {
		if image.Type != "image" || !codexImageMIME[image.MimeType] || image.Data == "" {
			return nil, fmt.Errorf("unsupported codex image type %q or MIME %q", image.Type, image.MimeType)
		}
		input = append(input, map[string]any{
			"type": "image",
			"url":  "data:" + image.MimeType + ";base64," + image.Data,
		})
	}
	thinkingLevel, effort, err := codexThinking(opts.ThinkingLevel)
	if err != nil {
		return nil, err
	}
	model := strings.TrimSpace(opts.Model)
	if err := checkCodexCapabilities(opts, model, thinkingLevel, len(opts.Images) > 0); err != nil {
		return nil, err
	}

	params := map[string]any{
		"threadId":       threadID,
		"input":          input,
		"approvalPolicy": codexApprovalNever,
		"sandboxPolicy":  permissions.turnSandbox,
		"cwd":            cwd,
	}
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}
	return params, nil
}

// checkCodexCapabilities uses one catalog snapshot when available. Local
// request validation happens before this call so only catalog invalidation is
// surfaced as retryable runtime_recovery.
func checkCodexCapabilities(opts ExecOptions, model, thinkingLevel string, hasImages bool) error {
	lookup := opts.CodexModelCapabilities
	if lookup == nil {
		if hasImages {
			return codexCapabilityUnsupportedError{text: "codex runtime does not support images for the selected model"}
		}
		return nil
	}
	if model == "" {
		return errors.New("codex cannot verify model capabilities without a model")
	}
	capabilities, lookupErr := lookup(model)
	if lookupErr != nil {
		return fmt.Errorf("codex model catalog for %q: %w", model, lookupErr)
	}
	if hasImages && !capabilities.SupportsImages {
		return codexCapabilityUnsupportedError{text: "codex runtime does not support images for the selected model"}
	}
	if thinkingLevel != "" && capabilities.ThinkingLevelsKnown &&
		!slices.Contains(capabilities.ThinkingLevels, thinkingLevel) {
		return codexCapabilityUnsupportedError{
			text: fmt.Sprintf("codex model %q does not support thinking level %q", model, thinkingLevel),
		}
	}
	return nil
}

func codexPermissionsFor(source string) (codexPermissions, error) {
	switch source {
	case "api", "cli":
		return codexPermissions{
			threadSandbox: "danger-full-access",
			turnSandbox:   map[string]any{"type": "dangerFullAccess"},
		}, nil
	case "auto":
		return codexPermissions{
			threadSandbox: "workspace-write",
			turnSandbox: map[string]any{
				"type":                "workspaceWrite",
				"networkAccess":       false,
				"writableRoots":       []string{},
				"excludeTmpdirEnvVar": true,
				"excludeSlashTmp":     true,
			},
		}, nil
	default:
		return codexPermissions{}, fmt.Errorf("unsupported codex task source %q", source)
	}
}

func codexCwd(cwd string) (string, error) {
	cwd = strings.TrimSpace(cwd)
	if cwd == "" || !filepath.IsAbs(cwd) {
		return "", fmt.Errorf("codex requires an absolute cwd, got %q", cwd)
	}
	return cwd, nil
}

func codexDeveloperInstructions(paths []string) (string, error) {
	var blocks []string
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("read codex developer instruction %q: %w", path, err)
		}
		if text := strings.TrimSpace(string(content)); text != "" {
			blocks = append(blocks, text)
		}
	}
	return strings.Join(blocks, "\n\n"), nil
}

func codexThinking(level string) (canonical, effort string, err error) {
	level = strings.ToLower(strings.TrimSpace(level))
	if level == "" {
		return "", "", nil
	}
	effort, ok := codexThinkingEffort[level]
	if !ok {
		return "", "", codexCapabilityUnsupportedError{text: fmt.Sprintf("unsupported codex thinking level %q", level)}
	}
	return level, effort, nil
}
