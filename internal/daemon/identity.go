// Machine identity for the daemon.
//
// Adapted from Multica (https://github.com/multica-ai/multica),
// internal/daemon/identity.go, Copyright Index Labs (Hong Kong) Limited.
package daemon

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

const daemonIDFileName = "daemon.id"

// LoadOrCreateDaemonID returns the stable UUID identifying this machine.
// The id is persisted at ~/.nontica/daemon.id on first use so hostname
// changes do not mint a new identity (and a new server-side runtime row).
func LoadOrCreateDaemonID() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	dir := filepath.Join(home, ".nontica")
	path := filepath.Join(dir, daemonIDFileName)

	if data, readErr := os.ReadFile(path); readErr == nil {
		if id := strings.TrimSpace(string(data)); id != "" {
			if _, parseErr := uuid.Parse(id); parseErr == nil {
				return id, nil
			}
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return "", fmt.Errorf("read daemon id file: %w", readErr)
	}

	if err = os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("create daemon directory: %w", err)
	}
	id, err := uuid.NewRandom()
	if err != nil {
		return "", fmt.Errorf("generate daemon id: %w", err)
	}
	if err := writeDaemonIDFile(path, id.String()); err != nil {
		return "", err
	}
	return id.String(), nil
}

// writeDaemonIDFile publishes the id atomically with owner-only permissions.
func writeDaemonIDFile(path, id string) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".daemon-*.id.tmp")
	if err != nil {
		return fmt.Errorf("create temp daemon id file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if err := tmp.Chmod(0o600); err != nil {
		cleanup()
		return fmt.Errorf("secure daemon id file: %w", err)
	}
	if _, err := tmp.WriteString(id + "\n"); err != nil {
		cleanup()
		return fmt.Errorf("write daemon id file: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return fmt.Errorf("sync daemon id file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("close daemon id file: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("rename daemon id file: %w", err)
	}
	return nil
}
