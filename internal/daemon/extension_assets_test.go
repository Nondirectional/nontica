package daemon

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// discardLogger keeps the ensure functions' logging out of test output.
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// TestEnsureExtensionAssetsSweepsOrphanTmp pins the cleanup added after the
// code review: a .nontica-*.tmp file stranded by a SIGKILL between CreateTemp
// and Rename must be swept on the next ensure call — including when the
// unpacked asset is already up to date and the function early-returns.
func TestEnsureExtensionAssetsSweepsOrphanTmp(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	logger := discardLogger()

	path, err := ensureMCPExtensionPath(logger)
	if err != nil {
		t.Fatalf("first ensure: %v", err)
	}
	dir := filepath.Dir(path)
	orphan := filepath.Join(dir, ".nontica-orphan.tmp")
	if writeErr := os.WriteFile(orphan, []byte("stranded"), 0o644); writeErr != nil {
		t.Fatalf("seed orphan: %v", writeErr)
	}

	// Asset bytes are already up to date, so the only work left is the sweep.
	path2, err := ensureMCPExtensionPath(logger)
	if err != nil {
		t.Fatalf("ensure with up-to-date asset: %v", err)
	}
	if path2 != path {
		t.Fatalf("ensure returned %q, want %q", path2, path)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("orphan temp file survived the sweep: stat err = %v", err)
	}
}

// TestEnsureExtensionAssets covers the unpack contract of both static
// extensions under an isolated HOME: the first call writes the embedded
// bytes, an up-to-date file is left untouched (proved by sealing the
// extensions dir read-only — any write attempt would then fail), and drifted
// content is atomically replaced.
func TestEnsureExtensionAssets(t *testing.T) {
	assets := []struct {
		name    string
		ensure  func(*slog.Logger) (string, error)
		content []byte
	}{
		{"mcp", ensureMCPExtensionPath, nonticaMCPJS},
	}
	for _, tc := range assets {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			logger := discardLogger()

			// First call writes the embedded bytes, readable (no secrets).
			path, err := tc.ensure(logger)
			if err != nil {
				t.Fatalf("first ensure: %v", err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read extension: %v", err)
			}
			if !bytes.Equal(got, tc.content) {
				t.Fatalf("%s: written content does not match the embedded bytes", path)
			}
			if info, statErr := os.Stat(path); statErr != nil {
				t.Fatalf("stat extension: %v", statErr)
			} else if info.Mode().Perm() != 0o644 {
				t.Fatalf("%s: mode = %v, want 0644", path, info.Mode().Perm())
			}

			// Drifted content is replaced with the embedded bytes.
			if writeErr := os.WriteFile(path, []byte("// drifted\n"), 0o644); writeErr != nil {
				t.Fatalf("seed drift: %v", writeErr)
			}
			repaired, err := tc.ensure(logger)
			if err != nil {
				t.Fatalf("ensure after drift: %v", err)
			}
			if repaired != path {
				t.Fatalf("ensure after drift returned %q, want %q", repaired, path)
			}
			got, err = os.ReadFile(path)
			if err != nil {
				t.Fatalf("read repaired extension: %v", err)
			}
			if !bytes.Equal(got, tc.content) {
				t.Fatalf("%s: drift was not repaired", path)
			}

			// An up-to-date file must not be touched: with the extensions
			// dir sealed read-only, any write attempt (temp file + rename)
			// would fail, so a clean return proves the skip.
			dir := filepath.Dir(path)
			if chmodErr := os.Chmod(dir, 0o555); chmodErr != nil {
				t.Fatalf("seal extensions dir: %v", chmodErr)
			}
			if _, ensureErr := tc.ensure(logger); ensureErr != nil {
				t.Fatalf("ensure with up-to-date file: %v (must not write when content matches)", ensureErr)
			}
			// Restore so the temp-dir cleanup can walk in.
			_ = os.Chmod(dir, 0o755)

			// No temp file may be left behind by the replace.
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatalf("read extensions dir: %v", err)
			}
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".nontica-") {
					t.Fatalf("leftover temp file %q in %s", e.Name(), dir)
				}
			}
		})
	}
}
