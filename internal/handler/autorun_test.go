package handler

import (
	"strings"
	"testing"
	"time"
)

// busyWeekday is the prd AC3 example schedule: weekdays 09:00–12:00 and
// 14:00–18:00 busy, in UTC.
func busyWeekday() AutoRunConfig {
	return AutoRunConfig{Enabled: true, Timezone: "UTC", Busy: []BusyInterval{
		{Days: []int{1, 2, 3, 4, 5}, Start: "09:00", End: "12:00"},
		{Days: []int{1, 2, 3, 4, 5}, Start: "14:00", End: "18:00"},
	}}
}

// busyCrossMidnight is the prd AC3 example: Saturdays 23:00 → 02:00 busy.
func busyCrossMidnight() AutoRunConfig {
	return AutoRunConfig{Enabled: true, Timezone: "UTC", Busy: []BusyInterval{
		{Days: []int{6}, Start: "23:00", End: "02:00"},
	}}
}

// TestIsIdleAt pins AC3: the schedule check runs in the configured timezone,
// busy windows cover [start, end), end <= start spans midnight into the next
// day, start == end covers nothing, and a disabled config is never idle.
func TestIsIdleAt(t *testing.T) {
	// 2026-11-30 is a Monday; 2026-12-05 a Saturday; 12-06 a Sunday.
	at := func(day int, hour, min int) time.Time {
		return time.Date(2026, 12, day, hour, min, 0, 0, time.UTC)
	}

	tests := []struct {
		name string
		cfg  AutoRunConfig
		now  time.Time
		want bool
	}{
		{"disabled is never idle", AutoRunConfig{Enabled: false, Timezone: "UTC", Busy: busyWeekday().Busy}, at(11, 12, 0), false},
		{"zero config is never idle", AutoRunConfig{}, at(11, 12, 0), false},
		{"empty busy is always idle", AutoRunConfig{Enabled: true, Timezone: "UTC"}, at(11, 9, 0), true},

		{"monday 08:59 is idle", busyWeekday(), at(11, 8, 59), true},
		{"monday 09:00 is busy", busyWeekday(), at(11, 9, 0), false},
		{"monday 11:59 is busy", busyWeekday(), at(11, 11, 59), false},
		{"monday 12:00 is idle", busyWeekday(), at(11, 12, 0), true},
		{"monday 13:59 is idle", busyWeekday(), at(11, 13, 59), true},
		{"monday 14:00 is busy", busyWeekday(), at(11, 14, 0), false},
		{"monday 17:59 is busy", busyWeekday(), at(11, 17, 59), false},
		{"monday 18:00 is idle", busyWeekday(), at(11, 18, 0), true},
		{"saturday 10:00 is idle", busyWeekday(), at(5, 10, 0), true},

		{"cross midnight: saturday 23:30 is busy", busyCrossMidnight(), at(5, 23, 30), false},
		{"cross midnight: sunday 01:00 is busy", busyCrossMidnight(), at(6, 1, 0), false},
		{"cross midnight: sunday 02:00 is idle", busyCrossMidnight(), at(6, 2, 0), true},
		{"cross midnight: unlisted tuesday 01:00 is idle", busyCrossMidnight(), at(1, 1, 0), true},

		{"start == end covers nothing", AutoRunConfig{Enabled: true, Timezone: "UTC", Busy: []BusyInterval{
			{Days: []int{1}, Start: "09:00", End: "09:00"},
		}}, at(11, 9, 0), true},

		// Asia/Shanghai is UTC+8: UTC Mon 22:30 is Tue 06:30 local. With the
		// local zone set the window edges land on different UTC instants than
		// a UTC-based check would compute — the rows fail a UTC-ignoring
		// implementation. Each comment names the Asia/Shanghai wall clock.
		{"shanghai: tue 06:30 local is idle (window starts 07:00)", AutoRunConfig{Enabled: true, Timezone: "Asia/Shanghai", Busy: []BusyInterval{
			{Days: []int{2}, Start: "07:00", End: "12:00"},
		}}, time.Date(2026, 11, 30, 22, 30, 0, 0, time.UTC), true}, // Tue 06:30 CST — before the 07:00 window
		{"shanghai: tue 07:30 local is busy", AutoRunConfig{Enabled: true, Timezone: "Asia/Shanghai", Busy: []BusyInterval{
			{Days: []int{2}, Start: "07:00", End: "12:00"},
		}}, time.Date(2026, 11, 30, 23, 30, 0, 0, time.UTC), false}, // Tue 07:30 CST
		{"shanghai: tue window ends 12:00 local is idle", AutoRunConfig{Enabled: true, Timezone: "Asia/Shanghai", Busy: []BusyInterval{
			{Days: []int{2}, Start: "07:00", End: "12:00"},
		}}, time.Date(2026, 12, 1, 4, 0, 0, 0, time.UTC), true}, // Tue 12:00 CST
		{"shanghai: mon 18:30 local is idle, utc check would say busy", AutoRunConfig{Enabled: true, Timezone: "Asia/Shanghai", Busy: []BusyInterval{
			{Days: []int{1}, Start: "09:00", End: "18:00"},
		}}, time.Date(2026, 11, 30, 10, 30, 0, 0, time.UTC), true}, // Mon 18:30 CST
		{"unparseable timezone is never idle", AutoRunConfig{Enabled: true, Timezone: "Mars/Olympus", Busy: []BusyInterval{
			{Days: []int{1}, Start: "07:00", End: "08:00"},
		}}, at(11, 7, 30), false},
		// The location is loaded BEFORE the busy list is consulted: a broken
		// zone is busy even with no busy windows (the desktop judge mirrors this).
		{"unparseable timezone with busy=[] is still never idle", AutoRunConfig{Enabled: true, Timezone: "Mars/Olympus"}, at(11, 7, 30), false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := IsIdleAt(tt.cfg, tt.now); got != tt.want {
				t.Fatalf("IsIdleAt(%s at %s) = %v, want %v", tt.name, tt.now.Format(time.RFC3339), got, tt.want)
			}
		})
	}
}

// TestParseHHMM pins the strict 24h HH:MM format (AC1): two-digit hour and
// minute, in range.
func TestParseHHMM(t *testing.T) {
	good := map[string]int{"00:00": 0, "09:00": 540, "23:59": 23*60 + 59, "12:05": 12*60 + 5}
	for in, want := range good {
		got, err := parseHHMM(in)
		if err != nil || got != want {
			t.Fatalf("parseHHMM(%q) = %d, %v; want %d, nil", in, got, err, want)
		}
	}
	for _, in := range []string{"25:00", "9:00", "9:05", "09:5", "12:60", "-1:00", "12:5a", "", "0900", "12"} {
		if got, err := parseHHMM(in); err == nil {
			t.Fatalf("parseHHMM(%q) = %d, want error", in, got)
		}
	}
}

// TestValidateAutoRunConfig pins AC1's validation rules at the unit level:
// unknown top-level keys, bad timezones, out-of-range max_in_flight and
// malformed busy rows are all rejected with a readable error.
func TestValidateAutoRunConfig(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want string // substring of the expected error, "" = must succeed
	}{
		{"empty object = off", `{}`, ""},
		{"minimal enabled", `{"enabled":true}`, ""},
		{"full valid config", `{"enabled":true,"timezone":"Asia/Shanghai","max_in_flight":3,"busy":[{"days":[1,5],"start":"09:00","end":"12:00"}]}`, ""},
		{"max_in_flight defaults to 2", `{"enabled":true}`, ""},
		{"unknown top-level key", `{"enabled":true,"maxinflight":2}`, `unknown key`},
		{"bad timezone", `{"enabled":true,"timezone":"Mars/Olympus"}`, `unknown timezone`},
		{"max_in_flight zero rejected", `{"enabled":true,"max_in_flight":0}`, `must be between`},
		{"max_in_flight eleven rejected", `{"enabled":true,"max_in_flight":11}`, `must be between`},
		{"max_in_flight ten accepted", `{"enabled":true,"max_in_flight":10}`, ""},
		{"max_in_flight string rejected", `{"enabled":true,"max_in_flight":"2"}`, `max_in_flight`},
		{"start 25:00 rejected", `{"enabled":true,"busy":[{"days":[1],"start":"25:00","end":"12:00"}]}`, `out of range`},
		{"start 9:00 rejected", `{"enabled":true,"busy":[{"days":[1],"start":"9:00","end":"12:00"}]}`, `expected HH:MM`},
		{"days with 0 rejected", `{"enabled":true,"busy":[{"days":[0],"start":"09:00","end":"12:00"}]}`, `ISO weekdays`},
		{"days with 8 rejected", `{"enabled":true,"busy":[{"days":[8],"start":"09:00","end":"12:00"}]}`, `ISO weekdays`},
		{"empty days rejected", `{"enabled":true,"busy":[{"days":[],"start":"09:00","end":"12:00"}]}`, `at least one`},
		{"duplicate days rejected", `{"enabled":true,"busy":[{"days":[1,1],"start":"09:00","end":"12:00"}]}`, `duplicate`},
		{"busy without days rejected", `{"enabled":true,"busy":[{"start":"09:00","end":"12:00"}]}`, `at least one`},
		{"cross midnight accepted", `{"enabled":true,"busy":[{"days":[6],"start":"23:00","end":"02:00"}]}`, ""},
		{"not an object", `[1,2]`, `must be a JSON object`},
		{"invalid json", `{`, `must be a JSON object`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := validateAutoRunConfig([]byte(tt.raw))
			if tt.want == "" {
				if err != nil {
					t.Fatalf("validateAutoRunConfig(%s) error = %v, want nil", tt.raw, err)
				}
				if tt.name == "max_in_flight defaults to 2" && cfg.MaxInFlight != defaultAutoRunMaxInFlight {
					t.Fatalf("absent max_in_flight = %d, want %d", cfg.MaxInFlight, defaultAutoRunMaxInFlight)
				}
				return
			}
			if err == nil {
				t.Fatalf("validateAutoRunConfig(%s) = %+v, want error containing %q", tt.raw, cfg, tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("validateAutoRunConfig(%s) error = %q, want containing %q", tt.raw, err.Error(), tt.want)
			}
		})
	}
}
