// Package runmcp implements the per-run stdio MCP bridge for nontica.
package runmcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"nontica/internal/version"
)

const (
	EnvURL = "NONTICA_RUN_MCP_URL"
	EnvKey = "NONTICA_RUN_MCP_KEY"

	DefaultRequestTimeout = 15 * time.Second

	maxMessageBytes      = 4 << 20
	maxResponseBytes     = 8 << 20
	maxIDBytes           = 256
	maxInflightRequests  = 64
	serverName           = "nontica"
	readBufferSize       = 64 << 10
	upstreamDialTimeout  = 5 * time.Second
	upstreamKeepAlive    = 30 * time.Second
	upstreamIdleTimeout  = 30 * time.Second
	maxIdleUpstreamConns = 4
)

const (
	codeParseError             = -32700
	codeInvalidRequest         = -32600
	codeMethodNotFound         = -32601
	codeInvalidParams          = -32602
	codeInternalError          = -32603
	codeUpstreamRejected       = -32000
	codeUpstreamTimeout        = -32001
	codeUpstreamUnavailable    = -32002
	codeTooManyInflight        = -32003
	messageParseError          = "Parse error"
	messageInvalidRequest      = "Invalid Request"
	messageMethodNotFound      = "Method not found"
	messageInvalidParams       = "Invalid params"
	messageInternalError       = "Internal error"
	messageRequestTooLarge     = "Request too large"
	messageTooManyInflight     = "Too many in-flight requests"
	messageUpstreamRejected    = "nontica run service rejected the request"
	messageUpstreamTimeout     = "nontica run service request timed out"
	messageUpstreamUnavailable = "nontica run service unavailable"
)

var (
	errURLRequired            = errors.New("NONTICA_RUN_MCP_URL is required")
	errURLInvalid             = errors.New("NONTICA_RUN_MCP_URL must be http://127.0.0.1:<port>/mcp")
	errKeyRequired            = errors.New("NONTICA_RUN_MCP_KEY is required")
	errKeyInvalid             = errors.New("NONTICA_RUN_MCP_KEY is invalid")
	errTimeoutInvalid         = errors.New("request timeout must not be negative")
	errInputRequired          = errors.New("input reader is required")
	errOutputRequired         = errors.New("output writer is required")
	errMessageTooLarge        = errors.New("MCP message exceeds maximum size")
	supportedProtocolVersions = [...]string{
		"2025-11-25",
		"2025-06-18",
		"2025-03-26",
		"2024-11-05",
	}
	nullID = json.RawMessage("null")
)

// Config contains the per-run loopback endpoint and short-lived bearer key.
type Config struct {
	URL            string
	Key            string
	RequestTimeout time.Duration
}

// ConfigFromEnv reads only the per-run MCP environment contract.
func ConfigFromEnv() (Config, error) {
	cfg := Config{
		URL: os.Getenv(EnvURL),
		Key: os.Getenv(EnvKey),
	}
	if _, _, err := validateConfig(cfg); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Serve runs the NDJSON JSON-RPC 2.0 MCP server until stdin reaches EOF or ctx is cancelled.
func Serve(ctx context.Context, in io.Reader, out io.Writer, cfg Config) error {
	if in == nil {
		return errInputRequired
	}
	if out == nil {
		return errOutputRequired
	}
	if ctx == nil {
		ctx = context.Background()
	}
	endpoint, timeout, cfgErr := validateConfig(cfg)
	if cfgErr != nil {
		return cfgErr
	}

	transport := &http.Transport{
		Proxy: nil,
		DialContext: (&net.Dialer{
			Timeout:   upstreamDialTimeout,
			KeepAlive: upstreamKeepAlive,
		}).DialContext,
		ForceAttemptHTTP2:      false,
		MaxIdleConns:           maxIdleUpstreamConns,
		MaxIdleConnsPerHost:    maxIdleUpstreamConns,
		IdleConnTimeout:        upstreamIdleTimeout,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 64 << 10,
	}
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	runCtx, cancelRun := context.WithCancel(ctx)
	srv := &server{
		endpoint:  endpoint.String(),
		key:       cfg.Key,
		timeout:   timeout,
		client:    client,
		out:       out,
		serveCtx:  ctx,
		cancelRun: cancelRun,
		inflight:  make(map[string]*inflightRequest),
	}
	defer func() {
		cancelRun()
		srv.wg.Wait()
		transport.CloseIdleConnections()
	}()

	lines := make(chan readResult, 1)
	go readLines(runCtx, in, lines)

	for {
		select {
		case <-runCtx.Done():
			srv.cancelAll()
			return srv.failure()
		case item, ok := <-lines:
			if !ok {
				srv.wg.Wait()
				return srv.failure()
			}
			if item.err != nil {
				switch {
				case errors.Is(item.err, io.EOF):
					srv.wg.Wait()
					return srv.failure()
				case errors.Is(item.err, errMessageTooLarge):
					srv.writeError(nullID, codeInvalidRequest, messageRequestTooLarge)
					continue
				default:
					srv.cancelAll()
					return item.err
				}
			}
			srv.handleLine(runCtx, item.line)
		}
	}
}

type server struct {
	endpoint  string
	key       string
	timeout   time.Duration
	client    *http.Client
	out       io.Writer
	serveCtx  context.Context
	cancelRun context.CancelFunc

	writeMu  sync.Mutex
	writeErr error

	mu       sync.Mutex
	inflight map[string]*inflightRequest
	wg       sync.WaitGroup
}

type inflightRequest struct {
	cancel    context.CancelFunc
	cancelled bool
}

type readResult struct {
	line []byte
	err  error
}

type rpcID struct {
	raw json.RawMessage
	key string
}

func (id rpcID) responseRaw() json.RawMessage {
	if len(id.raw) == 0 {
		return nullID
	}
	return id.raw
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type upstreamRequest struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type initializeResult struct {
	ProtocolVersion string                 `json:"protocolVersion"`
	Capabilities    initializeCapabilities `json:"capabilities"`
	ServerInfo      serverInfo             `json:"serverInfo"`
}

type initializeCapabilities struct {
	Tools struct{} `json:"tools"`
}

type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func validateConfig(cfg Config) (*url.URL, time.Duration, error) {
	endpoint, urlErr := parseEndpoint(cfg.URL)
	if urlErr != nil {
		return nil, 0, urlErr
	}
	if keyErr := validateKey(cfg.Key); keyErr != nil {
		return nil, 0, keyErr
	}
	timeout := cfg.RequestTimeout
	if timeout == 0 {
		timeout = DefaultRequestTimeout
	}
	if timeout < 0 {
		return nil, 0, errTimeoutInvalid
	}
	return endpoint, timeout, nil
}

func parseEndpoint(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, errURLRequired
	}
	if strings.TrimSpace(raw) != raw {
		return nil, errURLInvalid
	}
	parsed, parseErr := url.Parse(raw)
	if parseErr != nil {
		return nil, errURLInvalid
	}
	if parsed.Scheme != "http" || parsed.Opaque != "" || parsed.User != nil {
		return nil, errURLInvalid
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || parsed.RawFragment != "" {
		return nil, errURLInvalid
	}
	if parsed.Path != "/mcp" || (parsed.RawPath != "" && parsed.RawPath != "/mcp") {
		return nil, errURLInvalid
	}
	if parsed.String() != raw {
		return nil, errURLInvalid
	}
	host, port, splitErr := net.SplitHostPort(parsed.Host)
	if splitErr != nil || host != "127.0.0.1" || parsed.Hostname() != "127.0.0.1" || port == "" {
		return nil, errURLInvalid
	}
	for index := 0; index < len(port); index++ {
		if port[index] < '0' || port[index] > '9' {
			return nil, errURLInvalid
		}
	}
	portNumber, convErr := strconv.Atoi(port)
	if convErr != nil || portNumber < 1 || portNumber > 65535 {
		return nil, errURLInvalid
	}
	return parsed, nil
}

func validateKey(key string) error {
	if key == "" {
		return errKeyRequired
	}
	for _, char := range key {
		if unicode.IsSpace(char) || unicode.IsControl(char) {
			return errKeyInvalid
		}
	}
	return nil
}

func readLines(ctx context.Context, in io.Reader, out chan<- readResult) {
	defer close(out)
	reader := bufio.NewReaderSize(in, readBufferSize)
	for {
		line, readErr := readLineLimited(reader, maxMessageBytes)
		result := readResult{line: line, err: readErr}
		select {
		case out <- result:
		case <-ctx.Done():
			return
		}
		if readErr != nil && !errors.Is(readErr, errMessageTooLarge) {
			return
		}
	}
}

func readLineLimited(reader *bufio.Reader, limit int) ([]byte, error) {
	var line []byte
	tooLarge := false
	for {
		fragment, readErr := reader.ReadSlice('\n')
		if !tooLarge {
			if len(line)+len(fragment) > limit+2 {
				tooLarge = true
				line = nil
			} else {
				line = append(line, fragment...)
			}
		}
		switch {
		case readErr == nil:
			if tooLarge {
				return nil, errMessageTooLarge
			}
			line = bytes.TrimSuffix(line, []byte{'\n'})
			line = bytes.TrimSuffix(line, []byte{'\r'})
			if len(line) > limit {
				return nil, errMessageTooLarge
			}
			return line, nil
		case errors.Is(readErr, bufio.ErrBufferFull):
			if !tooLarge && len(line) > limit {
				tooLarge = true
				line = nil
			}
		case errors.Is(readErr, io.EOF):
			if tooLarge || len(line) > limit {
				return nil, errMessageTooLarge
			}
			if len(line) == 0 {
				return nil, io.EOF
			}
			line = bytes.TrimSuffix(line, []byte{'\r'})
			return line, nil
		default:
			return nil, readErr
		}
	}
}

func parseRPCID(raw json.RawMessage) (rpcID, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || len(trimmed) > maxIDBytes {
		return rpcID{}, false
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return rpcID{raw: append(json.RawMessage(nil), trimmed...), key: "null"}, true
	}
	switch trimmed[0] {
	case '"':
		var value string
		if unmarshalErr := json.Unmarshal(trimmed, &value); unmarshalErr != nil {
			return rpcID{}, false
		}
		return rpcID{raw: append(json.RawMessage(nil), trimmed...), key: "s:" + value}, true
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var number json.Number
		if unmarshalErr := json.Unmarshal(trimmed, &number); unmarshalErr != nil {
			return rpcID{}, false
		}
		return rpcID{raw: append(json.RawMessage(nil), trimmed...), key: "n:" + number.String()}, true
	default:
		return rpcID{}, false
	}
}

func (s *server) handleLine(ctx context.Context, line []byte) {
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return
	}
	if !json.Valid(trimmed) {
		s.writeError(nullID, codeParseError, messageParseError)
		return
	}
	if trimmed[0] != '{' {
		s.writeError(nullID, codeInvalidRequest, messageInvalidRequest)
		return
	}
	var fields map[string]json.RawMessage
	if unmarshalErr := json.Unmarshal(trimmed, &fields); unmarshalErr != nil {
		s.writeError(nullID, codeInvalidRequest, messageInvalidRequest)
		return
	}

	id := rpcID{raw: nullID, key: "null"}
	idRaw, hasID := fields["id"]
	if hasID {
		parsedID, validID := parseRPCID(idRaw)
		if !validID {
			s.writeError(nullID, codeInvalidRequest, messageInvalidRequest)
			return
		}
		id = parsedID
	}

	jsonrpcRaw, hasJSONRPC := fields["jsonrpc"]
	var jsonrpcVersion string
	if !hasJSONRPC || json.Unmarshal(jsonrpcRaw, &jsonrpcVersion) != nil || jsonrpcVersion != "2.0" {
		s.writeError(id.responseRaw(), codeInvalidRequest, messageInvalidRequest)
		return
	}
	methodRaw, hasMethod := fields["method"]
	var method string
	if !hasMethod || json.Unmarshal(methodRaw, &method) != nil || method == "" {
		s.writeError(id.responseRaw(), codeInvalidRequest, messageInvalidRequest)
		return
	}
	params := fields["params"]

	if !hasID {
		switch method {
		case "notifications/cancelled", "cancelled":
			_ = s.cancelRequest(params)
		}
		return
	}

	switch method {
	case "initialize":
		s.handleInitialize(id, params)
	case "ping":
		s.writeResult(id.responseRaw(), json.RawMessage(`{}`))
	case "notifications/initialized", "initialized":
		s.writeResult(id.responseRaw(), json.RawMessage(`{}`))
	case "notifications/cancelled", "cancelled":
		_ = s.cancelRequest(params)
		s.writeResult(id.responseRaw(), json.RawMessage(`{}`))
	case "tools/list", "tools/call":
		s.handleTools(ctx, id, method, params)
	default:
		s.writeError(id.responseRaw(), codeMethodNotFound, messageMethodNotFound)
	}
}

func (s *server) handleInitialize(id rpcID, paramsRaw json.RawMessage) {
	requestedVersion := ""
	trimmed := bytes.TrimSpace(paramsRaw)
	if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
		if trimmed[0] != '{' {
			s.writeError(id.responseRaw(), codeInvalidParams, messageInvalidParams)
			return
		}
		var params struct {
			ProtocolVersion json.RawMessage `json:"protocolVersion"`
		}
		if unmarshalErr := json.Unmarshal(trimmed, &params); unmarshalErr != nil {
			s.writeError(id.responseRaw(), codeInvalidParams, messageInvalidParams)
			return
		}
		versionRaw := bytes.TrimSpace(params.ProtocolVersion)
		if len(versionRaw) > 0 && !bytes.Equal(versionRaw, []byte("null")) {
			if versionErr := json.Unmarshal(versionRaw, &requestedVersion); versionErr != nil {
				s.writeError(id.responseRaw(), codeInvalidParams, messageInvalidParams)
				return
			}
		}
	}
	result := initializeResult{
		ProtocolVersion: negotiateProtocolVersion(requestedVersion),
		Capabilities:    initializeCapabilities{},
		ServerInfo: serverInfo{
			Name:    serverName,
			Version: version.String(),
		},
	}
	resultBytes, marshalErr := json.Marshal(result)
	if marshalErr != nil {
		s.writeError(id.responseRaw(), codeInternalError, messageInternalError)
		return
	}
	s.writeResult(id.responseRaw(), resultBytes)
}

func negotiateProtocolVersion(requested string) string {
	for _, candidate := range supportedProtocolVersions {
		if requested == candidate {
			return candidate
		}
	}
	return supportedProtocolVersions[0]
}

func normalizeParams(raw json.RawMessage) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage(`{}`), true
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, false
	}
	return append(json.RawMessage(nil), trimmed...), true
}

func (s *server) handleTools(ctx context.Context, id rpcID, method string, paramsRaw json.RawMessage) {
	params, valid := normalizeParams(paramsRaw)
	if !valid {
		s.writeError(id.responseRaw(), codeInvalidParams, messageInvalidParams)
		return
	}

	s.mu.Lock()
	if _, exists := s.inflight[id.key]; exists {
		s.mu.Unlock()
		s.writeError(id.responseRaw(), codeInvalidRequest, messageInvalidRequest)
		return
	}
	if len(s.inflight) >= maxInflightRequests {
		s.mu.Unlock()
		s.writeError(id.responseRaw(), codeTooManyInflight, messageTooManyInflight)
		return
	}
	reqCtx, cancel := context.WithCancel(ctx)
	entry := &inflightRequest{cancel: cancel}
	s.inflight[id.key] = entry
	s.wg.Add(1)
	s.mu.Unlock()

	go func() {
		defer s.wg.Done()
		defer cancel()
		result, rpcErr := s.forward(reqCtx, method, params)

		s.mu.Lock()
		current := s.inflight[id.key]
		if current == entry {
			delete(s.inflight, id.key)
		}
		cancelled := current != entry || entry.cancelled || reqCtx.Err() != nil
		s.mu.Unlock()
		if cancelled {
			return
		}
		if rpcErr != nil {
			s.writeError(id.responseRaw(), rpcErr.Code, rpcErr.Message)
			return
		}
		if len(result) == 0 {
			s.writeError(id.responseRaw(), codeUpstreamUnavailable, messageUpstreamUnavailable)
			return
		}
		s.writeResult(id.responseRaw(), result)
	}()
}

func (s *server) cancelRequest(paramsRaw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(paramsRaw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(trimmed, &fields) != nil {
		return false
	}
	requestIDRaw, exists := fields["requestId"]
	if !exists {
		return false
	}
	requestID, valid := parseRPCID(requestIDRaw)
	if !valid {
		return false
	}
	s.mu.Lock()
	entry := s.inflight[requestID.key]
	if entry != nil {
		entry.cancelled = true
		entry.cancel()
	}
	s.mu.Unlock()
	return true
}

func (s *server) cancelAll() {
	s.mu.Lock()
	for _, entry := range s.inflight {
		entry.cancelled = true
		entry.cancel()
	}
	s.mu.Unlock()
}

func (s *server) forward(ctx context.Context, method string, params json.RawMessage) (json.RawMessage, *rpcError) {
	if ctx.Err() != nil {
		return nil, nil
	}
	body, marshalErr := json.Marshal(upstreamRequest{Method: method, Params: params})
	if marshalErr != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: messageInvalidParams}
	}
	callCtx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	req, requestErr := http.NewRequestWithContext(callCtx, http.MethodPost, s.endpoint, bytes.NewReader(body))
	if requestErr != nil {
		return nil, &rpcError{Code: codeUpstreamRejected, Message: messageUpstreamRejected}
	}
	req.Header.Set("Authorization", "Bearer "+s.key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, doErr := s.client.Do(req)
	if doErr != nil {
		if ctx.Err() != nil {
			return nil, nil
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, &rpcError{Code: codeUpstreamTimeout, Message: messageUpstreamTimeout}
		}
		return nil, &rpcError{Code: codeUpstreamUnavailable, Message: messageUpstreamUnavailable}
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, &rpcError{Code: codeUpstreamRejected, Message: messageUpstreamRejected}
	}
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if readErr != nil {
		if ctx.Err() != nil {
			return nil, nil
		}
		if errors.Is(callCtx.Err(), context.DeadlineExceeded) {
			return nil, &rpcError{Code: codeUpstreamTimeout, Message: messageUpstreamTimeout}
		}
		return nil, &rpcError{Code: codeUpstreamUnavailable, Message: messageUpstreamUnavailable}
	}
	if len(data) > maxResponseBytes {
		return nil, &rpcError{Code: codeUpstreamRejected, Message: messageUpstreamRejected}
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return nil, &rpcError{Code: codeUpstreamRejected, Message: messageUpstreamRejected}
	}
	return append(json.RawMessage(nil), trimmed...), nil
}

func (s *server) writeResult(id json.RawMessage, result json.RawMessage) {
	if len(id) == 0 {
		id = nullID
	}
	if len(result) == 0 {
		result = json.RawMessage(`{}`)
	}
	data, marshalErr := json.Marshal(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	})
	if marshalErr != nil {
		s.writeError(id, codeInternalError, messageInternalError)
		return
	}
	s.writeLine(data)
}

func (s *server) writeError(id json.RawMessage, code int, message string) {
	if len(id) == 0 {
		id = nullID
	}
	data, marshalErr := json.Marshal(rpcResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: message},
	})
	if marshalErr != nil {
		return
	}
	s.writeLine(data)
}

func (s *server) writeLine(data []byte) {
	line := make([]byte, 0, len(data)+1)
	line = append(line, data...)
	line = append(line, '\n')

	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.writeErr != nil || s.serveCtx.Err() != nil {
		return
	}

	// Only cancellation interrupts a blocked Write. Normal completion and EOF
	// leave the caller's writer open.
	interruptDone := make(chan struct{})
	stopInterrupt := context.AfterFunc(s.serveCtx, func() {
		defer close(interruptDone)
		interruptOutput(s.out)
	})
	written, writeErr := s.out.Write(line)
	if !stopInterrupt() {
		<-interruptDone
	}
	if writeErr == nil && written != len(line) {
		writeErr = io.ErrShortWrite
	}
	if writeErr == nil || s.serveCtx.Err() != nil {
		return
	}
	s.writeErr = writeErr
	s.cancelAll()
	if s.cancelRun != nil {
		s.cancelRun()
	}
}

type writeDeadliner interface {
	SetWriteDeadline(time.Time) error
}

func interruptOutput(out io.Writer) {
	if deadliner, ok := out.(writeDeadliner); ok {
		if err := deadliner.SetWriteDeadline(time.Now()); err == nil {
			return
		}
	}
	if closer, ok := out.(io.Closer); ok {
		_ = closer.Close()
	}
}

func (s *server) failure() error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	return s.writeErr
}
