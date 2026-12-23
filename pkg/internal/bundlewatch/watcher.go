// Package bundlewatch implements a shared recursive fsnotify directory watcher
// for OKF bundles, with watched-directory tracking, directory rename/remove pruning,
// ancestor ignore-rule loading, debouncing, and single-worker reload coalescing.
package bundlewatch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/abcubed3/okf/pkg/internal/links"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/fsnotify/fsnotify"
)

const defaultDebounce = 150 * time.Millisecond

// Config configures a recursive OKF bundle watcher.
type Config struct {
	// BundlePath is the root directory of the OKF bundle to watch.
	BundlePath string
	// ParseOptions controls .gitignore, .okfignore, and custom ignore patterns.
	ParseOptions parser.ParseOptions
	// Debounce is the quiet period after filesystem events before invoking OnReload.
	// Defaults to 150ms when <= 0.
	Debounce time.Duration
	// ExcludeDir optionally reports whether a path should be excluded from watching
	// and event handling (for example, a preview output directory nested in the bundle).
	ExcludeDir func(path string) bool
	// LogWriter receives non-fatal watcher error messages (defaults to os.Stderr).
	LogWriter io.Writer
	// StopCh is an optional channel whose closure stops the watcher in addition to ctx.
	StopCh <-chan struct{}
	// WaitGroup optionally tracks the watcher's background goroutines via WaitGroup.Go.
	WaitGroup *sync.WaitGroup
	// OnReload is called on a single background worker goroutine after debouncing.
	OnReload func()
}

// Watcher manages a running recursive fsnotify watcher over an OKF bundle.
type Watcher struct {
	bundlePath string
	parseOpts  parser.ParseOptions
	debounce   time.Duration
	excludeDir func(string) bool
	logWriter  io.Writer
	stopCh     <-chan struct{}
	onReload   func()

	fsWatcher *fsnotify.Watcher

	watchedMu   sync.Mutex
	watchedDirs map[string]struct{}
}

// Start initializes a recursive fsnotify watcher for cfg.BundlePath and launches its
// background event loop and single reload worker goroutine.
func Start(ctx context.Context, cfg Config) (*Watcher, error) {
	if strings.TrimSpace(cfg.BundlePath) == "" {
		return nil, errors.New("bundlewatch: bundle path is required")
	}

	absBundle, err := filepath.Abs(cfg.BundlePath)
	if err != nil {
		return nil, fmt.Errorf("bundlewatch: resolve bundle path: %w", err)
	}
	absBundle = filepath.Clean(absBundle)

	debounce := cfg.Debounce
	if debounce <= 0 {
		debounce = defaultDebounce
	}

	logWriter := cfg.LogWriter
	if logWriter == nil {
		logWriter = os.Stderr
	}

	fsw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}

	w := &Watcher{
		bundlePath:  absBundle,
		parseOpts:   cfg.ParseOptions,
		debounce:    debounce,
		excludeDir:  cfg.ExcludeDir,
		logWriter:   logWriter,
		stopCh:      cfg.StopCh,
		onReload:    cfg.OnReload,
		fsWatcher:   fsw,
		watchedDirs: make(map[string]struct{}),
	}

	if _, err := w.addWatchDirs(w.bundlePath); err != nil {
		_ = fsw.Close()
		return nil, err
	}

	reloadCh := make(chan struct{}, 1)

	spawn := func(fn func()) {
		if cfg.WaitGroup != nil {
			cfg.WaitGroup.Go(fn)
			return
		}
		go fn()
	}

	// Single background reload worker ensures at most one follow-up reload is queued
	// while fsWatcher.Events stays continuously drained.
	spawn(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case _, ok := <-reloadCh:
				if !ok {
					return
				}
				if w.isStopped(ctx) {
					return
				}
				if w.onReload != nil {
					w.onReload()
				}
			}
		}
	})

	spawn(func() {
		var (
			timer   *time.Timer
			timerCh <-chan time.Time
		)
		defer func() {
			if timer != nil {
				timer.Stop()
			}
			_ = w.fsWatcher.Close()
			close(reloadCh)
		}()

		scheduleReload := func() {
			if timer == nil {
				timer = time.NewTimer(w.debounce)
			} else {
				timer.Reset(w.debounce)
			}
			timerCh = timer.C
		}

		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			case event, ok := <-w.fsWatcher.Events:
				if !ok {
					return
				}
				w.handleEvent(event, scheduleReload)
			case <-timerCh:
				timerCh = nil
				select {
				case reloadCh <- struct{}{}:
				default:
				}
			case watchErr, ok := <-w.fsWatcher.Errors:
				if !ok {
					return
				}
				fmt.Fprintf(w.logWriter, "Watcher error: %v\n", watchErr)
			}
		}
	})

	return w, nil
}

// WatchedDirs returns a sorted snapshot of the normalized directory paths currently
// tracked by the watcher.
func (w *Watcher) WatchedDirs() []string {
	w.watchedMu.Lock()
	defer w.watchedMu.Unlock()

	dirs := make([]string, 0, len(w.watchedDirs))
	for dir := range w.watchedDirs {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	return dirs
}

func (w *Watcher) isStopped(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	if w.stopCh != nil {
		select {
		case <-w.stopCh:
			return true
		default:
		}
	}
	return false
}

func (w *Watcher) handleEvent(event fsnotify.Event, scheduleReload func()) {
	name := filepath.Clean(event.Name)
	if w.excludeDir != nil && w.excludeDir(name) {
		return
	}

	// If a watched directory is renamed or removed, prune it and any watched
	// descendants from both our tracking map and fsnotify, then schedule a reload.
	if event.Has(fsnotify.Rename) || event.Has(fsnotify.Remove) {
		if w.pruneWatchedDir(name) {
			scheduleReload()
		}
	}

	// Dynamically watch newly created non-hidden, non-ignored subdirectories.
	if event.Has(fsnotify.Create) {
		if info, statErr := os.Stat(name); statErr == nil && info.IsDir() {
			if hasMD, _ := w.addWatchDirs(name); hasMD {
				scheduleReload()
			}
		}
	}

	if filepath.Ext(name) == ".md" {
		if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
			scheduleReload()
		}
	}
}

func (w *Watcher) addWatchedDir(dir string) {
	w.watchedMu.Lock()
	w.watchedDirs[filepath.Clean(dir)] = struct{}{}
	w.watchedMu.Unlock()
}

// pruneWatchedDir removes dir and any watched descendant paths from watchedDirs and
// fsWatcher. It returns true if dir itself or any descendant was tracked.
func (w *Watcher) pruneWatchedDir(dir string) bool {
	cleanDir := filepath.Clean(dir)
	prefix := cleanDir + string(filepath.Separator)

	w.watchedMu.Lock()
	var toRemove []string
	for watched := range w.watchedDirs {
		if watched == cleanDir || strings.HasPrefix(watched, prefix) {
			toRemove = append(toRemove, watched)
		}
	}
	for _, watched := range toRemove {
		delete(w.watchedDirs, watched)
	}
	w.watchedMu.Unlock()

	for _, watched := range toRemove {
		_ = w.fsWatcher.Remove(watched)
	}
	return len(toRemove) > 0
}

// addWatchDirs recursively registers eligible directories under startDir with fsWatcher
// and reports whether any non-hidden, non-ignored Markdown files were encountered.
func (w *Watcher) addWatchDirs(startDir string) (bool, error) {
	startDir = filepath.Clean(startDir)
	isRootWalk := startDir == w.bundlePath

	var ignoreMatcher *parser.IgnoreMatcher
	if bundleRoot, err := links.OpenBundleRoot(w.bundlePath); err == nil {
		defer func() { _ = bundleRoot.Close() }()
		if m, mErr := parser.NewIgnoreMatcher(bundleRoot, w.parseOpts); mErr == nil {
			ignoreMatcher = m
		}
	}

	// For dynamic subdirectory walks, load ancestor .gitignore/.okfignore rules from
	// the bundle root down to startDir's parent, and bail out early if any ancestor
	// directory is hidden, node_modules, excluded, or ignored.
	if !isRootWalk {
		relStart, err := filepath.Rel(w.bundlePath, startDir)
		if err != nil || relStart == ".." || strings.HasPrefix(relStart, ".."+string(filepath.Separator)) || filepath.IsAbs(relStart) {
			return false, nil
		}
		if relStart != "." {
			parts := strings.Split(filepath.ToSlash(relStart), "/")
			var ancParts []string
			for _, seg := range parts[:len(parts)-1] {
				if isSkippedDirName(seg) {
					return false, nil
				}
				ancParts = append(ancParts, seg)
				ancRel := strings.Join(ancParts, "/")
				ancAbs := filepath.Join(w.bundlePath, filepath.FromSlash(ancRel))
				if w.excludeDir != nil && w.excludeDir(ancAbs) {
					return false, nil
				}
				if ignoreMatcher != nil {
					if ignoreMatcher.Match(ancRel, true) {
						return false, nil
					}
					_ = ignoreMatcher.LoadDir(ancRel)
				}
			}
		}
	}

	hasMarkdown := false
	err := filepath.Walk(startDir, func(p string, info os.FileInfo, walkErr error) error {
		p = filepath.Clean(p)
		if walkErr != nil {
			if (!isRootWalk || p != w.bundlePath) && errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
		}

		if info.IsDir() {
			if p != w.bundlePath && isSkippedDirName(info.Name()) {
				return filepath.SkipDir
			}
			if w.excludeDir != nil && w.excludeDir(p) {
				return filepath.SkipDir
			}
			if ignoreMatcher != nil && p != w.bundlePath {
				if relPath, relErr := filepath.Rel(w.bundlePath, p); relErr == nil && relPath != "." {
					if ignoreMatcher.Match(relPath, true) {
						return filepath.SkipDir
					}
					_ = ignoreMatcher.LoadDir(relPath)
				}
			}
			if addErr := w.fsWatcher.Add(p); addErr != nil {
				if (!isRootWalk || p != w.bundlePath) && errors.Is(addErr, os.ErrNotExist) {
					return nil
				}
				return addErr
			}
			w.addWatchedDir(p)
			return nil
		}

		if filepath.Ext(p) == ".md" && !strings.HasPrefix(info.Name(), ".") {
			if ignoreMatcher != nil {
				if relPath, relErr := filepath.Rel(w.bundlePath, p); relErr == nil && relPath != "." {
					if ignoreMatcher.Match(relPath, false) {
						return nil
					}
				}
			}
			hasMarkdown = true
		}
		return nil
	})

	return hasMarkdown, err
}

func isSkippedDirName(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules"
}
