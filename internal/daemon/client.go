// HTTP client for the daemon API.
//
// Adapted from Multica (https://github.com/multica-ai/multica),
// internal/daemon/client.go, Copyright Index Labs (Hong Kong) Limited.
package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"nontica/internal/protocol"
	"nontica/internal/version"
)

const (
	clientPlatform     = "nontica"
	clientCapabilities = "rpc-v1"

	defaultHTTPTimeout = 30 * time.Second
	messageHTTPTimeout = 5 * time.Second
)

// ErrUpgradeRequired is the sentinel the server's version gate (426 Upgrade
// Required, 12-09-release-version-foundation) maps to. Callers match it with
// errors.Is / errors.As(*upgradeRequiredError) to wait for an upgrade instead
// of retrying or exiting (R4): 426 is permanent — retrying the same request
// cannot succeed — so postJSONRetry already returns it immediately.
var ErrUpgradeRequired = errors.New("daemon upgrade required")

// upgradeRequiredError carries what the server told us about the version
// floor. Version is the server's minimum (X-Nontica-Min-Daemon-Version header;
// "unknown" when the header is missing); Message is the server's error text
// (or the raw body if it was not JSON); RetryAfter defaults to 60s.
type upgradeRequiredError struct {
	Version    string
	Message    string
	RetryAfter time.Duration
}

func (e *upgradeRequiredError) Error() string {
	return "server requires daemon >= " + e.Version + ": " + e.Message
}

func (e *upgradeRequiredError) Unwrap() error { return ErrUpgradeRequired }

// ErrStaleClaim means the task was reclaimed by another daemon after this one
// claimed it. The daemon must drop the task instead of running it twice.
var ErrStaleClaim = errors.New("task claim is stale")

// ErrCancelRequested means the task was cancelled before this daemon could
// start it. The daemon acknowledges the cancellation instead of launching the
// agent.
var ErrCancelRequested = errors.New("task cancel requested")

// requestError is returned for every non-2xx response and for transport
// failures. StatusCode is zero for transport failures.
type requestError struct {
	Method     string
	Path       string
	StatusCode int
	Body       string
	Err        error
}

func (e *requestError) Error() string {
	if e.Err != nil && e.StatusCode == 0 {
		return fmt.Sprintf("%s %s: %v", e.Method, e.Path, e.Err)
	}
	return fmt.Sprintf("%s %s returned %d: %s", e.Method, e.Path, e.StatusCode, e.Body)
}

func (e *requestError) Unwrap() error { return e.Err }

// IsPermanent reports whether retrying the same request cannot succeed without
// an external change (bad request, forbidden, unauthorized, ...). 408 and 429
// stay retryable.
func IsPermanent(err error) bool {
	// 426 走的是专用错误类型（doJSON 在通用分支之前返回），它同样不可重试：
	// 版本闸门只有升级 daemon（外部变化）才会放开。没有这条，postJSONRetry
	// 会把它当 retryable 做 3 次快速重试，违反 R4.3。
	var up *upgradeRequiredError
	if errors.As(err, &up) {
		return true
	}
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	if reqErr.StatusCode < 400 || reqErr.StatusCode >= 500 {
		return false
	}
	return reqErr.StatusCode != http.StatusRequestTimeout &&
		reqErr.StatusCode != http.StatusTooManyRequests
}

func isRetryable(err error) bool {
	return err != nil && !IsPermanent(err)
}

// isTaskNotFoundError matches the server's deleted-task response (404 +
// "task not found" body). A generic 404 from a proxy or an older server stays
// retryable.
func isTaskNotFoundError(err error) bool {
	var reqErr *requestError
	if !errors.As(err, &reqErr) {
		return false
	}
	return reqErr.StatusCode == http.StatusNotFound &&
		strings.Contains(strings.ToLower(reqErr.Body), "task not found")
}

// Client speaks the daemon HTTP API.
type Client struct {
	baseURL    string
	token      string
	daemonID   string
	httpClient *http.Client
}

// NewClient builds a daemon API client. A nil httpClient gets a 30s timeout.
func NewClient(cfg Config, daemonID string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultHTTPTimeout}
	}
	return &Client{
		baseURL:    strings.TrimRight(cfg.ServerURL, "/"),
		token:      cfg.DaemonToken,
		daemonID:   daemonID,
		httpClient: httpClient,
	}
}

// Token exposes the bearer token for the WebSocket handshake.
func (c *Client) Token() string { return c.token }

// DaemonID exposes the machine id used for claim scoping.
func (c *Client) DaemonID() string { return c.daemonID }

// Register upserts this daemon's runtimes.
func (c *Client) Register(ctx context.Context, req protocol.DaemonRegisterRequest) (*protocol.DaemonRegisterResponse, error) {
	var out protocol.DaemonRegisterResponse
	if err := c.postJSON(ctx, "/api/daemon/register", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Heartbeat refreshes last_seen_at and returns pending cancellation ids.
// models is the runtime's model list, sent only when it changed since the
// last accepted heartbeat (nil = unchanged).
func (c *Client) Heartbeat(ctx context.Context, runtimeID string, models []protocol.RuntimeModel) (*protocol.DaemonHeartbeatAckPayload, error) {
	var out protocol.DaemonHeartbeatAckPayload
	err := c.postJSON(ctx, "/api/daemon/heartbeat",
		protocol.DaemonHeartbeatRequestPayload{RuntimeID: runtimeID, Models: models, ModelsChanged: models != nil && len(models) == 0}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// ClaimTasks claims up to maxTasks queued tasks across runtimeIDs.
func (c *Client) ClaimTasks(ctx context.Context, runtimeIDs []string, maxTasks int) (*protocol.ClaimTasksResponse, error) {
	return c.claimTasks(ctx, runtimeIDs, maxTasks, nil)
}

func (c *Client) claimTasks(ctx context.Context, runtimeIDs []string, maxTasks int, capabilities []string) (*protocol.ClaimTasksResponse, error) {
	var out protocol.ClaimTasksResponse
	err := c.postJSONRetry(ctx, "/api/daemon/tasks/claim", protocol.ClaimTasksRequest{
		Capabilities: capabilities,
		DaemonID:     c.daemonID,
		RuntimeIDs:   runtimeIDs,
		MaxTasks:     maxTasks,
	}, &out)
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// RecoverOrphans fails tasks still bound to runtimeID that a previous daemon
// process left in flight, and returns how many were recovered.
func (c *Client) RecoverOrphans(ctx context.Context, runtimeID string) (int, error) {
	var out protocol.RecoverOrphansResponse
	err := c.postJSON(ctx, "/api/daemon/runtimes/"+url.PathEscape(runtimeID)+"/recover-orphans",
		protocol.RecoverOrphansRequest{DaemonID: c.daemonID}, &out)
	if err != nil {
		return 0, err
	}
	return out.Recovered, nil
}

// GetTaskStatus returns the authoritative cancellation view of a task.
func (c *Client) GetTaskStatus(ctx context.Context, taskID string) (*protocol.TaskStatusResponse, error) {
	var out protocol.TaskStatusResponse
	if err := c.getJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/status", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FollowupContext fetches the server-rendered excerpt that feeds the one-off
// follow-up generation of a completed conversation turn. 404 / 409 mean the
// task is unknown, not a conversation turn or not completed: the caller
// skips the run (design §10).
func (c *Client) FollowupContext(ctx context.Context, taskID string) (*protocol.FollowupContextResponse, error) {
	var out protocol.FollowupContextResponse
	if err := c.getJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/followup_context", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReportFollowupSuggestions stores the suggestions generated for one completed
// conversation turn. It deliberately has no retry: a lost report only means
// the UI skeleton times out, a 409 (turn no longer completed) and a 404
// (old server without the endpoint) are dead ends by design.
func (c *Client) ReportFollowupSuggestions(ctx context.Context, taskID string, req protocol.ReportFollowupSuggestionsRequest) error {
	return c.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/followup_suggestions", req, nil)
}

// ReportConversationTitle stores the model-generated title of one completed
// first turn (12-11 §3.3). Like the follow-up report it has no retry: 404 (an
// old server without the endpoint) and 409 (the title is no longer pending —
// a human renamed it, or it was already generated) are dead ends by design.
func (c *Client) ReportConversationTitle(ctx context.Context, taskID, title string) error {
	return c.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/conversation_title",
		protocol.ReportConversationTitleRequest{Title: title}, nil)
}

// StartTask acknowledges a claim. A 409 means the claim generation is stale.
func (c *Client) StartTask(ctx context.Context, taskID, runtimeID, dispatchedAt string) error {
	err := c.postJSONRetry(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/start",
		protocol.StartTaskRequest{RuntimeID: runtimeID, DispatchedAt: dispatchedAt}, nil)
	if err == nil {
		return nil
	}
	var reqErr *requestError
	if errors.As(err, &reqErr) && reqErr.StatusCode == http.StatusConflict {
		if strings.Contains(strings.ToLower(reqErr.Body), "cancel requested") {
			return ErrCancelRequested
		}
		return ErrStaleClaim
	}
	return err
}

// ReportTaskMessages uploads one transcript batch. It deliberately has no
// retry: the batch timer owns the cadence and a slow endpoint must not build a
// goroutine backlog. Idempotency keys make a later batch replay safe.
func (c *Client) ReportTaskMessages(ctx context.Context, taskID string, messages []protocol.TaskMessage) error {
	if len(messages) == 0 {
		return nil
	}
	return c.postJSONTimeout(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/messages",
		protocol.ReportTaskMessagesRequest{Messages: messages}, nil, messageHTTPTimeout)
}

// ReportRuntimeCommands forwards the pi command catalog the daemon probed for
// one (agent, project) configuration (12-13-composer-slash-commands).
// Best-effort by contract: the catalog only fills the composer's
// slash-command menu, so an older server answering 404 or a network blip is
// dropped by the caller — it never enters the terminal-report outbox and never
// affects a task.
func (c *Client) ReportRuntimeCommands(ctx context.Context, req protocol.ReportRuntimeCommandsRequest) error {
	return c.postJSONTimeout(ctx, "/api/daemon/runtime-commands", req, nil, messageHTTPTimeout)
}

// ReportTaskContextUsage forwards one context-window sample for the task's pi
// session (12-13-context-usage-ring). Best-effort by contract: an older server
// answers 404 and a blip fails, and both are dropped by the caller — the sample
// only decorates the composer ring, so it must never enter the terminal-report
// outbox or affect a run's verdict.
func (c *Client) ReportTaskContextUsage(ctx context.Context, taskID string, req protocol.ReportTaskContextUsageRequest) error {
	return c.postJSONTimeout(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/context_usage", req, nil, messageHTTPTimeout)
}

// ClaimSupplements claims pending steering messages for a task.
func (c *Client) ClaimSupplements(ctx context.Context, taskID string) ([]protocol.Supplement, error) {
	var out protocol.SupplementsResponse
	err := c.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/supplements/claim", nil, &out)
	if err != nil {
		return nil, err
	}
	return out.Supplements, nil
}

// AckSupplement reports whether a steering message reached the live agent.
func (c *Client) AckSupplement(ctx context.Context, taskID, supplementID, status string) error {
	// Retry just the acknowledgement. Replaying the steer would send
	// the same user message to the running model twice.
	return c.postJSONRetry(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/supplements/"+
		url.PathEscape(supplementID)+"/ack", protocol.AckSupplementRequest{Status: status}, nil)
}

// ReportCodexThread checkpoints one persisted thread reference/state under a
// live claim (Codex 3/7). It is a bounded control-plane write: postJSONRetry
// caps the attempts and the caller supplies a bounded context. No local
// rollout path or credential crosses the daemon boundary.
func (c *Client) ReportCodexThread(ctx context.Context, taskID string, req protocol.CodexThreadRequest) error {
	return c.postJSONRetry(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/codex-thread", req, nil)
}

// CompleteTask reports a successful run.
func (c *Client) CompleteTask(ctx context.Context, taskID string, req protocol.TaskCompleteRequest) error {
	return c.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/complete", req, nil)
}

// FailTask reports a failed run.
func (c *Client) FailTask(ctx context.Context, taskID string, req protocol.TaskFailRequest) error {
	return c.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/fail", req, nil)
}

// AckCancelled confirms that a cancelled task's process group is gone.
func (c *Client) AckCancelled(ctx context.Context, taskID string, req protocol.TaskCancelAckRequest) error {
	return c.postJSON(ctx, "/api/daemon/tasks/"+url.PathEscape(taskID)+"/cancel-ack", req, nil)
}

func (c *Client) postJSON(ctx context.Context, path string, body, out any) error {
	return c.doJSON(ctx, http.MethodPost, path, body, out, 0)
}

func (c *Client) postJSONTimeout(ctx context.Context, path string, body, out any, timeout time.Duration) error {
	return c.doJSON(ctx, http.MethodPost, path, body, out, timeout)
}

// postJSONRetry retries transient failures. Used for the small control-plane
// calls where a single blip should not stall a claim cycle.
func (c *Client) postJSONRetry(ctx context.Context, path string, body, out any) error {
	var lastErr error
	delay := 500 * time.Millisecond
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := sleepWithContext(ctx, delay); err != nil {
				return lastErr
			}
			delay *= 2
		}
		lastErr = c.doJSON(ctx, http.MethodPost, path, body, out, 0)
		if lastErr == nil || !isRetryable(lastErr) {
			return lastErr
		}
	}
	return lastErr
}

func (c *Client) getJSON(ctx context.Context, path string, out any) error {
	return c.doJSON(ctx, http.MethodGet, path, nil, out, 0)
}

func (c *Client) doJSON(ctx context.Context, method, path string, body, out any, timeout time.Duration) error {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode %s %s: %w", method, path, err)
		}
		reader = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return fmt.Errorf("build %s %s: %w", method, path, err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.applyHeaders(req)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &requestError{Method: method, Path: path, Err: err}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUpgradeRequired {
		// 版本闸门 426（R4.1）：先读 body 再构造专用错误。所有请求都汇于 doJSON，
		// 所以 register / claim / heartbeat 的 426 都从这里出去。
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return newUpgradeRequiredError(resp, strings.TrimSpace(string(data)))
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return &requestError{
			Method:     method,
			Path:       path,
			StatusCode: resp.StatusCode,
			Body:       strings.TrimSpace(string(data)),
		}
	}
	if out == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("decode %s %s: %w", method, path, err)
	}
	return nil
}

// applyHeaders sets the shared daemon identity headers on every request.
func (c *Client) applyHeaders(req *http.Request) {
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	req.Header.Set("X-Client-Platform", clientPlatform)
	// 真实构建版本（R2.1）：ldflags 注入 internal/version，dev 构建仍是 "dev"。
	req.Header.Set("X-Client-Version", version.Version)
	req.Header.Set("X-Client-OS", normalizeGOOS(runtime.GOOS))
	req.Header.Set("X-Client-Capabilities", clientCapabilities)
}

// newUpgradeRequiredError builds the 426 error from the response: the floor
// comes from the X-Nontica-Min-Daemon-Version header (the body is prose), the
// message from the body's error field (falling back to the raw body), and the
// retry delay from Retry-After seconds (defaulting to 60s).
func newUpgradeRequiredError(resp *http.Response, body string) error {
	up := &upgradeRequiredError{
		Version:    resp.Header.Get("X-Nontica-Min-Daemon-Version"),
		Message:    body,
		RetryAfter: 60 * time.Second,
	}
	if up.Version == "" {
		up.Version = "unknown"
	}
	var parsed struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err == nil && parsed.Error != "" {
		up.Message = parsed.Error
	}
	if secs, err := strconv.Atoi(strings.TrimSpace(resp.Header.Get("Retry-After"))); err == nil && secs > 0 {
		up.RetryAfter = time.Duration(secs) * time.Second
	}
	return up
}

func normalizeGOOS(goos string) string {
	if goos == "" {
		return "unknown"
	}
	return strings.ToLower(goos)
}

// homeDir is shared by the daemon and CLI for ~/.nontica paths.
func homeDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return home, nil
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
