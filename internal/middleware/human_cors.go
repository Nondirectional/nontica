package middleware

import (
	"net/http"
	"net/url"
	"strings"
)

// HumanCORS makes the human API reachable from the desktop renderer.
//
// The packaged Electron renderer is loaded from file://, which Chromium treats
// as an opaque origin: it sends no Origin header and no preflight, so nothing
// here is needed for it. The dev-mode renderer (electron-vite on
// http://localhost:5173) does send Origin and preflights every JSON + Bearer
// request; without CORS headers those writes fail in development. The
// allow-list mirrors the WebSocket origin rule (allowLocalOrigin in
// internal/uiws): the desktop only ever loads from itself, and a remote-client
// desktop is still a file:// page talking to a distant server — the *page*
// origin, not the server address, is what gets allowed here.
//
// Requests without an Origin header (CLI, tests, file://) pass through
// untouched; disallowed origins get no CORS headers at all, which leaves the
// browser to block the response exactly as before. Mounted before HumanAuth in
// cmd/server (preflights carry no Authorization by browser rule), together with
// an explicit r.Options("/*") route — chi would otherwise answer OPTIONS with
// 405 before the middleware chain runs, which is what the browser hits first.
// A preflight from a foreign origin still gets no CORS headers (the explicit
// OPTIONS route then falls through to HumanAuth → 401); the browser blocks it
// either way, so no allowance is made.
func HumanCORS() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")
			if origin == "" || !allowedCORSHumanOrigin(origin) {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Add("Vary", "Origin")
			if r.Method == http.MethodOptions && r.Header.Get("Access-Control-Request-Method") != "" {
				// Every method the human API routes use. A missing one here does
				// not produce a 4xx the caller can see: the browser refuses to send
				// the request at all and fetch() rejects with "Failed to fetch".
				w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
				w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// allowedCORSHumanOrigin admits the renderer origins that can legitimately
// talk to this server: loopback http(s) pages (dev server) only. file://
// never appears here in practice (no Origin header is sent) and is therefore
// not listed; a remote desktop's own origin is still one of these.
func allowedCORSHumanOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	host := u.Hostname()
	return host == "127.0.0.1" || host == "localhost" || host == "::1" || strings.HasSuffix(host, ".localhost")
}
