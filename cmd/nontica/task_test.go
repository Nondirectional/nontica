package main

import (
	"net/http"
	"strings"
	"testing"
)

// The archive/restore routes are answered by fakeConversationAPI.handler
// (conversation_test.go); these tests only assert the HTTP shape (method,
// path, query string) and the printed line.

func TestTaskArchiveDeletesAndPrints(t *testing.T) {
	f := &fakeConversationAPI{}
	out, err := runConversationCmd(t, f, "task", "archive", "t1")
	if err != nil {
		t.Fatalf("task archive: err = %v, out = %s", err, out)
	}
	joined := strings.Join(f.paths, "\n")
	if !strings.Contains(joined, "DELETE /api/workspaces/ws1/tasks/t1") {
		t.Fatalf("paths = %s", joined)
	}
	if !strings.Contains(out, "任务 t1 已归档") {
		t.Fatalf("out = %q", out)
	}
}

// TestTaskArchiveConflict pins the 409 passthrough: the CLI surfaces the
// server's error message verbatim and exits non-zero (client.go wraps it as
// "server returned 409: <message>").
func TestTaskArchiveConflict(t *testing.T) {
	f := &fakeConversationAPI{taskArchiveStatus: http.StatusConflict}
	_, err := runConversationCmd(t, f, "task", "archive", "t1")
	if err == nil {
		t.Fatal("task archive on 409 must fail")
	}
	if got := err.Error(); got != "server returned 409: task is not terminal; cancel it first" {
		t.Fatalf("err = %q", got)
	}
	joined := strings.Join(f.paths, "\n")
	if !strings.Contains(joined, "DELETE /api/workspaces/ws1/tasks/t1") {
		t.Fatalf("paths = %s", joined)
	}
}

func TestTaskRestorePosts(t *testing.T) {
	f := &fakeConversationAPI{}
	out, err := runConversationCmd(t, f, "task", "restore", "t1")
	if err != nil {
		t.Fatalf("task restore: err = %v, out = %s", err, out)
	}
	joined := strings.Join(f.paths, "\n")
	if !strings.Contains(joined, "POST /api/workspaces/ws1/tasks/t1/restore") {
		t.Fatalf("paths = %s", joined)
	}
	if !strings.Contains(out, "任务 t1 已恢复") {
		t.Fatalf("out = %q", out)
	}
}

func TestTaskListArchivedFlag(t *testing.T) {
	f := &fakeConversationAPI{}
	if _, err := runConversationCmd(t, f, "task", "list", "--archived"); err != nil {
		t.Fatalf("task list --archived: err = %v", err)
	}
	joined := strings.Join(f.paths, "\n")
	if !strings.Contains(joined, "archived=1") {
		t.Fatalf("--archived must append archived=1: paths = %s", joined)
	}

	f = &fakeConversationAPI{}
	if _, err := runConversationCmd(t, f, "task", "list"); err != nil {
		t.Fatalf("task list: err = %v", err)
	}
	joined = strings.Join(f.paths, "\n")
	if strings.Contains(joined, "archived=") {
		// Default stays byte-identical to the pre-archive behaviour: no
		// archived parameter at all (the server tri-state treats unset as
		// "list everything").
		t.Fatalf("default task list must not send archived: paths = %s", joined)
	}
}

func TestConversationRestorePosts(t *testing.T) {
	f := &fakeConversationAPI{}
	out, err := runConversationCmd(t, f, "conversation", "restore", "c1")
	if err != nil {
		t.Fatalf("conversation restore: err = %v, out = %s", err, out)
	}
	joined := strings.Join(f.paths, "\n")
	if !strings.Contains(joined, "POST /api/workspaces/ws1/conversations/c1/restore") {
		t.Fatalf("paths = %s", joined)
	}
	if !strings.Contains(out, "conversation c1 restored") {
		t.Fatalf("out = %q", out)
	}
}

func TestConversationListArchivedFlag(t *testing.T) {
	f := &fakeConversationAPI{}
	if _, err := runConversationCmd(t, f, "conversation", "list", "--archived"); err != nil {
		t.Fatalf("conversation list --archived: err = %v", err)
	}
	joined := strings.Join(f.paths, "\n")
	if !strings.Contains(joined, "archived=1") {
		t.Fatalf("--archived must append archived=1: paths = %s", joined)
	}

	f = &fakeConversationAPI{}
	if _, err := runConversationCmd(t, f, "conversation", "list"); err != nil {
		t.Fatalf("conversation list: err = %v", err)
	}
	joined = strings.Join(f.paths, "\n")
	if strings.Contains(joined, "archived=") {
		t.Fatalf("default conversation list must not send archived: paths = %s", joined)
	}
}
