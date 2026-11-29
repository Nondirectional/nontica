package handler

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/jackc/pgx/v5/pgtype"
)

// workspacesRootEnv lets a test (or an operator whose daemon runs on another
// machine) point the server at the same directory the daemon's
// `workspaces_root` names. The server only builds the path string here; the
// daemon is what creates the directory before pi starts.
const workspacesRootEnv = "NONTICA_WORKSPACES_ROOT"

// ErrNoHomeDir reports that the workspaces root could not be derived because
// the server process has no home directory (service account without HOME and
// no NONTICA_WORKSPACES_ROOT override). The daemon fails its own config load
// in that case (daemon.DefaultWorkspacesRoot), so a silent relative-path
// fallback here would only desync the two sides: sending a turn with a cwd
// the daemon will never find. SendMessage turns this into a 503.
var ErrNoHomeDir = errors.New("workspaces root is not derivable: no home directory and " + workspacesRootEnv + " is unset")

// workspacesRoot returns the directory that hosts per-workspace working
// directories: $NONTICA_WORKSPACES_ROOT, else ~/.nontica/workspaces — the
// daemon's own default (`daemon.DefaultWorkspacesRoot`), so server and daemon
// agree without extra configuration on a single machine.
func workspacesRoot() (string, error) {
	if v := os.Getenv(workspacesRootEnv); v != "" {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrNoHomeDir, err)
	}
	return filepath.Join(home, ".nontica", "workspaces"), nil
}

// workspaceCwd is the working directory of a project-less conversation turn:
// <workspaces root>/<workspace id>. The daemon creates it on demand (only for
// tasks without a project), so a fresh workspace needs no setup.
func workspaceCwd(workspaceID pgtype.UUID) (string, error) {
	root, err := workspacesRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, uuidString(workspaceID)), nil
}
