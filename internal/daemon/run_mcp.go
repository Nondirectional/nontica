package daemon

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

// runBridge owns one loopback endpoint for one claim. Only this daemon
// process knows the long-lived credential. Clients receive a random key
// that ceases to work when the listener is closed.
type runBridge struct {
	server     *http.Server
	url, key   string
	executable string
	discovered atomic.Bool
}

func (c *Client) openRunBridge(ctx context.Context, task protocol.ClaimedTask) (*runBridge, error) {
	if !task.RunMCP || (task.ConversationID == "") == (task.IssueID == "") || task.SessionGeneration <= 0 ||
		task.ID == "" || task.RuntimeID == "" || task.DispatchedAt == "" || c.daemonID == "" || c.token == "" {
		return nil, errors.New("no run tool authorization")
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	var secret [32]byte
	rand.Read(secret[:])
	bridge := &runBridge{url: "http://" + listener.Addr().String() + "/mcp", key: hex.EncodeToString(secret[:])}
	// Never forward a bearer or a mutating request through a redirect. Do not
	// use the daemon client's retry helper: a lost response may have committed.
	upstream := *c
	client := http.Client{Transport: c.httpClient.Transport, Timeout: c.httpClient.Timeout}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	upstream.httpClient = &client
	bridge.server = &http.Server{
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 20 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.URL.RequestURI() != "/mcp" || r.Header.Get("Origin") != "" ||
				subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+bridge.key)) != 1 {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			var call struct {
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
			}
			dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
			dec.DisallowUnknownFields()
			if dec.Decode(&call) != nil || dec.Decode(new(any)) != io.EOF || (call.Method != "tools/list" && call.Method != "tools/call") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			req := protocol.RunMCPRequest{DaemonID: c.daemonID, RuntimeID: task.RuntimeID, DispatchedAt: task.DispatchedAt, SessionGeneration: task.SessionGeneration, Method: call.Method, Params: call.Params}
			var result json.RawMessage
			err := upstream.postJSONTimeout(r.Context(), "/api/daemon/tasks/"+url.PathEscape(task.ID)+"/mcp", req, &result, 15*time.Second)
			if err != nil || len(result) == 0 {
				status := http.StatusBadGateway
				var failure *requestError
				if errors.As(err, &failure) && failure.StatusCode >= 400 && failure.StatusCode < 500 {
					status = failure.StatusCode
				}
				w.WriteHeader(status)
				return
			}
			if call.Method == "tools/list" {
				var list struct{ Tools []struct{ Name string } }
				if json.Unmarshal(result, &list) == nil {
					for _, tool := range list.Tools {
						if tool.Name == "nontica_api" {
							bridge.discovered.Store(true)
							break
						}
					}
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(result)
		}),
	}
	go func() { _ = bridge.server.Serve(listener) }()
	context.AfterFunc(ctx, bridge.close)
	return bridge, nil
}

// Protect replayed messages even if a client echoes its environment.
func (b *runBridge) redact(s string) string {
	if b == nil || b.key == "" {
		return s
	}
	return strings.ReplaceAll(s, b.key, "[redacted]")
}

func (b *runBridge) close() {
	if b != nil {
		_ = b.server.Close()
	}
}

// prepareRunTools combines the Pi adapter with inherited/legacy servers.
// A server-provided run offer is mandatory, including for older daemons
// whose configuration still has a human_token.
func (d *Daemon) prepareRunTools(ctx context.Context, task protocol.ClaimedTask) (*runBridge, string, []string, error) {
	pi := task.ExecutionProvider() == protocol.ProviderPi
	var servers []protocol.MCPServerConfig
	if pi && task.AgentMCPEnabled {
		for _, s := range task.AgentMCPServers {
			if task.RunMCP && strings.EqualFold(strings.TrimSpace(s.Name), "nontica") {
				continue
			}
			servers = append(servers, s)
		}
	}
	var bridge *runBridge
	var env []string
	if task.RunMCP {
		path, err := os.Executable()
		if err != nil {
			return nil, "", nil, err
		}
		bridge, err = d.client.openRunBridge(ctx, task)
		if err != nil {
			return nil, "", nil, err
		}
		if pi {
			servers = append(servers, protocol.MCPServerConfig{Name: runServerName(task.ID), Command: path, Args: []string{"mcp"}, Exposure: "direct",
				Env: map[string]string{"NONTICA_RUN_MCP_URL": bridge.url, "NONTICA_RUN_MCP_KEY": bridge.key}})
		} else {
			bridge.executable = path
			env = []string{"NONTICA_RUN_MCP_URL=" + bridge.url, "NONTICA_RUN_MCP_KEY=" + bridge.key}
		}
	}
	var extension string
	if len(servers) > 0 {
		path, err := ensureMCPExtensionPath(d.logger)
		if err != nil {
			bridge.close()
			return nil, "", nil, err
		}
		encoded, err := mcpServersEnvJSON(servers)
		if err != nil {
			bridge.close()
			return nil, "", nil, err
		}
		extension = path
		env = append(env, "NONTICA_MCP_SERVERS="+encoded)
	}
	return bridge, extension, env, nil
}

// A native Pi mcp.json entry takes precedence over an extension registration.
// Use a public, task-specific namespace, independent of the secret, on both clients.
func runServerName(taskID string) string {
	sum := sha256.Sum256([]byte(taskID))
	return "nontica_" + hex.EncodeToString(sum[:6])
}

// Keep only an incomplete key prefix across text deltas and batch flushes.
// A type change or end of stream releases the unmatched suffix verbatim.
type transcriptFilter struct {
	bridge  *runBridge
	pending string
	kind    agent.MessageType
}

func (f *transcriptFilter) drain(emit func(agent.Message)) {
	if f.pending != "" {
		emit(agent.Message{Type: f.kind, Content: f.pending})
		f.pending = ""
	}
}

func (f *transcriptFilter) push(msg agent.Message, emit func(agent.Message)) {
	if f.bridge == nil || f.bridge.key == "" {
		emit(msg)
		return
	}
	if msg.Type != f.kind {
		f.drain(emit)
	}
	if msg.Type != agent.MessageText && msg.Type != agent.MessageThinking {
		emit(msg)
		return
	}
	f.kind = msg.Type
	safe := f.bridge.redact(f.pending + msg.Content)
	f.pending = ""
	key := f.bridge.key
	for size := min(len(key)-1, len(safe)); size > 0; size-- {
		if strings.HasSuffix(safe, key[:size]) {
			f.pending = key[:size]
			safe = safe[:len(safe)-size]
			break
		}
	}
	if safe != "" {
		msg.Content = safe
		emit(msg)
	}
}
