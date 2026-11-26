package daemon

import (
	"net/url"
	"testing"
	"time"
)

func TestTaskWakeupURL(t *testing.T) {
	raw, err := taskWakeupURL("http://localhost:8080/", []string{"runtime-b", "runtime-a"}, "daemon-1")
	if err != nil {
		t.Fatalf("taskWakeupURL: %v", err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if u.Scheme != "ws" {
		t.Fatalf("scheme = %q, want ws", u.Scheme)
	}
	if u.Path != "/api/daemon/ws" {
		t.Fatalf("path = %q", u.Path)
	}
	query := u.Query()
	if got := query.Get("runtime_ids"); got != "runtime-a,runtime-b" {
		t.Fatalf("runtime_ids = %q, want sorted list", got)
	}
	if got := query.Get("daemon_id"); got != "daemon-1" {
		t.Fatalf("daemon_id = %q", got)
	}
}

func TestTaskWakeupURLHTTPS(t *testing.T) {
	raw, err := taskWakeupURL("https://example.com/base", nil, "")
	if err != nil {
		t.Fatalf("taskWakeupURL: %v", err)
	}
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if u.Scheme != "wss" || u.Path != "/base/api/daemon/ws" {
		t.Fatalf("url = %s", raw)
	}
	if u.Query().Get("runtime_ids") != "" || u.Query().Get("daemon_id") != "" {
		t.Fatalf("unexpected query: %s", u.RawQuery)
	}
}

func TestJitterDurationWithinBounds(t *testing.T) {
	for _, d := range []time.Duration{time.Second, 10 * time.Second, 30 * time.Second} {
		for i := 0; i < 100; i++ {
			got := jitterDuration(d)
			if got < d-d/5 || got > d+d/5 {
				t.Fatalf("jitterDuration(%v) = %v", d, got)
			}
		}
	}
}
