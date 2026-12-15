package generator

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/parser"
)

func TestGenerateWithOptions_ExcludesIgnoredDirsAndAssets(t *testing.T) {
	bundleDir := t.TempDir()
	outDir := t.TempDir()

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(bundleDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(".gitignore", "vendor/\n")
	writeFile(".okfignore", "dist/\n")
	writeFile("keep.md", "---\ntype: Concept\ntitle: Keep\ndescription: Kept concept\n---\n# Keep\n")
	writeFile("vendor/ignored.md", "---\ntype: Concept\ntitle: Vendor\ndescription: Ignored\n---\n# Vendor\n")
	writeFile("vendor/asset.txt", "vendor asset")
	writeFile("dist/built.md", "---\ntype: Concept\ntitle: Dist\ndescription: Ignored\n---\n# Dist\n")
	writeFile("custom/skip.md", "---\ntype: Concept\ntitle: Custom\ndescription: Ignored\n---\n# Custom\n")
	writeFile("assets/logo.txt", "keep asset")

	opts := parser.DefaultParseOptions()
	opts.IgnorePatterns = []string{"custom/"}

	if err := GenerateWithOptions(bundleDir, outDir, opts); err != nil {
		t.Fatalf("GenerateWithOptions failed: %v", err)
	}

	if _, err := os.Stat(filepath.Join(outDir, "concepts", "keep.json")); err != nil {
		t.Errorf("expected keep.json to be generated: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "assets", "logo.txt")); err != nil {
		t.Errorf("expected non-ignored asset to be copied: %v", err)
	}
	for _, absent := range []string{
		filepath.Join(outDir, "concepts", "vendor", "ignored.json"),
		filepath.Join(outDir, "concepts", "dist", "built.json"),
		filepath.Join(outDir, "concepts", "custom", "skip.json"),
		filepath.Join(outDir, "vendor", "asset.txt"),
	} {
		if _, err := os.Stat(absent); !os.IsNotExist(err) {
			t.Errorf("expected ignored path %q to be excluded from output", absent)
		}
	}
}

func TestPreviewServer_RebuildExcludesIgnoredDirectories(t *testing.T) {
	bundleDir := t.TempDir()
	outDir := t.TempDir()

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(bundleDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(".gitignore", "ignored_dir/\n")
	writeFile("alpha.md", "---\ntype: Concept\ntitle: Alpha\ndescription: First\n---\n# Alpha\n")
	writeFile("ignored_dir/skip.md", "---\ntype: Concept\ntitle: Skip\ndescription: Ignored\n---\n# Skip\n")

	opts := parser.DefaultParseOptions()
	opts.IgnorePatterns = []string{"extra_ignored/"}
	writeFile("extra_ignored/skip2.md", "---\ntype: Concept\ntitle: Skip2\ndescription: Ignored\n---\n# Skip2\n")

	srv, err := NewPreviewServer(PreviewOptions{
		BundlePath:    bundleDir,
		OutputPath:    outDir,
		Host:          "127.0.0.1",
		Port:          0,
		Watch:         true,
		WatchDebounce: 30 * time.Millisecond,
		ParseOptions:  &opts,
	})
	if err != nil {
		t.Fatalf("NewPreviewServer failed: %v", err)
	}
	defer func() { _ = srv.Close() }()

	if _, err := os.Stat(filepath.Join(outDir, "concepts", "ignored_dir", "skip.json")); !os.IsNotExist(err) {
		t.Errorf("initial build should exclude ignored_dir/skip.json")
	}
	if _, err := os.Stat(filepath.Join(outDir, "concepts", "extra_ignored", "skip2.json")); !os.IsNotExist(err) {
		t.Errorf("initial build should exclude extra_ignored/skip2.json")
	}

	ctx := t.Context()
	if err := srv.StartWatcher(ctx); err != nil {
		t.Fatalf("StartWatcher failed: %v", err)
	}

	// Trigger a rebuild by creating a new valid concept
	writeFile("beta.md", "---\ntype: Concept\ntitle: Beta\ndescription: Second\n---\n# Beta\n")

	deadline := time.Now().Add(3 * time.Second)
	betaJSON := filepath.Join(outDir, "concepts", "beta.json")
	for time.Now().Before(deadline) {
		if _, err := os.Stat(betaJSON); err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := os.Stat(betaJSON); err != nil {
		t.Fatalf("expected live-reload rebuild to produce beta.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(outDir, "concepts", "ignored_dir", "skip.json")); !os.IsNotExist(err) {
		t.Errorf("rebuild should continue to exclude ignored_dir/skip.json")
	}
	if _, err := os.Stat(filepath.Join(outDir, "concepts", "extra_ignored", "skip2.json")); !os.IsNotExist(err) {
		t.Errorf("rebuild should continue to exclude extra_ignored/skip2.json")
	}
}
