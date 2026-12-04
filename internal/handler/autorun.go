package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"nontica/internal/service"
	db "nontica/pkg/db/generated"
)

// maxAutoRunInFlight bounds the workspace schedule knob so one workspace
// cannot flood the runtimes.
const maxAutoRunInFlight = 10

// defaultAutoRunMaxInFlight is what an absent max_in_flight resolves to. It
// matches the desktop form default (prd D4) so the UI never shows a budget
// the scheduler does not apply.
const defaultAutoRunMaxInFlight = 2

// taskSourceAuto marks scheduler-created runs (014); the CHECK constraint
// on task.source names it next to api and cli.
const taskSourceAuto = "auto"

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
		// validateAutoRunConfig rejects unparseable zones; an unknown one that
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

// validateAutoRunConfig decodes and validates the raw JSON object a client
// sent for workspace.auto_run_config. Unknown top-level keys are rejected so
// typos (e.g. "maxinflight") fail loudly instead of silently no-oping.
func validateAutoRunConfig(raw []byte) (AutoRunConfig, error) {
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

// EnqueueAutoRun creates one scheduler-owned run (task.source = 'auto') for
// an open auto_run issue (R5.1): the prompt is the issue's first member
// comment — the description is its read-only projection (R5.4) — and the run
// is linked to that comment like any comment-triggered run. The scheduler
// writes no comment of its own; the unattended brief is the daemon's (the
// run carries source='auto'). Everything else (cwd / project / workspace /
// agent fallback chain) is inherited like a human-issued run. It writes no
// HTTP response; the caller (startAutoRunScheduler) logs failures per issue.
func (h *Handler) EnqueueAutoRun(ctx context.Context, ws db.Workspace, issue db.Issue) (db.Task, error) {
	first, err := h.DB.GetFirstMemberComment(ctx, issue.ID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return db.Task{}, fmt.Errorf("issue first comment: %w", err)
	}
	prompt := strings.TrimSpace(first.Body)
	if err != nil || prompt == "" {
		// Pre-12-03 issues have a description but no first comment; create
		// one on the fly so the timeline starts where the run starts.
		prompt = issue.Title
		if desc := strings.TrimSpace(issue.Description); desc != "" {
			prompt += "\n\n" + desc
		}
		first, err = h.DB.InsertIssueComment(ctx, db.InsertIssueCommentParams{
			IssueID:    issue.ID,
			AuthorType: service.CommentAuthorMember,
			Type:       service.CommentTypeComment,
			Body:       prompt,
			Dispatch:   service.CommentDispatchNone,
		})
		if err != nil {
			return db.Task{}, fmt.Errorf("issue first comment insert: %w", err)
		}
	}
	// The issue's default agent stays the authority (a dangling id fails the
	// tick for this issue instead of silently falling back to the project's
	// agent — the 12-02 contract, pinned by TestAutoRunSchedulerRobustness).
	files := decodeContextFiles(issue.ContextFiles)
	normalised, _, err := validateContextFiles(files)
	if err != nil {
		return db.Task{}, fmt.Errorf("issue context files: %w", err)
	}
	return h.enqueueIssueRun(ctx, ws, issue, issueRunParams{
		AgentRawID:       uuidString(issue.DefaultAgentID),
		Source:           taskSourceAuto,
		Prompt:           prompt,
		ContextFiles:     normalised,
		TriggerCommentID: first.ID,
		AdvanceIssue:     true,
	})
}

// autoRunTick tops up one workspace: when the schedule says idle and the
// in-flight budget has room, enqueue runs for the oldest open auto_run
// issues. Windows are never cancelled at the edge (prd D2): runs already
// queued keep going. Returned error reports scheduler-level faults (config
// parse / queries); per-issue enqueue errors are logged and skipped.
func (h *Handler) AutoRunTick(ctx context.Context, ws db.Workspace, now time.Time) error {
	cfg, err := validateAutoRunConfig(ws.AutoRunConfig)
	if err != nil {
		// Stored configs were validated at write time; a broken one here was
		// edited out-of-band. Skip the workspace until a human fixes it.
		return fmt.Errorf("workspace %s: invalid auto_run_config: %w", uuidString(ws.ID), err)
	}
	if !IsIdleAt(cfg, now) {
		return nil
	}
	active, err := h.DB.CountActiveAutoRunTasks(ctx, ws.ID)
	if err != nil {
		return fmt.Errorf("workspace %s: count active auto-run tasks: %w", uuidString(ws.ID), err)
	}
	slots := int(cfg.MaxInFlight) - int(active)
	if slots <= 0 {
		return nil
	}
	issues, err := h.DB.ListOpenAutoRunIssues(ctx, ws.ID)
	if err != nil {
		return fmt.Errorf("workspace %s: list open auto-run issues: %w", uuidString(ws.ID), err)
	}
	for _, issue := range issues {
		if slots <= 0 {
			break
		}
		if _, err := h.EnqueueAutoRun(ctx, ws, issue); err != nil {
			// One broken issue must not starve the others (AC10).
			slog.Error("auto-run enqueue", "error", err,
				"workspace_id", uuidString(ws.ID), "issue_id", uuidString(issue.ID))
			continue
		}
		slots--
	}
	return nil
}
