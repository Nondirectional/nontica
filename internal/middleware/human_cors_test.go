package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func corsHarness(hit *bool) http.Handler {
	return HumanCORS()(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*hit = true
		w.WriteHeader(http.StatusOK)
	}))
}

func corsRequest(h http.Handler, method, path, origin string, preflightHeaders map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	for k, v := range preflightHeaders {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHumanCORSAllowsLoopbackPreflight(t *testing.T) {
	hit := false
	h := corsHarness(&hit)
	rec := corsRequest(h, http.MethodOptions, "/api/tasks", "http://localhost:5173", map[string]string{
		"Access-Control-Request-Method":  "POST",
		"Access-Control-Request-Headers": "authorization,content-type",
	})
	if rec.Code != http.StatusNoContent || hit {
		t.Fatalf("preflight must short-circuit with 204 and not reach the handler: code=%d hit=%v", rec.Code, hit)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("Allow-Origin must echo the loopback origin, got %q", got)
	}
	if rec.Header().Get("Access-Control-Allow-Headers") == "" || rec.Header().Get("Access-Control-Allow-Methods") == "" {
		t.Fatal("Allow-Headers / Allow-Methods must be set on preflight")
	}
}

func TestHumanCORSAllowsLoopbackGetWithOrigin(t *testing.T) {
	hit := false
	h := corsHarness(&hit)
	for _, origin := range []string{"http://127.0.0.1:5173", "http://[::1]:5173", "http://nontica.localhost"} {
		rec := corsRequest(h, http.MethodGet, "/api/runtimes", origin, nil)
		if rec.Code != http.StatusOK || !hit || rec.Header().Get("Access-Control-Allow-Origin") != origin {
			t.Fatalf("origin %s: code=%d hit=%v allow=%q", origin, rec.Code, hit, rec.Header().Get("Access-Control-Allow-Origin"))
		}
		hit = false
	}
}

func TestHumanCORSLeavesForeignOriginsAlone(t *testing.T) {
	hit := false
	h := corsHarness(&hit)
	// A page on another host must get no CORS headers (the browser blocks the
	// response) — and the request itself still reaches the handler unchanged,
	// because a non-browser client sending a stray Origin is not our business.
	rec := corsRequest(h, http.MethodGet, "/api/runtimes", "https://evil.example", nil)
	if rec.Code != http.StatusOK || !hit || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("foreign origin: code=%d hit=%v allow=%q", rec.Code, hit, rec.Header().Get("Access-Control-Allow-Origin"))
	}
	rec = corsRequest(h, http.MethodOptions, "/api/tasks", "https://evil.example", map[string]string{"Access-Control-Request-Method": "POST"})
	if rec.Code != http.StatusOK {
		t.Fatalf("foreign preflight must not be answered by us (chi/handler decides), got %d", rec.Code)
	}
}

func TestHumanCORSPassesThroughWithoutOrigin(t *testing.T) {
	hit := false
	h := corsHarness(&hit)
	rec := corsRequest(h, http.MethodPost, "/api/tasks", "", nil)
	if rec.Code != http.StatusOK || !hit || rec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("no Origin: code=%d hit=%v allow=%q", rec.Code, hit, rec.Header().Get("Access-Control-Allow-Origin"))
	}
}
