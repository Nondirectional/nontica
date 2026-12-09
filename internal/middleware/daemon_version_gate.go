// DaemonVersionGate (12-09-release-version-foundation, PRD R3.2 / design §5.2)
// rejects /api/daemon requests whose X-Client-Version header is an x.y.z
// version older than min, answering 426 Upgrade Required.
//
// Decision table (design §5.2):
//
//	min empty                          → pass, no log (gate closed)
//	header missing / "dev" / unparsable → pass + warn, rate-limited per raw value
//	Compare(v, min) >= 0               → pass, no log
//	Compare(v, min) < 0                → 426 + warn, rate-limited per raw value
//
// "dev" and anything unparsable ALWAYS pass: a dev build is by definition not a
// release (D7), and an unknown value is unknown, not old. The middleware must
// be mounted AFTER DaemonAuth so unauthenticated requests get 401 before the
// gate leaks that a version floor is configured at all.
package middleware

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"nontica/internal/version"
)

// warnInterval caps how often one value logs: old daemons (F4) retry forever
// without backoff, so an unlogged-every-request policy would flood the server
// log with one line per poll.
const warnInterval = 60 * time.Second

// versionGate is one gate instance: the parsed floor plus the shared
// rate-limit state (header value → unix second of the last log emitted for
// it). Entry count is bounded by the number of distinct bad versions in a
// cluster (a handful), so there is no eviction.
type versionGate struct {
	minV    version.V
	log     *slog.Logger
	lastLog sync.Map // string → *int64
}

// DaemonVersionGate builds the middleware for the given minimum version. min
// is already validated by config.Load; a value that fails Parse anyway (never
// happens in the wired path) closes the gate instead of rejecting everyone —
// fail-open matches the "unknown ≠ old" rule above.
func DaemonVersionGate(min string, log *slog.Logger) func(http.Handler) http.Handler {
	g := &versionGate{log: log}
	if v, ok := version.Parse(min); ok {
		g.minV = v
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if g.minV == (version.V{}) {
				// Gate closed (min empty or unparsable): pass without even
				// touching the header, so a server with no floor configured
				// behaves exactly as before.
				next.ServeHTTP(w, r)
				return
			}

			raw := r.Header.Get("X-Client-Version")
			v, ok := version.Parse(raw)
			if !ok {
				// Missing header, "dev", or garbage: unknown, not old — pass
				// with a rate-limited warn so operators can see old daemons.
				g.warnOnce(raw, "daemon version unknown; gate passes it (upgrade the daemon to report x.y.z)")
				next.ServeHTTP(w, r)
				return
			}
			if version.Compare(v, g.minV) >= 0 {
				next.ServeHTTP(w, r)
				return
			}
			g.warnOnce(raw, "daemon version too old; rejected with 426")
			writeVersionRejected(w, raw, g.minV.String())
		})
	}
}

// writeVersionRejected answers 426 with the actionable body, the retry hint
// for the new daemon's wait loop, and the floor as a machine-readable header
// (the body text is prose; the header is the parseable contract).
func writeVersionRejected(w http.ResponseWriter, got, min string) {
	body, _ := json.Marshal(map[string]string{
		"error": "daemon version " + got + " is too old; minimum is " + min,
	})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "60")
	w.Header().Set("X-Nontica-Min-Daemon-Version", min)
	w.WriteHeader(http.StatusUpgradeRequired)
	_, _ = w.Write(body)
}

// warnOnce logs at most one line per warnInterval for the same raw value.
func (g *versionGate) warnOnce(value, msg string) {
	now := time.Now().Unix()
	// LoadOrStore: first caller wins the insert (and logs); later callers
	// update the stored second when the 60s window has passed.
	pAny, loaded := g.lastLog.LoadOrStore(value, &now)
	if !loaded {
		g.log.Warn(msg, "daemon_version", value, "minimum", g.minV.String())
		return
	}
	p := pAny.(*int64)
	if now-*p < int64(warnInterval.Seconds()) {
		return
	}
	*p = now
	g.log.Warn(msg, "daemon_version", value, "minimum", g.minV.String())
}
