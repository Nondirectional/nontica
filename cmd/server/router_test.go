package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"nontica/internal/config"
	"nontica/internal/handler"
)

// TestRemovedTopLevelRoutesAre404 pins AC10: the pre-workspace routes must be
// a plain 404 (not chi's 405, which the CORS `Options("/*")` catch-all would
// otherwise produce), with and without auth configured.
func TestRemovedTopLevelRoutesAre404(t *testing.T) {
	for _, token := range []string{"", "secret"} {
		r := router(&handler.Handler{}, config.Config{HumanToken: token})
		for _, path := range []string{
			"/api/tasks", "/api/tasks/abc", "/api/tasks/abc/messages",
			"/api/issues", "/api/issues/abc/runs",
			"/api/agents", "/api/agents/nino",
			"/api/runtimes", "/api/ws",
		} {
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodDelete} {
				req := httptest.NewRequest(method, path, strings.NewReader("{}"))
				if token != "" {
					req.Header.Set("Authorization", "Bearer "+token)
				}
				rec := httptest.NewRecorder()
				r.ServeHTTP(rec, req)
				if rec.Code != http.StatusNotFound {
					t.Errorf("%s %s (token=%q): got %d, want 404", method, path, token, rec.Code)
				}
			}
		}
	}
}

// TestWorkspaceRoutesStillNeedAuth guards the tombstone block against being
// mounted before HumanAuth: the live workspace routes keep rejecting a
// token-less request when a token is configured.
func TestWorkspaceRoutesStillNeedAuth(t *testing.T) {
	r := router(&handler.Handler{}, config.Config{HumanToken: "secret"})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/workspaces", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /api/workspaces without token: got %d, want 401", rec.Code)
	}
	// The conversation routes sit behind the same HumanAuth middleware.
	ws := "11111111-1111-4111-8111-111111111111"
	for _, path := range []string{
		"/api/workspaces/" + ws + "/conversations",
		"/api/workspaces/" + ws + "/conversations/" + ws + "/messages",
	} {
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("GET %s without token: got %d, want 401", path, rec.Code)
		}
	}
}

// TestWorkspaceWebSocketAcceptsQueryToken pins the browser dial path: the UI's
// WebSocket cannot send an Authorization header, so the workspace socket must
// accept the token as ?token= (and still 401 without any). The socket used to
// sit inside the HumanAuth group, whose header-only check rejected every
// browser dial once a human_token was configured — the UI then sat on
// 「重连中」forever.
func TestWorkspaceWebSocketAcceptsQueryToken(t *testing.T) {
	r := router(&handler.Handler{}, config.Config{HumanToken: "secret"})
	ws := "11111111-1111-4111-8111-111111111111"
	upgrade := func(url string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, url, nil)
		req.Header.Set("Connection", "Upgrade")
		req.Header.Set("Upgrade", "websocket")
		req.Header.Set("Sec-WebSocket-Version", "13")
		req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		r.ServeHTTP(rec, req)
		return rec
	}
	// Without any token the two auth layers must reject (401), never fall
	// through to the workspace lookup (which would answer 404 for an unknown id).
	if rec := upgrade("/api/workspaces/" + ws + "/ws"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("ws without token: got %d, want 401", rec.Code)
	}
	// With the token as a query parameter both auth layers pass. The test
	// Handler has no DB, so RequireWorkspace's lookup is recovered into a 500
	// (not an auth rejection) — anything but 401 proves the dial got past the
	// header-only HumanAuth that used to guard this route.
	if rec := upgrade("/api/workspaces/" + ws + "/ws?token=secret"); rec.Code == http.StatusUnauthorized {
		t.Fatalf("ws with ?token: still rejected by auth: %d %s", rec.Code, rec.Body.String())
	}
	// A wrong token is rejected.
	if rec := upgrade("/api/workspaces/" + ws + "/ws?token=wrong"); rec.Code != http.StatusUnauthorized {
		t.Fatalf("ws with wrong ?token: got %d, want 401", rec.Code)
	}
}
