package handler

import (
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5/pgtype"
)

// workspacesRootEnv lets a test (or an operator whose daemon runs on another
// machine) point the server at the same directory the daemon's
// `workspaces_root` names. The server only builds the path string here; the
// daemon is what creates the directory before pi starts.
const workspacesRootEnv = "NONTICA_WORKSPACES_ROOT"

// workspacesRoot returns the directory that hosts per-workspace working
// directories: $NONTICA_WORKSPACES_ROOT, else ~/.nontica/workspaces — the
// daemon's own default (`daemon.DefaultWorkspacesRoot`), so server and daemon
// agree without extra configuration on a single machine.
func workspacesRoot() string {
	if v := os.Getenv(workspacesRootEnv); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		// No home (service account without HOME): fall back to a relative
		// path rather than fail the send; the daemon's MkdirAll decides.
		return ".nontica/workspaces"
	}
	return filepath.Join(home, ".nontica", "workspaces")
}

// workspaceCwd is the working directory of a project-less conversation turn:
// <workspaces root>/<workspace id>. The daemon creates it on demand (only for
// tasks without a project), so a fresh workspace needs no setup.
func workspaceCwd(workspaceID pgtype.UUID) string {
	return filepath.Join(workspacesRoot(), uuidString(workspaceID))
}
