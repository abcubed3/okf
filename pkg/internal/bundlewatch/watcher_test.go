package bundlewatch

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/parser"
)

func mustMkdirAll(t *testing.T, p string) {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", p, err)
	}
}

func mustWriteFile(t *testing.T, p, content string) {
	t.Helper()
	mustMkdirAll(t, filepath.Dir(p))
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatalf("WriteFile(%q): %v", p, err)
	}
}

func waitFor(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, desc)
}

func TestStart_TracksEligibleDirsAndSkipsIgnored(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".dot-root")
	mustMkdirAll(t, filepath.Join(root, ".git"))
	mustMkdirAll(t, filepath.Join(root, ".hidden", "nested"))
	mustMkdirAll(t, filepath.Join(root, "node_modules", "pkg"))
	mustMkdirAll(t, filepath.Join(root, "excluded_out", "concepts"))
	mustMkdirAll(t, filepath.Join(root, "git_ignored", "sub"))
	mustMkdirAll(t, filepath.Join(root, "okf_ignored", "sub"))
	mustMkdirAll(t, filepath.Join(root, "domain", "metrics"))
	mustWriteFile(t, filepath.Join(root, ".gitignore"), "git_ignored/\n")
	mustWriteFile(t, filepath.Join(root, ".okfignore"), "okf_ignored/\n")

	excludedOut := filepath.Join(root, "excluded_out")
	isExcluded := func(p string) bool {
		clean := filepath.Clean(p)
		return clean == excludedOut || strings.HasPrefix(clean, excludedOut+string(filepath.Separator))
	}

	var reloads atomic.Int64
	w, err := Start(t.Context(), Config{
		BundlePath:   root,
		ParseOptions: parser.DefaultParseOptions(),
		Debounce:     30 * time.Millisecond,
		ExcludeDir:   isExcluded,
		OnReload: func() {
			reloads.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	want := []string{
		filepath.Clean(root),
		filepath.Join(root, "domain"),
		filepath.Join(root, "domain", "metrics"),
	}
	slices.Sort(want)

	got := w.WatchedDirs()
	if !slices.Equal(got, want) {
		t.Fatalf("WatchedDirs() = %v, want %v", got, want)
	}

	// Edits inside skipped directories must trigger zero reloads.
	mustWriteFile(t, filepath.Join(root, ".git", "a.md"), "# git\n")
	mustWriteFile(t, filepath.Join(root, ".hidden", "nested", "a.md"), "# hidden\n")
	mustWriteFile(t, filepath.Join(root, "node_modules", "pkg", "a.md"), "# nm\n")
	mustWriteFile(t, filepath.Join(root, "excluded_out", "concepts", "a.md"), "# out\n")
	mustWriteFile(t, filepath.Join(root, "git_ignored", "sub", "a.md"), "# gi\n")
	mustWriteFile(t, filepath.Join(root, "okf_ignored", "sub", "a.md"), "# oi\n")
	time.Sleep(120 * time.Millisecond)

	if n := reloads.Load(); n != 0 {
		t.Fatalf("expected 0 reloads for edits in ignored/excluded dirs, got %d", n)
	}
}

func TestStart_PrunesWatchedDirsOnRenameAndRemove(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "bundle")
	outside := filepath.Join(parent, "outside")
	mustMkdirAll(t, outside)

	// Create sibling directories with shared prefix ("domain" vs "domain_extra")
	// to verify descendant pruning does not match sibling prefixes.
	mustWriteFile(t, filepath.Join(root, "domain", "sub", "a.md"), "# A\n")
	mustWriteFile(t, filepath.Join(root, "domain_extra", "keep.md"), "# Keep\n")
	mustWriteFile(t, filepath.Join(root, "removable", "deep", "b.md"), "# B\n")

	var reloads atomic.Int64
	w, err := Start(t.Context(), Config{
		BundlePath:   root,
		ParseOptions: parser.DefaultParseOptions(),
		Debounce:     30 * time.Millisecond,
		OnReload: func() {
			reloads.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// 1. Move "domain" out of the bundle -> must prune domain and domain/sub, keep domain_extra, and reload.
	before := reloads.Load()
	if err := os.Rename(filepath.Join(root, "domain"), filepath.Join(outside, "domain")); err != nil {
		t.Fatalf("Rename out failed: %v", err)
	}
	waitFor(t, 3*time.Second, "reload and watch pruning after move-out", func() bool {
		dirs := w.WatchedDirs()
		return reloads.Load() > before &&
			!slices.Contains(dirs, filepath.Join(root, "domain")) &&
			!slices.Contains(dirs, filepath.Join(root, "domain", "sub")) &&
			slices.Contains(dirs, filepath.Join(root, "domain_extra"))
	})

	// 2. Remove "removable" -> must prune removable and removable/deep and reload.
	before = reloads.Load()
	if err := os.RemoveAll(filepath.Join(root, "removable")); err != nil {
		t.Fatalf("RemoveAll failed: %v", err)
	}
	waitFor(t, 3*time.Second, "reload and watch pruning after remove", func() bool {
		dirs := w.WatchedDirs()
		return reloads.Load() > before &&
			!slices.Contains(dirs, filepath.Join(root, "removable")) &&
			!slices.Contains(dirs, filepath.Join(root, "removable", "deep"))
	})
}

func TestStart_DynamicCreateLoadsAncestorIgnoreRules(t *testing.T) {
	root := t.TempDir()
	mustWriteFile(t, filepath.Join(root, "team", ".okfignore"), "drafts/\n")
	mustWriteFile(t, filepath.Join(root, "team", ".gitignore"), "generated/\n")
	mustMkdirAll(t, filepath.Join(root, "team", "sub"))

	var reloads atomic.Int64
	w, err := Start(t.Context(), Config{
		BundlePath:   root,
		ParseOptions: parser.DefaultParseOptions(),
		Debounce:     30 * time.Millisecond,
		OnReload: func() {
			reloads.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Creating nested directories matched by ancestor team/.okfignore or team/.gitignore
	// must NOT register watches or trigger reloads.
	mustWriteFile(t, filepath.Join(root, "team", "sub", "drafts", "wip.md"), "# WIP\n")
	mustWriteFile(t, filepath.Join(root, "team", "generated", "auto.md"), "# Auto\n")
	mustWriteFile(t, filepath.Join(root, "team", "node_modules", "dep", "readme.md"), "# Dep\n")
	time.Sleep(150 * time.Millisecond)

	if n := reloads.Load(); n != 0 {
		t.Fatalf("expected 0 reloads for dynamically created ignored dirs, got %d", n)
	}
	dirs := w.WatchedDirs()
	for _, forbidden := range []string{
		filepath.Join(root, "team", "sub", "drafts"),
		filepath.Join(root, "team", "generated"),
		filepath.Join(root, "team", "node_modules"),
	} {
		if slices.Contains(dirs, forbidden) {
			t.Errorf("unexpectedly watched ignored dir %q; watched=%v", forbidden, dirs)
		}
	}

	// Creating a non-ignored nested directory with a markdown file must watch and reload.
	mustWriteFile(t, filepath.Join(root, "team", "sub", "published", "doc.md"), "# Published\n")
	waitFor(t, 3*time.Second, "published subdir to be watched and trigger reload", func() bool {
		return reloads.Load() >= 1 && slices.Contains(w.WatchedDirs(), filepath.Join(root, "team", "sub", "published"))
	})
}

func TestStart_TransientDirectoryResilience(t *testing.T) {
	// Start on a non-existent bundle root must fail.
	if _, err := Start(t.Context(), Config{
		BundlePath: filepath.Join(t.TempDir(), "does-not-exist"),
	}); err == nil {
		t.Fatal("expected Start to fail for non-existent bundle root")
	}

	root := t.TempDir()
	var reloads atomic.Int64
	w, err := Start(t.Context(), Config{
		BundlePath:   root,
		ParseOptions: parser.DefaultParseOptions(),
		Debounce:     30 * time.Millisecond,
		OnReload: func() {
			reloads.Add(1)
		},
	})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	// Direct dynamic addWatchDirs call on a vanished path must tolerate os.ErrNotExist.
	hasMD, err := w.addWatchDirs(filepath.Join(root, "vanished"))
	if err != nil {
		t.Fatalf("addWatchDirs on vanished dir returned error: %v", err)
	}
	if hasMD {
		t.Fatal("expected hasMD=false for vanished dir")
	}

	// Rapidly create and remove transient directories, then verify real edits still work.
	for range 5 {
		tmp := filepath.Join(root, "transient")
		if mkErr := os.MkdirAll(tmp, 0o755); mkErr == nil {
			_ = os.RemoveAll(tmp)
		}
	}

	mustWriteFile(t, filepath.Join(root, "real.md"), "# Real\n")
	waitFor(t, 3*time.Second, "reload after transient directories", func() bool {
		return reloads.Load() >= 1
	})
}

func TestStart_CleanShutdown(t *testing.T) {
	t.Run("context cancellation", func(t *testing.T) {
		root := t.TempDir()
		seed := filepath.Join(root, "seed.md")
		mustWriteFile(t, seed, "# v0\n")

		runtime.GC()
		time.Sleep(20 * time.Millisecond)
		baseline := runtime.NumGoroutine()

		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		if _, err := Start(ctx, Config{
			BundlePath:   root,
			ParseOptions: parser.DefaultParseOptions(),
			Debounce:     500 * time.Millisecond,
			WaitGroup:    &wg,
			OnReload:     func() {},
		}); err != nil {
			cancel()
			t.Fatalf("Start failed: %v", err)
		}

		// Arm the debounce timer before cancelling.
		mustWriteFile(t, seed, "# v1\n")
		time.Sleep(20 * time.Millisecond)

		cancel()
		wg.Wait()

		waitFor(t, 2*time.Second, "goroutines to return to baseline", func() bool {
			return runtime.NumGoroutine() <= baseline
		})
	})

	t.Run("stop channel", func(t *testing.T) {
		root := t.TempDir()
		seed := filepath.Join(root, "seed.md")
		mustWriteFile(t, seed, "# v0\n")

		stopCh := make(chan struct{})
		var wg sync.WaitGroup
		if _, err := Start(t.Context(), Config{
			BundlePath:   root,
			ParseOptions: parser.DefaultParseOptions(),
			Debounce:     500 * time.Millisecond,
			StopCh:       stopCh,
			WaitGroup:    &wg,
			OnReload:     func() {},
		}); err != nil {
			t.Fatalf("Start failed: %v", err)
		}

		mustWriteFile(t, seed, "# v1\n")
		time.Sleep(20 * time.Millisecond)

		close(stopCh)

		done := make(chan struct{})
		go func() {
			wg.Wait()
			close(done)
		}()

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("watcher did not shut down cleanly on StopCh close")
		}
	})
}
