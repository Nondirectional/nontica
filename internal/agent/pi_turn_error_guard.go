// Adapted from multica server/pkg/agent/pi.go (piTurnErrorGuard)
// (https://github.com/multica-ai/multica), Copyright Index Labs (Hong Kong) Limited.

package agent

import (
	"sync"
	"time"
)

// defaultPiTurnErrorGrace is the recovery window Pi gets after reporting a
// provider error without exiting. Pi reports the same turn_end stopReason
// before automatic retries, so the error cannot be treated as terminal at
// once. Ten minutes matches the existing provider-specific semantic-idle
// precedent while remaining far below the daemon's two-hour fallback.
const defaultPiTurnErrorGrace = 10 * time.Minute

// piTurnErrorGuard owns the only timer associated with a pending Pi turn
// error. The stream goroutine records protocol activity; the timer callback
// invokes the execution's bounded stop path after re-checking the state. It
// never emits a Message, so observing the provider error cannot refresh the
// daemon's independent lastActivityAt watchdog clock.
type piTurnErrorGuard struct {
	mu            sync.Mutex
	grace         time.Duration
	expireRun     func()
	timer         *time.Timer
	generation    uint64
	lastError     string
	inFlightTools int
	graceExpired  bool
	terminal      bool
	stopped       bool
}

func newPiTurnErrorGuard(grace time.Duration, expireRun func()) *piTurnErrorGuard {
	return &piTurnErrorGuard{grace: grace, expireRun: expireRun}
}

// observeEvent records a parseable Pi protocol event. Recovery events clear a
// stale provider error; every other event gives an unresolved error a fresh
// grace window. Tool accounting is kept inside the adapter so an error timer
// can never terminate a tool that is still in flight.
func (g *piTurnErrorGuard) observeEvent(eventType string) {
	if eventType == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}

	switch eventType {
	case "turn_start", "auto_retry_start":
		g.clearErrorLocked()
		return
	case "tool_execution_start":
		g.inFlightTools++
	case "tool_execution_end":
		if g.inFlightTools > 0 {
			g.inFlightTools--
		}
	}
	g.rearmLocked()
}

func (g *piTurnErrorGuard) record(errText string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	g.lastError = errText
	g.rearmLocked()
}

func (g *piTurnErrorGuard) clear() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.stopped {
		return
	}
	g.clearErrorLocked()
}

func (g *piTurnErrorGuard) clearErrorLocked() {
	g.lastError = ""
	g.generation++
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
}

func (g *piTurnErrorGuard) rearmLocked() {
	if g.lastError == "" || g.stopped {
		return
	}
	g.generation++
	generation := g.generation
	if g.timer != nil {
		g.timer.Stop()
	}
	g.timer = time.AfterFunc(g.grace, func() {
		g.expire(generation)
	})
}

func (g *piTurnErrorGuard) expire(generation uint64) {
	g.mu.Lock()
	if g.stopped || generation != g.generation || g.lastError == "" {
		g.mu.Unlock()
		return
	}
	g.timer = nil
	if g.inFlightTools > 0 {
		g.mu.Unlock()
		return
	}
	g.graceExpired = true
	g.stopped = true
	expireRun := g.expireRun
	g.mu.Unlock()

	// The callback owns both process-tree cancellation and the adapter's local
	// pipes. terminal remains false until the result goroutine has escaped its
	// scanner/Wait path and can publish a Result, so a liveness watcher can never
	// mistake "we decided to stop" for "finalization is guaranteed to finish".
	expireRun()
}

func (g *piTurnErrorGuard) finish() (lastError string, graceExpired bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.stopped = true
	g.generation++
	if g.timer != nil {
		g.timer.Stop()
		g.timer = nil
	}
	return g.lastError, g.graceExpired
}

func (g *piTurnErrorGuard) markTerminal() {
	g.mu.Lock()
	g.terminal = true
	g.mu.Unlock()
}

func (g *piTurnErrorGuard) terminalObserved() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.terminal
}
