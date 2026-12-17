package runmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const testRunKey = "run-key-test-9f4c2a"

type testRPCResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

func decodeResponses(t *testing.T, raw string) []testRPCResponse {
	t.Helper()
	var responses []testRPCResponse
	scanner := bufio.NewScanner(strings.NewReader(raw))
	scanner.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var response testRPCResponse
		if unmarshalErr := json.Unmarshal([]byte(line), &response); unmarshalErr != nil {
			t.Fatalf("response line is not JSON: %q: %v", line, unmarshalErr)
		}
		if response.JSONRPC != "2.0" {
			t.Fatalf("response jsonrpc = %q, want 2.0", response.JSONRPC)
		}
		responses = append(responses, response)
	}
	if scanErr := scanner.Err(); scanErr != nil {
		t.Fatalf("scan responses: %v", scanErr)
	}
	return responses
}

func indexResponses(t *testing.T, responses []testRPCResponse) map[string]testRPCResponse {
	t.Helper()
	indexed := make(map[string]testRPCResponse, len(responses))
	for _, response := range responses {
		key := string(bytes.TrimSpace(response.ID))
		if _, exists := indexed[key]; exists {
			t.Fatalf("duplicate response id %s", key)
		}
		indexed[key] = response
	}
	return indexed
}

func runServe(t *testing.T, cfg Config, input string) (string, error) {
	t.Helper()
	var output bytes.Buffer
	serveErr := Serve(context.Background(), strings.NewReader(input), &output, cfg)
	return output.String(), serveErr
}

func writeJSONLine(t *testing.T, writer io.Writer, value any) {
	t.Helper()
	data, marshalErr := json.Marshal(value)
	if marshalErr != nil {
		t.Fatalf("marshal JSON line: %v", marshalErr)
	}
	data = append(data, '\n')
	if _, writeErr := writer.Write(data); writeErr != nil {
		t.Fatalf("write JSON line: %v", writeErr)
	}
}

func waitSignal(t *testing.T, signal <-chan struct{}, label string) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(2 * time.Second):
		t.Fatalf("timed out waiting for %s", label)
	}
}

type blockingWriteCloser struct {
	writer    *io.PipeWriter
	started   chan struct{}
	startOnce sync.Once
	closed    atomic.Int32
}

func newBlockingOutput(t *testing.T) *blockingWriteCloser {
	t.Helper()
	reader, writer := io.Pipe()
	output := &blockingWriteCloser{
		writer:  writer,
		started: make(chan struct{}),
	}
	t.Cleanup(func() {
		_ = writer.Close()
		_ = reader.Close()
	})
	return output
}

func (w *blockingWriteCloser) Write(data []byte) (int, error) {
	w.startOnce.Do(func() { close(w.started) })
	return w.writer.Write(data)
}

func (w *blockingWriteCloser) Close() error {
	w.closed.Add(1)
	return w.writer.Close()
}

type deadlineBlockingWriter struct {
	started     chan struct{}
	unblock     chan struct{}
	startOnce   sync.Once
	unblockOnce sync.Once
	deadlineSet atomic.Bool
}

func newDeadlineBlockingWriter(t *testing.T) *deadlineBlockingWriter {
	t.Helper()
	output := &deadlineBlockingWriter{
		started: make(chan struct{}),
		unblock: make(chan struct{}),
	}
	t.Cleanup(output.release)
	return output
}

func (w *deadlineBlockingWriter) Write([]byte) (int, error) {
	w.startOnce.Do(func() { close(w.started) })
	<-w.unblock
	return 0, context.DeadlineExceeded
}

func (w *deadlineBlockingWriter) SetWriteDeadline(time.Time) error {
	w.deadlineSet.Store(true)
	w.release()
	return nil
}

func (w *deadlineBlockingWriter) release() {
	w.unblockOnce.Do(func() { close(w.unblock) })
}

type closableBuffer struct {
	bytes.Buffer
	closed atomic.Bool
}

func (b *closableBuffer) Close() error {
	b.closed.Store(true)
	return nil
}

type cancellationProbe struct {
	started     chan struct{}
	canceled    chan struct{}
	release     chan struct{}
	startOnce   sync.Once
	cancelOnce  sync.Once
	releaseOnce sync.Once
}

// newCancellationServer drains the request body before waiting so net/http's
// server read loop can observe the client closing the connection. Release and
// a bounded wait keep test cleanup from hanging if cancellation regresses.
func newCancellationServer(t *testing.T) (*httptest.Server, *cancellationProbe) {
	t.Helper()
	probe := &cancellationProbe{
		started:  make(chan struct{}),
		canceled: make(chan struct{}),
		release:  make(chan struct{}),
	}
	upstream := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		probe.startOnce.Do(func() { close(probe.started) })
		timer := time.NewTimer(10 * time.Second)
		defer timer.Stop()
		select {
		case <-request.Context().Done():
			probe.cancelOnce.Do(func() { close(probe.canceled) })
		case <-probe.release:
		case <-timer.C:
		}
	}))
	// Cleanups run in reverse order: release any handler waiting on the
	// connection before httptest.Server.Close waits for handlers to return.
	t.Cleanup(upstream.Close)
	t.Cleanup(func() {
		probe.releaseOnce.Do(func() { close(probe.release) })
	})
	return upstream, probe
}

func nextResponse(t *testing.T, responses <-chan testRPCResponse) testRPCResponse {
	t.Helper()
	select {
	case response, ok := <-responses:
		if !ok {
			t.Fatal("response stream closed")
		}
		return response
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for JSON-RPC response")
		return testRPCResponse{}
	}
}

func assertAbsent(t *testing.T, output string, values ...string) {
	t.Helper()
	for _, value := range values {
		if value != "" && strings.Contains(output, value) {
			t.Errorf("output leaked %q:\n%s", value, output)
		}
	}
}

func TestConfigFromEnvAndValidation(t *testing.T) {
	t.Run("valid loopback config", func(t *testing.T) {
		t.Setenv(EnvURL, "http://127.0.0.1:43123/mcp")
		t.Setenv(EnvKey, testRunKey)

		cfg, err := ConfigFromEnv()
		if err != nil {
			t.Fatalf("ConfigFromEnv: %v", err)
		}
		if cfg.URL != "http://127.0.0.1:43123/mcp" || cfg.Key != testRunKey {
			t.Fatalf("ConfigFromEnv = %+v", cfg)
		}
		if _, timeout, validateErr := validateConfig(cfg); validateErr != nil || timeout != DefaultRequestTimeout {
			t.Fatalf("validateConfig timeout = %v, err = %v", timeout, validateErr)
		}
	})

	badConfigs := []struct {
		name string
		url  string
		key  string
		want string
	}{
		{name: "missing url", url: "", key: testRunKey, want: errURLRequired.Error()},
		{name: "hostname", url: "http://localhost:1234/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "other ipv4 loopback", url: "http://127.0.0.2:1234/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "ipv6 loopback", url: "http://[::1]:1234/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "https", url: "https://127.0.0.1:1234/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "missing port", url: "http://127.0.0.1/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "zero port", url: "http://127.0.0.1:0/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "large port", url: "http://127.0.0.1:65536/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "wrong path", url: "http://127.0.0.1:1234/other", key: testRunKey, want: errURLInvalid.Error()},
		{name: "query", url: "http://127.0.0.1:1234/mcp?x=1", key: testRunKey, want: errURLInvalid.Error()},
		{name: "empty query", url: "http://127.0.0.1:1234/mcp?", key: testRunKey, want: errURLInvalid.Error()},
		{name: "fragment", url: "http://127.0.0.1:1234/mcp#x", key: testRunKey, want: errURLInvalid.Error()},
		{name: "empty fragment", url: "http://127.0.0.1:1234/mcp#", key: testRunKey, want: errURLInvalid.Error()},
		{name: "userinfo", url: "http://user@127.0.0.1:1234/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "surrounding space", url: " http://127.0.0.1:1234/mcp", key: testRunKey, want: errURLInvalid.Error()},
		{name: "missing key", url: "http://127.0.0.1:1234/mcp", key: "", want: errKeyRequired.Error()},
		{name: "blank key", url: "http://127.0.0.1:1234/mcp", key: "   ", want: errKeyInvalid.Error()},
		{name: "newline key", url: "http://127.0.0.1:1234/mcp", key: "abc\ndef", want: errKeyInvalid.Error()},
	}
	for _, testCase := range badConfigs {
		t.Run(testCase.name, func(t *testing.T) {
			t.Setenv(EnvURL, testCase.url)
			t.Setenv(EnvKey, testCase.key)
			cfg, err := ConfigFromEnv()
			if err == nil || err.Error() != testCase.want {
				t.Fatalf("ConfigFromEnv = %+v, err = %v, want %q", cfg, err, testCase.want)
			}
			if strings.Contains(err.Error(), testRunKey) {
				t.Fatalf("config error leaked key: %v", err)
			}
			if testCase.url != "" && strings.Contains(err.Error(), testCase.url) {
				t.Fatalf("config error echoed raw url: %v", err)
			}
		})
	}

	t.Run("Serve validates before reading", func(t *testing.T) {
		var output bytes.Buffer
		err := Serve(context.Background(), strings.NewReader(""), &output, Config{
			URL: "http://example.com/mcp",
			Key: testRunKey,
		})
		if !errors.Is(err, errURLInvalid) {
			t.Fatalf("Serve invalid URL err = %v", err)
		}
		if output.Len() != 0 {
			t.Fatalf("Serve wrote output on invalid config: %q", output.String())
		}
	})

	t.Run("nil streams and negative timeout", func(t *testing.T) {
		cfg := Config{URL: "http://127.0.0.1:1/mcp", Key: testRunKey}
		if err := Serve(context.Background(), nil, io.Discard, cfg); !errors.Is(err, errInputRequired) {
			t.Fatalf("nil input err = %v", err)
		}
		if err := Serve(context.Background(), strings.NewReader(""), nil, cfg); !errors.Is(err, errOutputRequired) {
			t.Fatalf("nil output err = %v", err)
		}
		cfg.RequestTimeout = -time.Second
		if err := Serve(context.Background(), strings.NewReader(""), io.Discard, cfg); !errors.Is(err, errTimeoutInvalid) {
			t.Fatalf("negative timeout err = %v", err)
		}
	})
}

func TestServeNegotiatesInitializePingAndForwardsTools(t *testing.T) {
	var mu sync.Mutex
	var received []string
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.URL.Path != "/mcp" {
			t.Errorf("upstream request = %s %s, want POST /mcp", request.Method, request.URL.Path)
			http.Error(writer, "bad request", http.StatusBadRequest)
			return
		}
		if got := request.Header.Get("Authorization"); got != "Bearer "+testRunKey {
			t.Errorf("Authorization = %q", got)
			http.Error(writer, "unauthorized", http.StatusUnauthorized)
			return
		}
		if got := request.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("Content-Type = %q", got)
		}
		body, readErr := io.ReadAll(request.Body)
		if readErr != nil {
			t.Errorf("read upstream request: %v", readErr)
			http.Error(writer, "read failed", http.StatusBadRequest)
			return
		}
		mu.Lock()
		received = append(received, string(body))
		mu.Unlock()

		var forwarded upstreamRequest
		if unmarshalErr := json.Unmarshal(body, &forwarded); unmarshalErr != nil {
			t.Errorf("decode upstream body %q: %v", string(body), unmarshalErr)
			http.Error(writer, "bad json", http.StatusBadRequest)
			return
		}
		switch forwarded.Method {
		case "tools/list":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"tools": []any{map[string]any{
					"name":        "nontica_api",
					"inputSchema": map[string]any{"type": "object"},
				}},
			})
		case "tools/call":
			_ = json.NewEncoder(writer).Encode(map[string]any{
				"content": []any{map[string]any{"type": "text", "text": "ok"}},
				"isError": false,
			})
		default:
			t.Errorf("unexpected forwarded method %q", forwarded.Method)
			http.Error(writer, "bad method", http.StatusBadRequest)
		}
	}))
	t.Cleanup(upstream.Close)

	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"pi","version":"1.10.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":"p","method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":null}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"cursor":"next"}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"nontica_api","arguments":{"action":"list_projects"}}}`,
	}, "\n") + "\n"

	output, serveErr := runServe(t, Config{URL: upstream.URL + "/mcp", Key: testRunKey}, input)
	if serveErr != nil {
		t.Fatalf("Serve: %v", serveErr)
	}
	assertAbsent(t, output, testRunKey)

	responses := decodeResponses(t, output)
	if len(responses) != 6 {
		t.Fatalf("responses = %d, want 6:\n%s", len(responses), output)
	}
	byID := indexResponses(t, responses)

	initialize := byID["1"]
	if initialize.Error != nil {
		t.Fatalf("initialize error = %+v", initialize.Error)
	}
	var initResult initializeResult
	if unmarshalErr := json.Unmarshal(initialize.Result, &initResult); unmarshalErr != nil {
		t.Fatalf("decode initialize result: %v", unmarshalErr)
	}
	if initResult.ProtocolVersion != "2025-11-25" {
		t.Fatalf("protocolVersion = %q", initResult.ProtocolVersion)
	}
	if initResult.ServerInfo.Name != serverName || initResult.ServerInfo.Version == "" {
		t.Fatalf("serverInfo = %+v", initResult.ServerInfo)
	}
	var initMap map[string]json.RawMessage
	if unmarshalErr := json.Unmarshal(initialize.Result, &initMap); unmarshalErr != nil {
		t.Fatalf("decode initialize result map: %v", unmarshalErr)
	}
	var capabilities map[string]json.RawMessage
	if unmarshalErr := json.Unmarshal(initMap["capabilities"], &capabilities); unmarshalErr != nil {
		t.Fatalf("decode capabilities: %v", unmarshalErr)
	}
	if _, hasTools := capabilities["tools"]; !hasTools {
		t.Fatalf("capabilities = %s, want tools", initMap["capabilities"])
	}

	if ping := byID[`"p"`]; ping.Error != nil || string(bytes.TrimSpace(ping.Result)) != "{}" {
		t.Fatalf("ping response = %+v", ping)
	}

	for _, id := range []string{"2", "3", "4"} {
		response := byID[id]
		if response.Error != nil {
			t.Fatalf("tools/list id %s error = %+v", id, response.Error)
		}
		var listResult struct {
			Tools []map[string]any `json:"tools"`
		}
		if unmarshalErr := json.Unmarshal(response.Result, &listResult); unmarshalErr != nil {
			t.Fatalf("decode tools/list result: %v", unmarshalErr)
		}
		if len(listResult.Tools) != 1 || listResult.Tools[0]["name"] != "nontica_api" {
			t.Fatalf("tools/list result = %+v", listResult)
		}
	}

	call := byID["5"]
	if call.Error != nil {
		t.Fatalf("tools/call error = %+v", call.Error)
	}
	var callResult struct {
		Content []map[string]any `json:"content"`
		IsError bool             `json:"isError"`
	}
	if unmarshalErr := json.Unmarshal(call.Result, &callResult); unmarshalErr != nil {
		t.Fatalf("decode tools/call result: %v", unmarshalErr)
	}
	if callResult.IsError || len(callResult.Content) != 1 || callResult.Content[0]["text"] != "ok" {
		t.Fatalf("tools/call result = %+v", callResult)
	}

	mu.Lock()
	gotRequests := append([]string(nil), received...)
	mu.Unlock()
	if len(gotRequests) != 4 {
		t.Fatalf("upstream requests = %d, want 4: %#v", len(gotRequests), gotRequests)
	}
	counts := make(map[string]int, len(gotRequests))
	for _, body := range gotRequests {
		counts[body]++
	}
	wantBodies := map[string]int{
		`{"method":"tools/list","params":{}}`:                                                            2,
		`{"method":"tools/list","params":{"cursor":"next"}}`:                                             1,
		`{"method":"tools/call","params":{"name":"nontica_api","arguments":{"action":"list_projects"}}}`: 1,
	}
	if len(counts) != len(wantBodies) {
		t.Fatalf("upstream body kinds = %#v, want %#v", counts, wantBodies)
	}
	for body, wantCount := range wantBodies {
		if counts[body] != wantCount {
			t.Fatalf("upstream body %s count = %d, want %d", body, counts[body], wantCount)
		}
	}
}

func TestServeNegotiatesProtocolVersions(t *testing.T) {
	testCases := []struct {
		name        string
		params      string
		wantVersion string
		wantErrCode int
	}{
		{name: "2025-11-25", params: `{"protocolVersion":"2025-11-25"}`, wantVersion: "2025-11-25"},
		{name: "2025-06-18", params: `{"protocolVersion":"2025-06-18"}`, wantVersion: "2025-06-18"},
		{name: "2025-03-26", params: `{"protocolVersion":"2025-03-26"}`, wantVersion: "2025-03-26"},
		{name: "2024-11-05", params: `{"protocolVersion":"2024-11-05"}`, wantVersion: "2024-11-05"},
		{name: "stateless revision", params: `{"protocolVersion":"2026-07-28"}`, wantVersion: "2025-11-25"},
		{name: "missing version", params: `{}`, wantVersion: "2025-11-25"},
		{name: "null version", params: `{"protocolVersion":null}`, wantVersion: "2025-11-25"},
		{name: "wrong type", params: `{"protocolVersion":42}`, wantErrCode: codeInvalidParams},
	}
	cfg := Config{URL: "http://127.0.0.1:1/mcp", Key: testRunKey}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":` + testCase.params + "}\n"
			output, serveErr := runServe(t, cfg, input)
			if serveErr != nil {
				t.Fatalf("Serve: %v", serveErr)
			}
			responses := decodeResponses(t, output)
			if len(responses) != 1 {
				t.Fatalf("responses = %d, want 1:\n%s", len(responses), output)
			}
			response := responses[0]
			if testCase.wantErrCode != 0 {
				if response.Error == nil || response.Error.Code != testCase.wantErrCode {
					t.Fatalf("error = %+v, want code %d", response.Error, testCase.wantErrCode)
				}
				return
			}
			if response.Error != nil {
				t.Fatalf("initialize error = %+v", response.Error)
			}
			var result initializeResult
			if unmarshalErr := json.Unmarshal(response.Result, &result); unmarshalErr != nil {
				t.Fatalf("decode initialize result: %v", unmarshalErr)
			}
			if result.ProtocolVersion != testCase.wantVersion {
				t.Fatalf("protocolVersion = %q, want %q", result.ProtocolVersion, testCase.wantVersion)
			}
		})
	}
}

func TestServeRejectsMalformedAndOversizedLines(t *testing.T) {
	oversized := `{"jsonrpc":"2.0","id":4,"method":"ping","params":{"value":"` +
		strings.Repeat("x", maxMessageBytes) + `"}}`
	input := strings.Join([]string{
		`{broken`,
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"does/not/exist"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":[]}`,
		oversized,
		`{"jsonrpc":"2.0","id":5,"method":"ping"}`,
	}, "\n") + "\n"

	output, serveErr := runServe(t, Config{URL: "http://127.0.0.1:1/mcp", Key: testRunKey}, input)
	if serveErr != nil {
		t.Fatalf("Serve: %v", serveErr)
	}
	if len(output) >= 4096 {
		t.Fatalf("small error responses produced %d bytes; oversized input may have been echoed", len(output))
	}
	assertAbsent(t, output, strings.Repeat("x", 64), testRunKey)

	responses := decodeResponses(t, output)
	if len(responses) != 6 {
		t.Fatalf("responses = %d, want 6:\n%s", len(responses), output)
	}
	checks := []struct {
		id      string
		code    int
		message string
	}{
		{id: "null", code: codeParseError, message: messageParseError},
		{id: "1", code: codeInvalidRequest, message: messageInvalidRequest},
		{id: "2", code: codeMethodNotFound, message: messageMethodNotFound},
		{id: "3", code: codeInvalidParams, message: messageInvalidParams},
		{id: "null", code: codeInvalidRequest, message: messageRequestTooLarge},
	}
	for index, want := range checks {
		response := responses[index]
		if gotID := string(bytes.TrimSpace(response.ID)); gotID != want.id {
			t.Fatalf("response %d id = %s, want %s", index, gotID, want.id)
		}
		if response.Error == nil || response.Error.Code != want.code || response.Error.Message != want.message {
			t.Fatalf("response %d error = %+v, want %d %q", index, response.Error, want.code, want.message)
		}
	}
	if final := responses[5]; final.Error != nil || string(bytes.TrimSpace(final.ID)) != "5" || string(bytes.TrimSpace(final.Result)) != "{}" {
		t.Fatalf("server did not recover after oversized line: %+v", final)
	}
}

func TestServeUpstreamErrorsAreGenericAndDoNotLeak(t *testing.T) {
	t.Run("non-2xx statuses", func(t *testing.T) {
		for _, status := range []int{http.StatusUnauthorized, http.StatusInternalServerError} {
			t.Run(http.StatusText(status), func(t *testing.T) {
				const bodySecret = "server-body-secret"
				const headerSecret = "server-header-secret"
				var hits atomic.Int32
				upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					hits.Add(1)
					if got := request.Header.Get("Authorization"); got != "Bearer "+testRunKey {
						t.Errorf("Authorization = %q", got)
					}
					body, readErr := io.ReadAll(request.Body)
					if readErr != nil {
						t.Errorf("read request: %v", readErr)
					}
					assertAbsent(t, string(body), testRunKey)
					writer.Header().Set("WWW-Authenticate", headerSecret)
					writer.WriteHeader(status)
					_, _ = writer.Write([]byte(`{"error":"` + bodySecret + `","key":"` + testRunKey + `"}`))
				}))
				t.Cleanup(upstream.Close)

				input := `{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"nontica_api","arguments":{"secret":"argument-secret-789"}}}` + "\n"
				output, serveErr := runServe(t, Config{URL: upstream.URL + "/mcp", Key: testRunKey}, input)
				if serveErr != nil {
					t.Fatalf("Serve: %v", serveErr)
				}
				if hits.Load() != 1 {
					t.Fatalf("upstream hits = %d, want 1", hits.Load())
				}
				assertAbsent(t, output, testRunKey, "argument-secret-789", bodySecret, headerSecret, upstream.URL)
				responses := decodeResponses(t, output)
				if len(responses) != 1 || responses[0].Error == nil ||
					responses[0].Error.Code != codeUpstreamRejected ||
					responses[0].Error.Message != messageUpstreamRejected {
					t.Fatalf("response = %+v, want generic upstream rejection", responses)
				}
			})
		}
	})

	t.Run("redirects are not followed", func(t *testing.T) {
		const bodySecret = "redirect-body-secret"
		var destinationHits atomic.Int32
		destination := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			destinationHits.Add(1)
			_ = json.NewEncoder(writer).Encode(map[string]any{"tools": []any{}})
		}))
		t.Cleanup(destination.Close)

		source := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.Header().Set("Location", destination.URL+"/mcp")
			writer.WriteHeader(http.StatusFound)
			_, _ = writer.Write([]byte(bodySecret))
		}))
		t.Cleanup(source.Close)

		output, serveErr := runServe(t, Config{URL: source.URL + "/mcp", Key: testRunKey},
			`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
		if serveErr != nil {
			t.Fatalf("Serve: %v", serveErr)
		}
		if destinationHits.Load() != 0 {
			t.Fatalf("redirect destination hits = %d, want 0", destinationHits.Load())
		}
		assertAbsent(t, output, testRunKey, bodySecret, destination.URL)
		responses := decodeResponses(t, output)
		if len(responses) != 1 || responses[0].Error == nil ||
			responses[0].Error.Code != codeUpstreamRejected ||
			responses[0].Error.Message != messageUpstreamRejected {
			t.Fatalf("response = %+v, want generic upstream rejection", responses)
		}
	})

	t.Run("invalid success bodies", func(t *testing.T) {
		testCases := []struct {
			name   string
			status int
			body   string
		}{
			{name: "empty 200", status: http.StatusOK, body: ""},
			{name: "empty 204", status: http.StatusNoContent, body: ""},
			{name: "invalid json", status: http.StatusOK, body: "invalid-json-secret"},
			{name: "scalar json", status: http.StatusOK, body: `"scalar-secret"`},
			{name: "array json", status: http.StatusOK, body: `[{"secret":"array-secret"}]`},
		}
		for _, testCase := range testCases {
			t.Run(testCase.name, func(t *testing.T) {
				upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
					writer.WriteHeader(testCase.status)
					_, _ = writer.Write([]byte(testCase.body))
				}))
				t.Cleanup(upstream.Close)

				output, serveErr := runServe(t, Config{URL: upstream.URL + "/mcp", Key: testRunKey},
					`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
				if serveErr != nil {
					t.Fatalf("Serve: %v", serveErr)
				}
				assertAbsent(t, output, testRunKey, testCase.body, upstream.URL)
				responses := decodeResponses(t, output)
				if len(responses) != 1 || responses[0].Error == nil ||
					responses[0].Error.Code != codeUpstreamRejected ||
					responses[0].Error.Message != messageUpstreamRejected {
					t.Fatalf("response = %+v, want generic upstream rejection", responses)
				}
			})
		}
	})

	t.Run("oversized success body", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusOK)
			_, _ = writer.Write(bytes.Repeat([]byte("x"), maxResponseBytes+1))
		}))
		t.Cleanup(upstream.Close)

		output, serveErr := runServe(t, Config{URL: upstream.URL + "/mcp", Key: testRunKey},
			`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
		if serveErr != nil {
			t.Fatalf("Serve: %v", serveErr)
		}
		if len(output) >= 4096 {
			t.Fatalf("oversized upstream response produced %d bytes", len(output))
		}
		responses := decodeResponses(t, output)
		if len(responses) != 1 || responses[0].Error == nil ||
			responses[0].Error.Code != codeUpstreamRejected {
			t.Fatalf("response = %+v, want generic upstream rejection", responses)
		}
	})

	t.Run("request timeout", func(t *testing.T) {
		upstream, probe := newCancellationServer(t)

		output, serveErr := runServe(t, Config{
			URL:            upstream.URL + "/mcp",
			Key:            testRunKey,
			RequestTimeout: 50 * time.Millisecond,
		}, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
		if serveErr != nil {
			t.Fatalf("Serve: %v", serveErr)
		}
		waitSignal(t, probe.canceled, "upstream timeout cancellation")
		assertAbsent(t, output, testRunKey, upstream.URL)
		responses := decodeResponses(t, output)
		if len(responses) != 1 || responses[0].Error == nil ||
			responses[0].Error.Code != codeUpstreamTimeout ||
			responses[0].Error.Message != messageUpstreamTimeout {
			t.Fatalf("response = %+v, want upstream timeout", responses)
		}
	})

	t.Run("unavailable endpoint", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			_ = json.NewEncoder(writer).Encode(map[string]any{"tools": []any{}})
		}))
		upstreamURL := upstream.URL
		upstream.Close()

		output, serveErr := runServe(t, Config{URL: upstreamURL + "/mcp", Key: testRunKey},
			`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
		if serveErr != nil {
			t.Fatalf("Serve: %v", serveErr)
		}
		assertAbsent(t, output, testRunKey, upstreamURL)
		responses := decodeResponses(t, output)
		if len(responses) != 1 || responses[0].Error == nil ||
			responses[0].Error.Code != codeUpstreamUnavailable ||
			responses[0].Error.Message != messageUpstreamUnavailable {
			t.Fatalf("response = %+v, want upstream unavailable", responses)
		}
	})
}

func TestServeDisablesEnvironmentProxy(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		http.Error(writer, "proxy-secret-body", http.StatusInternalServerError)
	}))
	t.Cleanup(proxy.Close)

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		targetHits.Add(1)
		if got := request.Header.Get("Authorization"); got != "Bearer "+testRunKey {
			t.Errorf("Authorization = %q", got)
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{"tools": []any{}})
	}))
	t.Cleanup(target.Close)

	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("ALL_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")

	output, serveErr := runServe(t, Config{URL: target.URL + "/mcp", Key: testRunKey},
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	if serveErr != nil {
		t.Fatalf("Serve: %v", serveErr)
	}
	if proxyHits.Load() != 0 {
		t.Fatalf("proxy hits = %d, want 0", proxyHits.Load())
	}
	if targetHits.Load() != 1 {
		t.Fatalf("target hits = %d, want 1", targetHits.Load())
	}
	assertAbsent(t, output, testRunKey, proxy.URL, "proxy-secret-body")
	responses := decodeResponses(t, output)
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("response = %+v, want tools/list result", responses)
	}
}

func TestServeCancellationAllowsPingAndSuppressesResponse(t *testing.T) {
	upstream, probe := newCancellationServer(t)

	inputReader, inputWriter := io.Pipe()
	outputReader, outputWriter := io.Pipe()
	t.Cleanup(func() {
		_ = inputReader.Close()
		_ = inputWriter.Close()
		_ = outputReader.Close()
		_ = outputWriter.Close()
	})

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(context.Background(), inputReader, outputWriter, Config{
			URL: upstream.URL + "/mcp",
			Key: testRunKey,
		})
	}()

	responses := make(chan testRPCResponse, 8)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(responses)
		scanner := bufio.NewScanner(outputReader)
		scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for scanner.Scan() {
			var response testRPCResponse
			if unmarshalErr := json.Unmarshal(scanner.Bytes(), &response); unmarshalErr != nil {
				t.Errorf("decode streamed response %q: %v", scanner.Text(), unmarshalErr)
				continue
			}
			responses <- response
		}
		if scanErr := scanner.Err(); scanErr != nil && !errors.Is(scanErr, io.ErrClosedPipe) {
			t.Errorf("scan streamed responses: %v", scanErr)
		}
	}()

	writeJSONLine(t, inputWriter, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "initialize",
		"params": map[string]any{"protocolVersion": "2025-11-25"},
	})
	if initialize := nextResponse(t, responses); string(bytes.TrimSpace(initialize.ID)) != "1" {
		t.Fatalf("initialize response id = %s", initialize.ID)
	}
	writeJSONLine(t, inputWriter, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"})
	writeJSONLine(t, inputWriter, map[string]any{
		"jsonrpc": "2.0", "id": 7, "method": "tools/call",
		"params": map[string]any{"name": "nontica_api", "arguments": map[string]any{}},
	})
	waitSignal(t, probe.started, "tools/call upstream start")

	writeJSONLine(t, inputWriter, map[string]any{"jsonrpc": "2.0", "id": 8, "method": "ping"})
	if ping := nextResponse(t, responses); string(bytes.TrimSpace(ping.ID)) != "8" {
		t.Fatalf("response while call pending = %+v, want ping id 8", ping)
	}

	writeJSONLine(t, inputWriter, map[string]any{
		"jsonrpc": "2.0", "method": "notifications/cancelled",
		"params": map[string]any{"requestId": 7, "reason": "user cancelled"},
	})
	waitSignal(t, probe.canceled, "cancelled upstream request")
	if closeErr := inputWriter.Close(); closeErr != nil {
		t.Fatalf("close input: %v", closeErr)
	}
	select {
	case serveErr := <-serveDone:
		if serveErr != nil {
			t.Fatalf("Serve: %v", serveErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after EOF")
	}
	if closeErr := outputWriter.Close(); closeErr != nil {
		t.Fatalf("close output: %v", closeErr)
	}
	waitSignal(t, readerDone, "response reader exit")

	for response := range responses {
		if string(bytes.TrimSpace(response.ID)) == "7" {
			t.Fatalf("cancelled request received a response: %+v", response)
		}
	}
}

func TestServeContextCancellationStopsInflight(t *testing.T) {
	upstream, probe := newCancellationServer(t)

	inputReader, inputWriter := io.Pipe()
	t.Cleanup(func() {
		_ = inputReader.Close()
		_ = inputWriter.Close()
	})
	ctx, cancel := context.WithCancel(context.Background())
	var output bytes.Buffer
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(ctx, inputReader, &output, Config{
			URL: upstream.URL + "/mcp",
			Key: testRunKey,
		})
	}()

	writeJSONLine(t, inputWriter, map[string]any{
		"jsonrpc": "2.0", "id": 9, "method": "tools/call",
		"params": map[string]any{"name": "nontica_api", "arguments": map[string]any{}},
	})
	waitSignal(t, probe.started, "upstream start")
	cancel()
	select {
	case serveErr := <-serveDone:
		if serveErr != nil {
			t.Fatalf("Serve: %v", serveErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after context cancellation")
	}
	waitSignal(t, probe.canceled, "upstream context cancellation")
	if bytes.Contains(output.Bytes(), []byte(`"id":9`)) {
		t.Fatalf("cancelled request received a response: %s", output.String())
	}
}

func TestServeLimitsInflightRequests(t *testing.T) {
	release := make(chan struct{})
	var started atomic.Int32
	allStarted := make(chan struct{})
	var allStartedOnce sync.Once
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		if started.Add(1) == maxInflightRequests {
			allStartedOnce.Do(func() { close(allStarted) })
		}
		<-release
		_ = json.NewEncoder(writer).Encode(map[string]any{"tools": []any{}})
	}))
	t.Cleanup(upstream.Close)

	inputReader, inputWriter := io.Pipe()
	outputReader, outputWriter := io.Pipe()
	t.Cleanup(func() {
		_ = inputReader.Close()
		_ = inputWriter.Close()
		_ = outputReader.Close()
		_ = outputWriter.Close()
	})
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- Serve(context.Background(), inputReader, outputWriter, Config{
			URL: upstream.URL + "/mcp",
			Key: testRunKey,
		})
	}()

	responses := make(chan testRPCResponse, maxInflightRequests+2)
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		defer close(responses)
		scanner := bufio.NewScanner(outputReader)
		scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
		for scanner.Scan() {
			var response testRPCResponse
			if unmarshalErr := json.Unmarshal(scanner.Bytes(), &response); unmarshalErr != nil {
				t.Errorf("decode response %q: %v", scanner.Text(), unmarshalErr)
				continue
			}
			responses <- response
		}
		if scanErr := scanner.Err(); scanErr != nil && !errors.Is(scanErr, io.ErrClosedPipe) {
			t.Errorf("scan responses: %v", scanErr)
		}
	}()

	for id := 1; id <= maxInflightRequests; id++ {
		writeJSONLine(t, inputWriter, map[string]any{
			"jsonrpc": "2.0", "id": id, "method": "tools/list",
		})
	}
	waitSignal(t, allStarted, "all in-flight requests to start")

	writeJSONLine(t, inputWriter, map[string]any{
		"jsonrpc": "2.0", "id": maxInflightRequests + 1, "method": "tools/list",
	})
	overLimit := nextResponse(t, responses)
	if string(bytes.TrimSpace(overLimit.ID)) != "65" || overLimit.Error == nil ||
		overLimit.Error.Code != codeTooManyInflight ||
		overLimit.Error.Message != messageTooManyInflight {
		t.Fatalf("over-limit response = %+v", overLimit)
	}

	close(release)
	if closeErr := inputWriter.Close(); closeErr != nil {
		t.Fatalf("close input: %v", closeErr)
	}
	select {
	case serveErr := <-serveDone:
		if serveErr != nil {
			t.Fatalf("Serve: %v", serveErr)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after release and EOF")
	}
	if closeErr := outputWriter.Close(); closeErr != nil {
		t.Fatalf("close output: %v", closeErr)
	}
	waitSignal(t, readerDone, "response reader exit")

	successes := 0
	for response := range responses {
		if response.Error != nil {
			t.Fatalf("unexpected error response after release: %+v", response)
		}
		successes++
	}
	if successes != maxInflightRequests {
		t.Fatalf("success responses = %d, want %d", successes, maxInflightRequests)
	}
}

func TestServeDoesNotCacheToolsAfterEndpointStops(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if got := request.Header.Get("Authorization"); got != "Bearer "+testRunKey {
			t.Errorf("Authorization = %q", got)
		}
		_ = json.NewEncoder(writer).Encode(map[string]any{
			"tools": []any{map[string]any{"name": "nontica_api", "inputSchema": map[string]any{"type": "object"}}},
		})
	}))

	cfg := Config{URL: upstream.URL + "/mcp", Key: testRunKey}
	firstOutput, firstErr := runServe(t, cfg, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`+"\n")
	if firstErr != nil {
		t.Fatalf("first Serve: %v", firstErr)
	}
	firstResponses := decodeResponses(t, firstOutput)
	if len(firstResponses) != 1 || firstResponses[0].Error != nil {
		t.Fatalf("first response = %+v", firstResponses)
	}
	upstream.Close()

	secondOutput, secondErr := runServe(t, cfg, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`+"\n")
	if secondErr != nil {
		t.Fatalf("second Serve: %v", secondErr)
	}
	secondResponses := decodeResponses(t, secondOutput)
	if len(secondResponses) != 1 || secondResponses[0].Error == nil ||
		secondResponses[0].Error.Code != codeUpstreamUnavailable {
		t.Fatalf("second response = %+v, want upstream unavailable without cached tools", secondResponses)
	}
	assertAbsent(t, secondOutput, "nontica_api", testRunKey)
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestServeReturnsOutputWriteError(t *testing.T) {
	input := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	err := Serve(context.Background(), strings.NewReader(input), failingWriter{}, Config{
		URL: "http://127.0.0.1:1/mcp",
		Key: testRunKey,
	})
	if err == nil || !strings.Contains(err.Error(), "write failed") {
		t.Fatalf("Serve err = %v, want write failure", err)
	}
}

func TestServeDoesNotCloseOutputOnEOF(t *testing.T) {
	var output closableBuffer
	input := `{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n"
	err := Serve(context.Background(), strings.NewReader(input), &output, Config{
		URL: "http://127.0.0.1:1/mcp",
		Key: testRunKey,
	})
	if err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if output.closed.Load() {
		t.Fatal("normal EOF closed the caller's output writer")
	}
	responses := decodeResponses(t, output.String())
	if len(responses) != 1 || responses[0].Error != nil {
		t.Fatalf("response = %+v, want ping result", responses)
	}
}

func TestServeCancellationInterruptsBlockedPingOutput(t *testing.T) {
	output := newBlockingOutput(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), output, Config{
			URL: "http://127.0.0.1:1/mcp",
			Key: testRunKey,
		})
	}()
	waitSignal(t, output.started, "blocked ping output write")
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after canceling blocked ping output")
	}
	if output.closed.Load() == 0 {
		t.Fatal("blocked ping output was not interrupted")
	}
}

func TestServeCancellationUsesWriteDeadline(t *testing.T) {
	output := newDeadlineBlockingWriter(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`+"\n"), output, Config{
			URL: "http://127.0.0.1:1/mcp",
			Key: testRunKey,
		})
	}()
	waitSignal(t, output.started, "blocked deadline output write")
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after setting the output write deadline")
	}
	if !output.deadlineSet.Load() {
		t.Fatal("blocked output did not use SetWriteDeadline")
	}
}

func TestServeCancellationInterruptsBlockedAsyncOutput(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		_ = json.NewEncoder(writer).Encode(map[string]any{"tools": []any{}})
	}))
	t.Cleanup(upstream.Close)

	output := newBlockingOutput(t)
	inputReader, inputWriter := io.Pipe()
	t.Cleanup(func() {
		_ = inputReader.Close()
		_ = inputWriter.Close()
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)

	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, inputReader, output, Config{
			URL: upstream.URL + "/mcp",
			Key: testRunKey,
		})
	}()
	writeJSONLine(t, inputWriter, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/list",
	})
	waitSignal(t, output.started, "blocked async output write")
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after canceling blocked async output")
	}
	if output.closed.Load() == 0 {
		t.Fatal("blocked async output was not interrupted")
	}
}
