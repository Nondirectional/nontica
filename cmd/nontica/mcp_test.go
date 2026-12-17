package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const (
	cliTestRunKey     = "{{SECRET_h4zd8b06}}"
	cliTestGlobalEnv  = "{{SECRET_9m5s8x7q}}"
	cliTestToolMarker = "request-only-marker"
	mcpHelperEnv      = "NONTICA_TEST_MCP_HELPER"
)

type cliMCPResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func isolateCLIHome(t *testing.T) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
}

func executeCLI(t *testing.T, args []string, stdin string) (string, string, error) {
	t.Helper()
	root := newRootCmd()
	var stdout, stderr bytes.Buffer
	root.SetArgs(args)
	root.SetIn(strings.NewReader(stdin))
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	err := root.ExecuteContext(context.Background())
	return stdout.String(), stderr.String(), err
}

func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv(mcpHelperEnv) != "1" {
		return
	}
	defer os.Exit(0)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	root := newRootCmd()
	root.SetArgs([]string{"mcp"})
	if err := root.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, "mcp helper:", err)
		os.Exit(1)
	}
}

func decodeCLIResponses(t *testing.T, raw string) map[string]cliMCPResponse {
	t.Helper()
	responses := make(map[string]cliMCPResponse)
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var response cliMCPResponse
		if err := json.Unmarshal([]byte(line), &response); err != nil {
			t.Fatalf("decode response %q: %v", line, err)
		}
		if response.JSONRPC != "2.0" {
			t.Fatalf("response jsonrpc = %q, want 2.0", response.JSONRPC)
		}
		key := string(bytes.TrimSpace(response.ID))
		if _, exists := responses[key]; exists {
			t.Fatalf("duplicate response id %s", key)
		}
		responses[key] = response
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan responses: %v", err)
	}
	return responses
}

func TestRootRegistersMCPCommand(t *testing.T) {
	isolateCLIHome(t)
	root := newRootCmd()
	cmd, remaining, err := root.Find([]string{"mcp"})
	if err != nil {
		t.Fatalf("Find mcp: %v", err)
	}
	if cmd == nil || cmd.Name() != "mcp" || cmd.Parent() != root {
		t.Fatalf("found command = %#v, want root mcp command", cmd)
	}
	if len(remaining) != 0 {
		t.Fatalf("remaining args = %v, want none", remaining)
	}
	if cmd.Use != "mcp" {
		t.Fatalf("mcp Use = %q, want %q", cmd.Use, "mcp")
	}
}

func TestMCPCommandNegotiatesAndForwardsLoopback(t *testing.T) {
	isolateCLIHome(t)
	const proxySecret = "proxy-body-secret"
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		http.Error(writer, proxySecret, http.StatusInternalServerError)
	}))
	t.Cleanup(proxy.Close)

	var receivedMu sync.Mutex
	var received []string
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		upstreamHits.Add(1)
		if request.Method != http.MethodPost || request.URL.Path != "/mcp" {
			t.Errorf("upstream request = %s %s, want POST /mcp", request.Method, request.URL)
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		if got := request.Header.Get("Authorization"); got != "Bearer "+cliTestRunKey {
			t.Errorf("Authorization = %q, want per-run bearer key", got)
			http.Error(writer, "unauthorized", http.StatusUnauthorized)
			return
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Errorf("read upstream body: %v", err)
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		receivedMu.Lock()
		received = append(received, string(body))
		receivedMu.Unlock()

		var forwarded struct {
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(body, &forwarded); err != nil {
			t.Errorf("decode upstream body %q: %v", body, err)
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		switch forwarded.Method {
		case "tools/list":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"tools": []any{map[string]any{
					"name":        "nontica_api",
					"description": "Shared nontica tools",
					"inputSchema": map[string]any{"type": "object"},
				}},
			})
		case "tools/call":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"content": []any{map[string]any{"type": "text", "text": "scope refused"}},
				"isError": true,
			})
		default:
			t.Errorf("unexpected forwarded method %q", forwarded.Method)
			http.Error(writer, "bad method", http.StatusBadRequest)
		}
	}))
	t.Cleanup(upstream.Close)

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("ALL_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")
	t.Setenv("NONTICA_SERVER_URL", proxy.URL)
	t.Setenv("NONTICA_DAEMON_TOKEN", cliTestGlobalEnv)
	t.Setenv("NONTICA_WORKSPACE", cliTestGlobalEnv)
	t.Setenv("NONTICA_RUN_MCP_URL", upstream.URL+"/mcp")
	t.Setenv("NONTICA_RUN_MCP_KEY", cliTestRunKey)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"pi","version":"1.10.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"p","method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":null}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"nontica_api","arguments":{"action":"list_projects","marker":"` + cliTestToolMarker + `"}}}`,
	}, "\n") + "\n"
	stdout, stderr, err := executeCLI(t, []string{"mcp"}, input)
	if err != nil {
		t.Fatalf("execute nontica mcp: %v", err)
	}
	if stderr != "" {
		t.Fatalf("stderr = %q, want empty", stderr)
	}
	for _, leaked := range []string{cliTestRunKey, cliTestGlobalEnv, proxy.URL, proxySecret} {
		if strings.Contains(stdout, leaked) {
			t.Fatalf("stdout leaked %q:\n%s", leaked, stdout)
		}
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy hits = %d, want 0", proxyHits.Load())
	}
	if upstreamHits.Load() != 3 {
		t.Fatalf("upstream hits = %d, want 3", upstreamHits.Load())
	}

	responses := decodeCLIResponses(t, stdout)
	if len(responses) != 5 {
		t.Fatalf("response count = %d, want 5:\n%s", len(responses), stdout)
	}
	var initialize struct {
		ProtocolVersion string                     `json:"protocolVersion"`
		Capabilities    map[string]json.RawMessage `json:"capabilities"`
	}
	if err := json.Unmarshal(responses["1"].Result, &initialize); err != nil {
		t.Fatalf("decode initialize result: %v", err)
	}
	if initialize.ProtocolVersion != "2025-11-25" {
		t.Fatalf("protocolVersion = %q, want 2025-11-25", initialize.ProtocolVersion)
	}
	if _, ok := initialize.Capabilities["tools"]; !ok {
		t.Fatalf("initialize capabilities = %v, want tools", initialize.Capabilities)
	}
	if ping := responses[`"p"`]; ping.Error != nil || string(bytes.TrimSpace(ping.Result)) != "{}" {
		t.Fatalf("ping response = %+v", ping)
	}
	for _, id := range []string{"2", "3"} {
		var list struct {
			Tools []map[string]any `json:"tools"`
		}
		if err := json.Unmarshal(responses[id].Result, &list); err != nil {
			t.Fatalf("decode tools/list %s: %v", id, err)
		}
		if len(list.Tools) != 1 || list.Tools[0]["name"] != "nontica_api" {
			t.Fatalf("tools/list %s result = %+v", id, list)
		}
	}
	var call struct {
		Content []map[string]any `json:"content"`
		IsError bool             `json:"isError"`
	}
	if err := json.Unmarshal(responses["4"].Result, &call); err != nil {
		t.Fatalf("decode tools/call result: %v", err)
	}
	if !call.IsError || len(call.Content) != 1 || call.Content[0]["text"] != "scope refused" {
		t.Fatalf("tools/call result = %+v, want preserved tool error result", call)
	}

	receivedMu.Lock()
	gotBodies := append([]string(nil), received...)
	receivedMu.Unlock()
	counts := make(map[string]int, len(gotBodies))
	for _, body := range gotBodies {
		counts[body]++
	}
	wantBodies := map[string]int{
		`{"method":"tools/list","params":{}}`: 2,
		`{"method":"tools/call","params":{"name":"nontica_api","arguments":{"action":"list_projects","marker":"` + cliTestToolMarker + `"}}}`: 1,
	}
	if len(counts) != len(wantBodies) {
		t.Fatalf("forwarded bodies = %#v, want %#v", counts, wantBodies)
	}
	for body, wantCount := range wantBodies {
		if counts[body] != wantCount {
			t.Fatalf("forwarded body %s count = %d, want %d", body, counts[body], wantCount)
		}
	}
}

func TestMCPCommandRejectsInvalidRunBridgeConfig(t *testing.T) {
	isolateCLIHome(t)
	var serverHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		serverHits.Add(1)
		_ = json.NewEncoder(writer).Encode(map[string]any{"tools": []any{}})
	}))
	t.Cleanup(upstream.Close)
	validURL := upstream.URL + "/mcp"

	testCases := []struct {
		name string
		url  string
		key  string
		want string
	}{
		{name: "missing url", url: "", key: cliTestRunKey, want: "NONTICA_RUN_MCP_URL is required"},
		{name: "non-loopback url", url: "http://example.com:43123/mcp", key: cliTestRunKey, want: "NONTICA_RUN_MCP_URL must be http://127.0.0.1:<port>/mcp"},
		{name: "missing port", url: "http://127.0.0.1/mcp", key: cliTestRunKey, want: "NONTICA_RUN_MCP_URL must be http://127.0.0.1:<port>/mcp"},
		{name: "wrong path", url: upstream.URL + "/not-mcp", key: cliTestRunKey, want: "NONTICA_RUN_MCP_URL must be http://127.0.0.1:<port>/mcp"},
		{name: "missing key", url: validURL, key: "", want: "NONTICA_RUN_MCP_KEY is required"},
		{name: "control char in key", url: validURL, key: "line1\nline2", want: "NONTICA_RUN_MCP_KEY is invalid"},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv("NONTICA_RUN_MCP_URL", testCase.url)
			t.Setenv("NONTICA_RUN_MCP_KEY", testCase.key)
			t.Setenv("NONTICA_DAEMON_TOKEN", cliTestGlobalEnv)

			stdout, stderr, err := executeCLI(t, []string{"mcp"},
				`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
			if err == nil || err.Error() != testCase.want {
				t.Fatalf("error = %v, want %q", err, testCase.want)
			}
			if stdout != "" || stderr != "" {
				t.Fatalf("output = %q, stderr = %q, want both empty", stdout, stderr)
			}
			if testCase.url != "" && strings.Contains(err.Error(), testCase.url) {
				t.Fatalf("error echoed raw url: %v", err)
			}
			if testCase.key != "" && strings.Contains(err.Error(), testCase.key) {
				t.Fatalf("error echoed run key: %v", err)
			}
			if strings.Contains(err.Error(), cliTestGlobalEnv) {
				t.Fatalf("error echoed global credential: %v", err)
			}
			if serverHits.Load() != 0 {
				t.Fatalf("invalid config reached upstream %d times", serverHits.Load())
			}
		})
	}

	t.Run("extra argument", func(t *testing.T) {
		t.Setenv("NONTICA_RUN_MCP_URL", validURL)
		t.Setenv("NONTICA_RUN_MCP_KEY", cliTestRunKey)
		stdout, stderr, err := executeCLI(t, []string{"mcp", "extra"}, "")
		if err == nil || !strings.Contains(err.Error(), `unknown command "extra"`) {
			t.Fatalf("error = %v, want no-args error", err)
		}
		if stdout != "" || stderr != "" {
			t.Fatalf("output = %q, stderr = %q, want both empty", stdout, stderr)
		}
		if serverHits.Load() != 0 {
			t.Fatalf("extra argument reached upstream %d times", serverHits.Load())
		}
	})
}

func TestMCPCommandSIGTERMExitsWithBlockedStdout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("SIGTERM is not deliverable to child processes on Windows")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("resolve test executable: %v", err)
	}
	home := t.TempDir()
	cmd := exec.Command(exe, "-test.run=^TestMCPHelperProcess$")
	cmd.Env = []string{
		"HOME=" + home,
		"USERPROFILE=" + home,
		"PATH=" + os.Getenv("PATH"),
		"GORACE=atexit_sleep_ms=0",
		mcpHelperEnv + "=1",
		"NONTICA_RUN_MCP_URL=http://127.0.0.1:1/mcp",
		"NONTICA_RUN_MCP_KEY=" + cliTestRunKey,
	}
	// Keep stdout open and unread so the child's inherited blocking pipe fills.
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatalf("create stdout pipe: %v", err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatalf("create stdin pipe: %v", err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start MCP helper: %v", err)
	}

	waitDone := make(chan struct{})
	var waitErr error
	go func() {
		waitErr = cmd.Wait()
		close(waitDone)
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = cmd.Process.Kill()
		<-waitDone
	})

	chunk := bytes.Repeat([]byte(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), 64)
	progress := make(chan int, 1)
	writerDone := make(chan error, 1)
	go func() {
		for index := 1; index <= 4096; index++ {
			if _, writeErr := stdin.Write(chunk); writeErr != nil {
				writerDone <- writeErr
				return
			}
			select {
			case progress <- index:
			default:
			}
		}
		writerDone <- nil
	}()

	quiet := time.NewTimer(5 * time.Second)
	defer quiet.Stop()
	accepted := 0
waitForBackpressure:
	for {
		select {
		case count := <-progress:
			accepted = count
			if !quiet.Stop() {
				select {
				case <-quiet.C:
				default:
				}
			}
			quiet.Reset(500 * time.Millisecond)
		case writerErr := <-writerDone:
			t.Fatalf("ping writer finished before backpressure (chunks=%d, err=%v)", accepted, writerErr)
		case <-waitDone:
			t.Fatalf("MCP helper exited before SIGTERM: %v, stderr=%q", waitErr, stderr.String())
		case <-quiet.C:
			if accepted == 0 {
				t.Fatal("MCP helper accepted no ping input")
			}
			break waitForBackpressure
		}
	}
	select {
	case <-waitDone:
		t.Fatalf("MCP helper exited before SIGTERM: %v, stderr=%q", waitErr, stderr.String())
	default:
	}

	start := time.Now()
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM to MCP helper: %v", err)
	}
	select {
	case <-waitDone:
		if elapsed := time.Since(start); elapsed > 2*time.Second {
			t.Fatalf("MCP helper took %v to exit after SIGTERM", elapsed)
		}
		if waitErr != nil {
			t.Fatalf("MCP helper exited with error after SIGTERM: %v, stderr=%q", waitErr, stderr.String())
		}
	case <-time.After(2 * time.Second):
		_ = cmd.Process.Kill()
		<-waitDone
		t.Fatalf("MCP helper did not exit within 2s of SIGTERM, stderr=%q", stderr.String())
	}
}
