package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"time"
)

const (
	codexHelperResponseMaxBytes = 4 << 20
	codexHelperHTTPUserAgent    = "nontica-codex-helper"
)

var codexHelperHTTPClient = &http.Client{
	Transport: &http.Transport{
		Proxy:             nil,
		ForceAttemptHTTP2: true,
		DisableKeepAlives: true,
	},
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

type codexHelperConfigResponse struct {
	Config struct {
		Model          string                     `json:"model"`
		ModelProvider  string                     `json:"model_provider"`
		ModelProviders map[string]json.RawMessage `json:"model_providers"`
	} `json:"config"`
}

type codexHelperProviderConfig struct {
	BaseURL            string `json:"base_url"`
	EnvKey             string `json:"env_key"`
	WireAPI            string `json:"wire_api"`
	RequiresOpenAIAuth bool   `json:"requires_openai_auth"`
}

type codexHelperTarget struct {
	endpoint string
	model    string
}

type codexHelperResponsesRequest struct {
	Model        string `json:"model"`
	Instructions string `json:"instructions,omitempty"`
	Input        string `json:"input"`
	Tools        []any  `json:"tools"`
	ToolChoice   string `json:"tool_choice"`
	Store        bool   `json:"store"`
	Stream       bool   `json:"stream"`
}

type codexHelperResponsesResponse struct {
	Status    string                  `json:"status"`
	Error     json.RawMessage         `json:"error"`
	Tools     json.RawMessage         `json:"tools"`
	ToolCalls json.RawMessage         `json:"tool_calls"`
	Output    []codexHelperOutputItem `json:"output"`
}

type codexHelperOutputItem struct {
	Type    string                     `json:"type"`
	Role    string                     `json:"role"`
	Status  string                     `json:"status"`
	Content []codexHelperOutputContent `json:"content"`
}

type codexHelperOutputContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ExecuteCodexHelper runs a short-lived text-only Codex helper through an
// explicitly configured Responses provider. It deliberately ignores task
// routing, thread, MCP, environment and tool options in opts.
func ExecuteCodexHelper(ctx context.Context, prompt string, opts ExecOptions) (*Session, error) {
	if strings.TrimSpace(prompt) == "" {
		return nil, errors.New("codex helper prompt must not be empty")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	instructions, err := codexDeveloperInstructions(opts.AppendSystemPrompts)
	if err != nil {
		return nil, errors.New("codex helper instructions are unavailable")
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}

	runCtx := ctx
	var cancel context.CancelFunc
	if opts.Timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, opts.Timeout)
	} else {
		runCtx, cancel = context.WithCancel(ctx)
	}
	tempDir, err := os.MkdirTemp("", "nontica-codex-helper-")
	if err != nil {
		cancel()
		return nil, errors.New("create codex helper temp directory failed")
	}
	defer func() {
		if os.RemoveAll(tempDir) != nil {
			logger.Warn("codex helper temp directory cleanup failed")
		}
	}()

	target, err := resolveCodexHelperTarget(runCtx, opts.ExecutablePath, tempDir, opts.Model)
	if err != nil {
		cancel()
		return nil, err
	}

	started := time.Now()
	messages := make(chan Message)
	resultCh := make(chan Result, 1)
	var terminal atomic.Bool
	session := &Session{
		Messages: messages,
		Result:   resultCh,
		Supplement: func(context.Context, string) error {
			return errors.New("codex helper does not accept supplements")
		},
		SupplementReady:  func() bool { return false },
		TerminalObserved: terminal.Load,
	}
	go func() {
		defer cancel()
		result := executeCodexHelperHTTP(runCtx, target, instructions, prompt)
		result.DurationMs = time.Since(started).Milliseconds()
		logger.Debug("codex helper finished",
			"status", result.Status,
			"failure_reason", result.FailureReason,
			"duration_ms", result.DurationMs,
		)
		terminal.Store(true)
		close(messages)
		resultCh <- result
		close(resultCh)
	}()
	return session, nil
}

func resolveCodexHelperTarget(ctx context.Context, executable, neutralDir, requestedModel string) (codexHelperTarget, error) {
	cfg, err := readCodexHelperConfig(ctx, executable, neutralDir)
	if err != nil {
		return codexHelperTarget{}, err
	}
	target, err := validateCodexHelperProvider(cfg)
	if err != nil {
		return codexHelperTarget{}, err
	}
	target.model = strings.TrimSpace(requestedModel)
	if target.model == "" {
		target.model = strings.TrimSpace(cfg.Config.Model)
	}
	if target.model == "" {
		return codexHelperTarget{}, errors.New("codex helper has no configured model")
	}
	return target, nil
}

func readCodexHelperConfig(ctx context.Context, executable, cwd string) (*codexHelperConfigResponse, error) {
	rpc, err := startCodexRPCWithEnv(ctx, executable, cwd, codexHelperConfigEnv(), nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("start codex helper config server failed")
	}
	var response codexHelperConfigResponse
	callErr := rpc.Call(ctx, "config/read", map[string]any{}, &response)
	closeErr := rpc.Close()
	if callErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("codex helper config/read failed")
	}
	if closeErr != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("close codex helper config server failed")
	}
	return &response, nil
}

func validateCodexHelperProvider(cfg *codexHelperConfigResponse) (codexHelperTarget, error) {
	providerName := strings.TrimSpace(cfg.Config.ModelProvider)
	if providerName == "" {
		return codexHelperTarget{}, errors.New("codex helper requires an explicit custom model_provider")
	}
	rawProvider, ok := cfg.Config.ModelProviders[providerName]
	if !ok || !codexHelperJSONPresent(rawProvider) {
		return codexHelperTarget{}, errors.New("codex helper model_provider has no configuration")
	}
	var provider codexHelperProviderConfig
	if err := json.Unmarshal(rawProvider, &provider); err != nil {
		return codexHelperTarget{}, errors.New("codex helper model_provider configuration is invalid")
	}
	if provider.RequiresOpenAIAuth {
		return codexHelperTarget{}, errors.New("codex helper model_provider requires authentication")
	}
	if strings.TrimSpace(provider.EnvKey) != "" || codexHelperProviderUsesUnsupportedAuth(rawProvider) {
		return codexHelperTarget{}, errors.New("codex helper model_provider requires unsupported authentication")
	}
	if !strings.EqualFold(strings.TrimSpace(provider.WireAPI), "responses") {
		return codexHelperTarget{}, errors.New("codex helper model_provider must use wire_api responses")
	}
	endpoint, err := codexHelperResponsesEndpoint(provider.BaseURL)
	if err != nil {
		return codexHelperTarget{}, err
	}
	return codexHelperTarget{endpoint: endpoint}, nil
}

// codexHelperProviderUsesUnsupportedAuth accepts only known provider fields.
// Auth-related fields are allowed only when Codex reports them as unset
// (null, false, empty string/object/array). Any unknown field fails closed.
func codexHelperProviderUsesUnsupportedAuth(raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return true
	}
	allowed := map[string]bool{
		"name":                           true,
		"base_url":                       true,
		"wire_api":                       true,
		"requires_openai_auth":           true,
		"request_max_retries":            true,
		"stream_max_retries":             true,
		"stream_idle_timeout_ms":         true,
		"supports_websockets":            true,
		"websocket_connect_timeout_ms":   true,
		"supports_standalone_web_search": true,
		"capabilities":                   true,
		"location":                       true,
		"project_id":                     true,
		"model_catalog_url":              true,
		"usage_url":                      true,
		"env_key":                        true,
		"env_key_instructions":           true,
		"experimental_bearer_token":      true,
		"auth":                           true,
		"gateway_oauth":                  true,
		"aws":                            true,
		"credential_file":                true,
		"http_headers":                   true,
		"env_http_headers":               true,
		"query_params":                   true,
	}
	authFields := map[string]bool{
		"env_key":                   true,
		"env_key_instructions":      true,
		"experimental_bearer_token": true,
		"auth":                      true,
		"gateway_oauth":             true,
		"aws":                       true,
		"credential_file":           true,
		"http_headers":              true,
		"env_http_headers":          true,
		"query_params":              true,
	}
	for key, value := range fields {
		lower := strings.ToLower(key)
		if !allowed[lower] {
			return true
		}
		if authFields[lower] && codexHelperJSONPresent(value) {
			return true
		}
	}
	return false
}

func codexHelperJSONPresent(raw json.RawMessage) bool {
	value := strings.TrimSpace(string(raw))
	switch value {
	case "", "null", "false", "0", `""`, "{}", "[]":
		return false
	default:
		return true
	}
}

func codexHelperResponsesEndpoint(baseURL string) (string, error) {
	rawURL := strings.TrimSpace(baseURL)
	if rawURL == "" {
		return "", errors.New("base_url is empty")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || parsed.Opaque != "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery ||
		parsed.Fragment != "" || strings.Contains(rawURL, "#") {
		return "", errors.New("base_url must be an absolute URL without credentials, query, or fragment")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	switch parsed.Scheme {
	case "https":
	case "http":
		if !codexHelperLoopbackHost(parsed.Hostname()) {
			return "", errors.New("base_url must use https or a loopback http address")
		}
	default:
		return "", errors.New("base_url must use https or a loopback http address")
	}
	return strings.TrimRight(parsed.String(), "/") + "/responses", nil
}

func codexHelperLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// codexHelperConfigEnv keeps only configuration and runtime plumbing for the
// short-lived app-server used to read config. Model and nontica credentials
// are never needed for initialize or config/read.
func codexHelperConfigEnv() []string {
	allowed := map[string]bool{
		"HOME":            true,
		"USERPROFILE":     true,
		"CODEX_HOME":      true,
		"PATH":            true,
		"PATHEXT":         true,
		"TMPDIR":          true,
		"TMP":             true,
		"TEMP":            true,
		"XDG_CONFIG_HOME": true,
		"XDG_CACHE_HOME":  true,
		"XDG_DATA_HOME":   true,
		"APPDATA":         true,
		"LOCALAPPDATA":    true,
		"SYSTEMROOT":      true,
		"WINDIR":          true,
		"COMSPEC":         true,
		"LANG":            true,
		"LC_ALL":          true,
		"LC_CTYPE":        true,
		"TZ":              true,
	}
	out := make([]string, 0, len(allowed))
	for _, entry := range os.Environ() {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		if allowed[key] {
			out = append(out, entry)
		}
	}
	return out
}

func executeCodexHelperHTTP(ctx context.Context, target codexHelperTarget, instructions, prompt string) Result {
	requestBody, err := json.Marshal(codexHelperResponsesRequest{
		Model:        target.model,
		Instructions: instructions,
		Input:        prompt,
		Tools:        []any{},
		ToolChoice:   "none",
		Store:        false,
		Stream:       false,
	})
	if err != nil {
		return codexHelperFailedResult("codex helper request could not be encoded", "agent_error")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.endpoint, bytes.NewReader(requestBody))
	if err != nil {
		return codexHelperFailedResult("build codex helper request failed", "agent_error")
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", codexHelperHTTPUserAgent)
	resp, err := codexHelperHTTPClient.Do(req)
	if err != nil {
		return codexHelperTransportResult(ctx, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return codexHelperHTTPStatusResult(resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, codexHelperResponseMaxBytes+1))
	if err != nil {
		return codexHelperTransportResult(ctx, err)
	}
	if len(body) > codexHelperResponseMaxBytes {
		return codexHelperFailedResult("codex helper response exceeds 4 MiB", "agent_error")
	}
	var decoded codexHelperResponsesResponse
	if err := json.Unmarshal(body, &decoded); err != nil {
		return codexHelperFailedResult("codex helper response is malformed", "agent_error")
	}
	if codexHelperJSONPresent(decoded.Tools) || codexHelperJSONPresent(decoded.ToolCalls) {
		return codexHelperFailedResult("codex helper provider returned tool calls", "agent_error")
	}
	if codexHelperJSONPresent(decoded.Error) {
		return codexHelperFailedResult("codex helper provider returned an error", "agent_error")
	}
	if decoded.Status != "completed" {
		return codexHelperFailedResult("codex helper response did not complete", "agent_error")
	}
	var output strings.Builder
	for _, item := range decoded.Output {
		switch item.Type {
		case "reasoning":
			continue
		case "message":
			if item.Role != "" && item.Role != "assistant" {
				return codexHelperFailedResult("codex helper response contained an invalid message", "agent_error")
			}
			if item.Status != "" && item.Status != "completed" {
				return codexHelperFailedResult("codex helper response contained an incomplete message", "agent_error")
			}
			for _, content := range item.Content {
				switch content.Type {
				case "output_text":
					output.WriteString(content.Text)
				case "refusal":
					continue
				default:
					return codexHelperFailedResult("codex helper response contained unsupported content", "agent_error")
				}
			}
		default:
			return codexHelperFailedResult("codex helper response contained an unsupported output item", "agent_error")
		}
	}
	return Result{
		Status: StatusCompleted,
		Output: codexBoundedText(output.String(), codexMessageMaxBytes),
	}
}

func codexHelperHTTPStatusResult(statusCode int) Result {
	reason := "agent_error"
	switch {
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		reason = "provider_auth"
	case statusCode == http.StatusTooManyRequests:
		reason = "provider_quota"
	case statusCode == http.StatusRequestTimeout || statusCode >= http.StatusInternalServerError:
		reason = "provider_network"
	}
	return Result{
		Status:        StatusFailed,
		Error:         fmt.Sprintf("codex helper HTTP %d", statusCode),
		FailureReason: reason,
	}
}

func codexHelperTransportResult(ctx context.Context, err error) Result {
	ctxErr := ctx.Err()
	if errors.Is(ctxErr, context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
		return Result{Status: StatusTimeout, Error: "codex helper timed out", FailureReason: "timeout"}
	}
	if errors.Is(ctxErr, context.Canceled) || errors.Is(err, context.Canceled) {
		return Result{Status: StatusAborted, Error: "codex helper cancelled"}
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return Result{Status: StatusTimeout, Error: "codex helper timed out", FailureReason: "timeout"}
	}
	return codexHelperFailedResult("codex helper provider network request failed", "provider_network")
}

func codexHelperFailedResult(message, reason string) Result {
	return Result{
		Status:        StatusFailed,
		Error:         codexBoundedText(message, codexErrorMaxBytes),
		FailureReason: reason,
	}
}
