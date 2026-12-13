package links

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundleRoot_SymlinkContainment(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := filepath.Join(baseDir, "outside")
	bundleDir := filepath.Join(baseDir, "bundle")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "shared"), 0o755); err != nil {
		t.Fatal(err)
	}

	secretPath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("OUTSIDE_SECRET_CANARY"), 0o644); err != nil {
		t.Fatal(err)
	}
	internalTarget := filepath.Join(bundleDir, "shared", "allowed.txt")
	if err := os.WriteFile(internalTarget, []byte("INSIDE_OK"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Escaping absolute symlink
	if err := os.Symlink(secretPath, filepath.Join(bundleDir, "escape_abs.txt")); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	// Escaping relative symlink
	if err := os.Symlink(filepath.Join("..", "outside", "secret.txt"), filepath.Join(bundleDir, "escape_rel.txt")); err != nil {
		t.Fatal(err)
	}
	// Dangling escaping symlink (must not leak outside path in error)
	danglingOutside := filepath.Join(outsideDir, "missing_secret_name.txt")
	if err := os.Symlink(danglingOutside, filepath.Join(bundleDir, "dangling_escape.txt")); err != nil {
		t.Fatal(err)
	}
	// Valid relative intra-bundle symlink
	if err := os.Symlink(filepath.Join("shared", "allowed.txt"), filepath.Join(bundleDir, "intra_rel.txt")); err != nil {
		t.Fatal(err)
	}
	// Valid absolute intra-bundle symlink
	if err := os.Symlink(internalTarget, filepath.Join(bundleDir, "intra_abs.txt")); err != nil {
		t.Fatal(err)
	}

	// Access bundle through a symlinked parent directory (simulating /var -> /private/var)
	parentLink := filepath.Join(baseDir, "bundle_alias")
	if err := os.Symlink(bundleDir, parentLink); err != nil {
		t.Fatal(err)
	}

	for _, rootPath := range []string{bundleDir, parentLink} {
		t.Run(filepath.Base(rootPath), func(t *testing.T) {
			root, err := OpenBundleRoot(rootPath)
			if err != nil {
				t.Fatalf("OpenBundleRoot(%q) failed: %v", rootPath, err)
			}
			defer root.Close()

			// Escaping symlinks must be rejected without leaking host paths
			for _, rel := range []string{"escape_abs.txt", "escape_rel.txt", "../outside/secret.txt"} {
				_, err := root.ReadFile(rel)
				if !errors.Is(err, ErrPathEscapesRoot) {
					t.Errorf("ReadFile(%q): expected ErrPathEscapesRoot, got %v", rel, err)
				}
				if err != nil && (strings.Contains(err.Error(), outsideDir) || strings.Contains(err.Error(), secretPath)) {
					t.Errorf("ReadFile(%q) error leaked outside host path: %v", rel, err)
				}
			}

			// Dangling escaping symlink must not leak outside host path
			_, err = root.ReadFile("dangling_escape.txt")
			if err == nil {
				t.Errorf("expected error for dangling escaping symlink")
			} else if strings.Contains(err.Error(), outsideDir) || strings.Contains(err.Error(), "missing_secret_name.txt") {
				t.Errorf("dangling symlink error leaked outside host path: %v", err)
			}

			// Valid normal file and intra-bundle symlinks must succeed
			for _, rel := range []string{filepath.Join("shared", "allowed.txt"), "intra_rel.txt", "intra_abs.txt"} {
				data, err := root.ReadFile(rel)
				if err != nil {
					t.Errorf("ReadFile(%q) failed: %v", rel, err)
					continue
				}
				if string(data) != "INSIDE_OK" {
					t.Errorf("ReadFile(%q) = %q, want %q", rel, string(data), "INSIDE_OK")
				}
			}
		})
	}
}
