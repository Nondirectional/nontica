package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestCodexLocalIntegration exercises the installed CLI and a loopback-only
// Responses fixture. Run explicitly with NONTICA_CODEX_INTEGRATION=1.
// The process sees an empty HOME and no inherited provider credentials.
func TestCodexLocalIntegration(t *testing.T) {
	if os.Getenv("NONTICA_CODEX_INTEGRATION") != "1" || runtime.GOOS == "windows" {
		t.Skip("requires opt-in and the local Codex CLI")
	}
	cli, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected provider credentials")
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event, data string) {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: {\"type\":%q,%s}\n\n", event, event, data)
			w.(http.Flusher).Flush()
		}
		send("response.created", `"response":{"id":"resp_local","object":"response","status":"in_progress"}`)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		send("response.output_item.added", `"output_index":0,"item":{"type":"message","id":"msg_local","role":"assistant","content":[],"status":"in_progress"}`)
		send("response.output_text.delta", `"output_index":0,"content_index":0,"item_id":"msg_local","delta":"P2_OK"`)
		item := `{"type":"message","id":"msg_local","role":"assistant","status":"completed","content":[{"type":"output_text","text":"P2_OK","annotations":[]}]}`
		send("response.output_item.done", `"output_index":0,"item":`+item)
		send("response.completed", `"response":{"id":"resp_local","object":"response","status":"completed","output":[`+item+`],"usage":{"input_tokens":12,"output_tokens":2,"total_tokens":14}}`)
	}))
	defer mock.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "codex-home")
	if err = os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`model = "gpt-5.4"
model_provider = "localmock"
[model_providers.localmock]
name = "Local Mock"
wire_api = "responses"
base_url = "%s/v1"
requires_openai_auth = false
[projects.%q]
trust_level = "trusted"
`, mock.URL, root)
	if err = os.WriteFile(filepath.Join(home, "config.toml"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_CODEX_CLI", cli)
	t.Setenv("TEST_CODEX_ROOT", root)
	launcher := filepath.Join(root, "local-codex")
	if err = os.WriteFile(launcher, []byte(`#!/bin/sh
exec /usr/bin/env -i PATH="$PATH" HOME="$TEST_CODEX_ROOT" CODEX_HOME="$TEST_CODEX_ROOT/codex-home" HTTPS_PROXY=http://127.0.0.1:1 HTTP_PROXY=http://127.0.0.1:1 NO_PROXY=localhost,127.0.0.1 "$TEST_CODEX_CLI" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	opts := ExecOptions{ExecutablePath: launcher, Cwd: root, Source: "api", Model: "gpt-5.4"}
	s := codexTestSession(t, ctx, opts)
	select {
	case <-started:
	case r := <-s.Result:
		t.Fatalf("early result: %+v", r)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	steer := make(chan error, 1)
	go func() { steer <- s.Supplement(ctx, "next") }()
	// A steer can wait for the next model request. Leave the initial
	// response open long enough to accept it, then finish that request.
	select {
	case err = <-steer:
		if err != nil {
			t.Fatal(err)
		}
		steer = nil
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	var text, user strings.Builder
	for m := range s.Messages {
		switch m.Type {
		case MessageText:
			text.WriteString(m.Content)
		case MessageUser:
			user.WriteString(m.Content)
		}
	}
	if steer != nil {
		if err = <-steer; err != nil {
			t.Fatal(err)
		}
	}
	result := codexTestResult(t, s, StatusCompleted)
	if !strings.Contains(user.String(), "next") || !strings.Contains(text.String(), "P2_OK") || result.Output != text.String() || result.Usage[opts.Model].Output == 0 {
		t.Fatalf("result=%+v, text=%q user=%q", result, text.String(), user.String())
	}
}
