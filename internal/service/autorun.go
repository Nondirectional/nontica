package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	db "nontica/pkg/db/generated"
)

// maxAutoRunInFlight bounds the workspace schedule knob so one workspace
// cannot flood the runtimes.
const maxAutoRunInFlight = 10

// defaultAutoRunMaxInFlight is what an absent max_in_flight resolves to. It
// matches the desktop form default (prd D4) so the UI never shows a budget
// the scheduler does not apply.
const defaultAutoRunMaxInFlight = 2

// AutoRunConfig mirrors workspace.auto_run_config (idle auto-run schedule,
// 12-02-idle-auto-run). Stored as JSONB; a missing "enabled" key means the
// schedule is off — matching the column default '{}'.
type AutoRunConfig struct {
	Enabled     bool           `json:"enabled"`
	Timezone    string         `json:"timezone"`
	MaxInFlight int            `json:"max_in_flight"`
	Busy        []BusyInterval `json:"busy"`
}

// BusyInterval is a weekly recurring window during which the scheduler must
// not enqueue runs. Days are ISO weekdays (1=Monday .. 7=Sunday). Start/End
// are strict 24h HH:MM; End <= Start spans midnight into the next day.
// Start == End covers nothing (a zero-length window).
type BusyInterval struct {
	Days  []int  `json:"days"`
	Start string `json:"start"`
	End   string `json:"end"`
}

// IsIdleAt reports whether the workspace schedule allows enqueueing a run at
// now: the schedule must be enabled, now must fall outside every busy window
// whose day-of-week covers the (possibly midnight-spanning) instant.
func IsIdleAt(cfg AutoRunConfig, now time.Time) bool {
	if !cfg.Enabled {
		return false
	}

	tz, err := time.LoadLocation(cfg.Timezone)
	if err != nil {
		// ValidateAutoRunConfig rejects unparseable zones; an unknown one that
		// slipped in (e.g. edited out-of-band) is treated as never idle, with
		// a warning logged so the silent-forever-busy symptom is diagnosable.
		slog.Warn("auto-run: unparseable timezone, treating as never idle",
			"timezone", cfg.Timezone, "error", err)
		return false
	}
	local := now.In(tz)

	for _, b := range cfg.Busy {
		start, err := parseHHMM(b.Start)
		if err != nil {
			continue
		}
		end, err := parseHHMM(b.End)
		if err != nil {
			continue
		}
		minutes := local.Hour()*60 + local.Minute()
		wraps := end < start // end == start covers nothing
		for _, day := range b.Days {
			if isoWeekday(local, day) {
				// The window's own day: a normal window covers [start, end),
				// a wrap window covers [start, 24:00).
				if minutes >= start && (minutes < end || wraps) {
					return false
				}
			}
			if wraps && isoWeekday(local, day%7+1) && minutes < end {
				// A wrap window spills into its next calendar day: the tail
				// [00:00, end) is still busy (AC3: Sat 23:00–02:00 makes
				// Sunday 01:00 busy).
				return false
			}
		}
	}
	return true
}

// isoWeekday reports whether local's ISO weekday (1=Mon..7=Sun) equals day.
func isoWeekday(local time.Time, day int) bool {
	return int(local.Weekday()+6)%7+1 == day
}

// parseHHMM parses a strict 24h "HH:MM" clock time into minutes since
// midnight. Every character is checked by hand: Sscanf's %02d silently
// accepts "9:00" and "12:5a".
func parseHHMM(s string) (int, error) {
	if len(s) != 5 || s[2] != ':' {
		return 0, fmt.Errorf("invalid time %q: expected HH:MM", s)
	}
	for _, i := range [4]int{0, 1, 3, 4} {
		if s[i] < '0' || s[i] > '9' {
			return 0, fmt.Errorf("invalid time %q: expected HH:MM", s)
		}
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	if h > 23 || m > 59 {
		return 0, fmt.Errorf("invalid time %q: out of range", s)
	}
	return h*60 + m, nil
}

// ValidateAutoRunConfig decodes and validates the raw JSON object a client
// sent for workspace.auto_run_config. Unknown top-level keys are rejected so
// typos (e.g. "maxinflight") fail loudly instead of silently no-oping.
func ValidateAutoRunConfig(raw []byte) (AutoRunConfig, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return AutoRunConfig{}, fmt.Errorf("auto_run_config must be a JSON object")
	}
	allowed := map[string]bool{"enabled": true, "timezone": true, "max_in_flight": true, "busy": true}
	for k := range keys {
		if !allowed[k] {
			return AutoRunConfig{}, fmt.Errorf("auto_run_config: unknown key %q", k)
		}
	}

	var cfg AutoRunConfig
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return AutoRunConfig{}, fmt.Errorf("auto_run_config: %v", err)
	}

	tz := cfg.Timezone
	if tz == "" {
		tz = "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return AutoRunConfig{}, fmt.Errorf("auto_run_config: unknown timezone %q", cfg.Timezone)
	}
	cfg.Timezone = tz

	if cfg.MaxInFlight == 0 {
		if _, present := keys["max_in_flight"]; present {
			// An explicit 0 is out of range (AC1); an absent key defaults to 2,
			// the same value the desktop form seeds (prd D4).
			return AutoRunConfig{}, fmt.Errorf("auto_run_config: max_in_flight must be between 1 and %d", maxAutoRunInFlight)
		}
		cfg.MaxInFlight = defaultAutoRunMaxInFlight
	}
	if cfg.MaxInFlight < 1 || cfg.MaxInFlight > maxAutoRunInFlight {
		return AutoRunConfig{}, fmt.Errorf("auto_run_config: max_in_flight must be between 1 and %d", maxAutoRunInFlight)
	}

	for i, b := range cfg.Busy {
		if err := validateBusyInterval(b); err != nil {
			return AutoRunConfig{}, fmt.Errorf("auto_run_config: busy[%d]: %v", i, err)
		}
	}
	return cfg, nil
}

func validateBusyInterval(b BusyInterval) error {
	if len(b.Days) == 0 {
		return fmt.Errorf("days must list at least one ISO weekday (1=Mon..7=Sun)")
	}
	seen := make(map[int]bool, len(b.Days))
	for _, d := range b.Days {
		if d < 1 || d > 7 {
			return fmt.Errorf("days must be ISO weekdays 1=Mon..7=Sun, got %d", d)
		}
		if seen[d] {
			return fmt.Errorf("days contains duplicate %d", d)
		}
		seen[d] = true
	}
	if _, err := parseHHMM(b.Start); err != nil {
		return err
	}
	if _, err := parseHHMM(b.End); err != nil {
		return err
	}
	return nil
}

var (
	ErrAutoWindow = errors.New("auto-run disabled or outside idle window")
	ErrAutoBudget = errors.New("auto-run workspace budget exhausted")
)

// AdmitAutoRun is called with the Issue locked, before inserting an automatic
// task. Read the count in a separate statement after any budget lock wait.
func AdmitAutoRun(ctx context.Context, q *db.Queries, workspace pgtype.UUID, clock func() time.Time) error {
	raw, err := q.LockAutoRunBudget(ctx, workspace)
	if err != nil {
		return err
	}
	cfg, err := ValidateAutoRunConfig(raw)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrAutoWindow, err)
	}
	if !IsIdleAt(cfg, clock()) {
		return ErrAutoWindow
	}
	active, err := q.CountActiveAutoRunTasks(ctx, workspace)
	if err != nil {
		return err
	}
	if active >= int64(cfg.MaxInFlight) {
		return ErrAutoBudget
	}
	return nil
}
