package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// newAuthWSHarness wraps a downstream handler that records whether it ran.
func newAuthWSHarness(token string, hit *bool) http.Handler {
	return HumanAuthWS(token)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		*hit = true
	}))
}

func do(r http.Handler, header, query string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/api/ws"+query, nil)
	if header != "" {
		req.Header.Set("Authorization", header)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestHumanAuthWSNoConfiguredTokenPassesEverything(t *testing.T) {
	hit := false
	h := newAuthWSHarness("", &hit)

	if rec := do(h, "", ""); rec.Code != http.StatusOK || !hit {
		t.Fatalf("no token configured, no credentials: code=%d hit=%v, want 200/true", rec.Code, hit)
	}
	hit = false
	if rec := do(h, "Bearer garbage", ""); rec.Code != http.StatusOK || !hit {
		t.Fatalf("no token configured, junk header: code=%d hit=%v, want 200/true", rec.Code, hit)
	}
}

func TestHumanAuthWSBearerHeader(t *testing.T) {
	hit := false
	h := newAuthWSHarness("secret", &hit)

	rec := do(h, "Bearer secret", "")
	if rec.Code != http.StatusOK || !hit {
		t.Fatalf("correct bearer header: code=%d hit=%v, want 200/true", rec.Code, hit)
	}
}

func TestHumanAuthWSQueryTokenFallback(t *testing.T) {
	hit := false
	h := newAuthWSHarness("secret", &hit)

	// The browser WebSocket API cannot set headers; ?token= is the
	// documented fallback.
	rec := do(h, "", "?token=secret")
	if rec.Code != http.StatusOK || !hit {
		t.Fatalf("correct query token: code=%d hit=%v, want 200/true", rec.Code, hit)
	}
}

func TestHumanAuthWSRejects(t *testing.T) {
	cases := []struct {
		name   string
		header string
		query  string
	}{
		{"missing everything", "", ""},
		{"wrong header", "Bearer nope", ""},
		{"wrong query token", "", "?token=nope"},
		{"junk scheme", "Basic secret", ""},
		{"empty bearer", "Bearer ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			hit := false
			h := newAuthWSHarness("secret", &hit)
			rec := do(h, tc.header, tc.query)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("code = %d, want 401", rec.Code)
			}
			if hit {
				t.Fatal("downstream handler ran on a rejected request")
			}
			if body := rec.Body.String(); body != `{"error":"unauthorized"}` {
				t.Fatalf("body = %q, want the unauthorized JSON", body)
			}
		})
	}
}

// TestHumanAuthWSHeaderWinsOverQuery: a present-but-wrong Authorization
// header is not rescued by a correct ?token= — the header takes priority and
// its verdict is final.
func TestHumanAuthWSHeaderWinsOverQuery(t *testing.T) {
	hit := false
	h := newAuthWSHarness("secret", &hit)
	rec := do(h, "Bearer wrong", "?token=secret")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("code = %d, want 401 (header verdict must be final)", rec.Code)
	}
	if hit {
		t.Fatal("downstream handler ran on a rejected request")
	}
}
