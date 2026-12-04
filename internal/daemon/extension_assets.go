package daemon

import (
	"bytes"
	_ "embed"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
)

// The static pi extensions unpacked into ~/.nontica/extensions/ instead of
// being rendered per task: the issue tools read the run's config from
// NONTICA_* environment variables and the MCP extension from
// NONTICA_MCP_SERVERS, so one file serves every run and no credential is
// ever written to disk.
//
//go:embed assets/nontica-issue-tools.js
var nonticaIssueToolsJS []byte

//go:embed assets/nontica-mcp.js
var nonticaMCPJS []byte

// extensionAssetsMu serializes the two ensure functions: concurrent task
// slots unpack into the same directory, and the compare-then-replace below
// must not interleave.
var extensionAssetsMu sync.Mutex

// ensureIssueToolExtensionPath unpacks the static issue-tools extension into
// ~/.nontica/extensions/ and returns its path for the caller to hand to pi
// with -e. The file carries no credentials, so it is shared by every run and
// world-readable; when the unpacked file already matches the embedded bytes
// nothing is written.
func ensureIssueToolExtensionPath(logger *slog.Logger) (string, error) {
	return ensureExtensionAsset(logger, "nontica-issue-tools.js", nonticaIssueToolsJS)
}

// ensureMCPExtensionPath unpacks the static MCP registration extension into
// ~/.nontica/extensions/ and returns its path. The agent's server configs
// arrive through NONTICA_MCP_SERVERS, so the file is static like the
// issue-tools one.
func ensureMCPExtensionPath(logger *slog.Logger) (string, error) {
	return ensureExtensionAsset(logger, "nontica-mcp.js", nonticaMCPJS)
}

// ensureExtensionAsset is the shared body of the two ensure functions: make
// sure ~/.nontica/extensions/name holds exactly content, and return its
// path. An already-correct file is left untouched; a missing or drifted one
// is replaced atomically (temp file in the same directory + rename), so a
// pi process loading the path never sees a half-written module.
func ensureExtensionAsset(logger *slog.Logger, name string, content []byte) (string, error) {
	extensionAssetsMu.Lock()
	defer extensionAssetsMu.Unlock()
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home dir for extension %q: %w", name, err)
	}
	dir := filepath.Join(home, ".nontica", "extensions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create extensions dir %q: %w", dir, err)
	}
	// A SIGKILL between CreateTemp and Rename strands a .nontica-*.tmp
	// orphan in the dir; the mutex is already held, so sweeping here is
	// race-free and keeps the dir from accumulating debris across restarts.
	if leftovers, err := filepath.Glob(filepath.Join(dir, ".nontica-*.tmp")); err == nil {
		for _, leftover := range leftovers {
			if rmErr := os.Remove(leftover); rmErr != nil {
				logger.Warn("remove leftover extension temp file", "file", leftover, "error", rmErr)
			}
		}
	}
	path := filepath.Join(dir, name)
	if existing, err := os.ReadFile(path); err == nil && bytes.Equal(existing, content) {
		return path, nil
	}
	tmp, err := os.CreateTemp(dir, ".nontica-*.tmp")
	if err != nil {
		return "", fmt.Errorf("create temp file in %q: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := func() { _ = os.Remove(tmpPath) }
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		cleanup()
		return "", fmt.Errorf("write temp file for %q: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		cleanup()
		return "", fmt.Errorf("close temp file for %q: %w", name, err)
	}
	// CreateTemp makes the file 0600; the content carries no credentials, so
	// the unpacked extension is readable like any installed asset.
	if err := os.Chmod(tmpPath, 0o644); err != nil {
		cleanup()
		return "", fmt.Errorf("chmod %q: %w", name, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		cleanup()
		return "", fmt.Errorf("replace %q: %w", name, err)
	}
	logger.Info("unpacked nontica extension", "file", path)
	return path, nil
}
