package middleware

import (
	"crypto/subtle"
	"net/http"
)

// HumanAuth guards the human API with an optional static bearer token.
//
// An empty configured token disables the check: the MVP listens on loopback by
// default, and requiring a secret for local development would only push people
// to hardcode one. When a token is configured the comparison is constant-time.
func HumanAuth(token string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if token == "" {
				next.ServeHTTP(w, r)
				return
			}
			provided, ok := bearerToken(r.Header.Get("Authorization"))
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
