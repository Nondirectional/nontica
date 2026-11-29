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
