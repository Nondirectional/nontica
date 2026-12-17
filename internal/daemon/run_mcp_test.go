package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nontica/internal/agent"
	"nontica/internal/protocol"
)

func TestRunBridgeBindsClaimAndDiesWithRun(t *testing.T) {
	var calls atomic.Int32
	task := protocol.ClaimedTask{ID: "run", RuntimeID: "runtime", IssueID: "issue", SessionGeneration: 4, DispatchedAt: "2026-12-17T00:00:01Z", RunMCP: true}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req protocol.RunMCPRequest
		if r.Header.Get("Authorization") != "Bearer daemon-private" || r.URL.Path != "/api/daemon/tasks/run/mcp" || json.NewDecoder(r.Body).Decode(&req) != nil || req.DaemonID != "machine" || req.RuntimeID != task.RuntimeID || req.DispatchedAt != task.DispatchedAt || req.SessionGeneration != 4 {
			t.Error("bridge failed to bind claim")
		}
		if req.Method == "tools/call" {
			http.Redirect(w, r, "/replay", http.StatusTemporaryRedirect)
			return
		}
		_, _ = io.WriteString(w, `{"tools":[]}`)
	}))
	defer server.Close()
	c := NewClient(Config{ServerURL: server.URL, DaemonToken: "daemon-private"}, "machine", server.Client())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	open := func() *runBridge {
		b, err := c.openRunBridge(ctx, task)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(b.close)
		return b
	}
	b := open()
	task.ID = "other"
	other := open()
	if b.url == other.url || b.key == other.key || len(b.key) != 64 {
		t.Fatal("expected isolated listeners and secrets")
	}
	send := func(key, body string) int {
		req, err := http.NewRequest(http.MethodPost, b.url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		res, err := server.Client().Do(req)
		if err != nil {
			return 0
		}
		defer func() { _ = res.Body.Close() }()
		raw, _ := io.ReadAll(res.Body)
		if strings.Contains(string(raw), "daemon-private") || strings.Contains(string(raw), b.key) {
			t.Fatal("credential leaked")
		}
		return res.StatusCode
	}
	const list = `{"method":"tools/list"}`
	for _, tc := range []struct {
		key, body string
		want      int
	}{
		{other.key, list, 403}, {"daemon-private", list, 403}, {b.key, `{"method":"tools/list","daemon_id":"fake"}`, 400}, {b.key, `{"method":"POST"}`, 400},
		{b.key, list, 200}, {b.key, `{"method":"tools/call","params":{}}`, 502},
	} {
		if got := send(tc.key, tc.body); got != tc.want {
			t.Fatalf("response %d want %d", got, tc.want)
		}
	}
	if calls.Load() != 2 {
		t.Fatal("forwarded unauthorized request or replayed a write")
	}
	cancel()
	deadline := time.Now().Add(time.Second)
	for send(b.key, list) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("listener survived cancellation")
		}
		time.Sleep(time.Millisecond)
	}
	task.RunMCP = false
	if _, err := c.openRunBridge(context.Background(), task); err == nil {
		t.Fatal("missing offer accepted")
	}
}

func TestRunBridgeRedactsReplay(t *testing.T) {
	b := &runBridge{key: strings.Repeat("ab", 32)}
	msg := taskMessageFromAgent("run", 1, agent.Message{Content: b.key, Input: map[string]any{"env": b.key}, Output: b.key, Tool: b.key, CallID: b.key}, b)
	if strings.Contains(fmt.Sprint(msg), b.key) || strings.Contains(string(msg.Input), b.key) || !json.Valid(msg.Input) {
		t.Fatal("secret persisted in message")
	}
}

func TestRunBridgeRedactsAcrossDeltas(t *testing.T) {
	b := &runBridge{key: strings.Repeat("ab", 32)}
	for _, kind := range []agent.MessageType{agent.MessageText, agent.MessageThinking} {
		for i := 1; i < len(b.key); i++ {
			filter := transcriptFilter{bridge: b}
			var out strings.Builder
			emit := func(m agent.Message) { out.WriteString(m.Content) }
			filter.push(agent.Message{Type: kind, Content: "before " + b.key[:i]}, emit)
			if out.String() != "before " {
				t.Fatalf("split %d leaked a prefix", i)
			}
			filter.push(agent.Message{Type: kind, Content: b.key[i:] + " after " + b.key[:i]}, emit)
			filter.drain(emit)
			if out.String() != "before [redacted] after "+b.key[:i] {
				t.Fatalf("incorrect output for split %d", i)
			}
		}
	}
}

func TestRunBridgeRedactsAcrossTimedFlush(t *testing.T) {
	b := &runBridge{key: strings.Repeat("a1", 32)}
	batches := make(chan string, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body protocol.ReportTaskMessagesRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		var out strings.Builder
		for _, msg := range body.Messages {
			out.WriteString(msg.Content)
		}
		batches <- out.String()
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	d := &Daemon{client: NewClient(Config{ServerURL: server.URL}, "machine", server.Client())}
	msgs := make(chan agent.Message, 2)
	results := make(chan agent.Result, 1)
	msgs <- agent.Message{Type: agent.MessageText, Content: "before " + b.key[:21]}
	first := make(chan string, 1)
	go func() {
		select {
		case s := <-batches:
			first <- s
		case <-time.After(3 * time.Second):
			first <- "missing timer flush"
		}
		msgs <- agent.Message{Type: agent.MessageText, Content: b.key[21:] + " after"}
		close(msgs)
		results <- agent.Result{Output: b.key, Error: b.key}
		close(results)
	}()
	got := d.consumeSession(t.Context(), "task", &agent.Session{Messages: msgs, Result: results}, slog.Default(), time.Second, b)
	if <-first != "before " || got.Output != "[redacted]" || got.Error != "[redacted]" {
		t.Fatal("unexpected first batch or terminal result")
	}
	select {
	case s := <-batches:
		if s != "[redacted] after" {
			t.Fatal("unredacted second batch")
		}
	default:
		t.Fatal("missing last batch")
	}
}
