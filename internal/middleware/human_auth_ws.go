package middleware

import (
	"crypto/subtle"
	"net/http"
)

// HumanAuthWS guards the human WebSocket endpoint (GET /api/ws).
//
// It mirrors HumanAuth with one addition: the browser WebSocket API cannot
// set custom headers, so a configured token may also arrive as a ?token=
// query parameter. The Authorization header wins when both are present. The
// check runs before the upgrade, so a denied client gets a plain 401.
func HumanAuthWS(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if token == "" {
				next.ServeHTTP(w, r)
				return
			}
			provided, ok := bearerToken(r.Header.Get("Authorization"))
			if !ok {
				// Browsers cannot send the header; the query parameter is
				// the documented fallback for WebSocket dials.
				provided = r.URL.Query().Get("token")
				ok = provided != ""
			}
			if !ok || subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":"unauthorized"}`))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
