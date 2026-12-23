# bundlewatch

## Overview
Package `bundlewatch` (`github.com/abcubed3/okf/pkg/internal/bundlewatch`) provides a shared recursive `fsnotify` bundle watcher used internally by `pkg/server/mcp` and `pkg/generator`.

## Interface
- `[watcher.go:Config]` — Configures bundle root path, `parser.ParseOptions`, debounce duration, optional path exclusion predicate, log writer, stop channel, wait group, and reload callback.
- `[watcher.go:Start]` — `func Start(ctx context.Context, cfg Config) (*Watcher, error)`: Registers eligible directories under `cfg.BundlePath` and starts the debounced event loop and single background reload worker.
- `[watcher.go:Watcher.WatchedDirs]` — Returns a sorted snapshot of normalized directory paths currently tracked by the watcher.

## Invariants
- Dot-prefixed subdirectories, `node_modules`, `ExcludeDir` matches, and `.gitignore`/`.okfignore` matches are excluded from watching, while a dot-prefixed bundle root is permitted.
- Watched directories are tracked in a normalized map so `fsnotify.Rename` and `fsnotify.Remove` events prune the directory and all watched descendants and schedule a reload even after the path disappears from disk.
- Ancestor `.gitignore` and `.okfignore` rules are loaded from the bundle root down to any newly created nested subdirectory before filtering its children.
- Transient `os.ErrNotExist` errors during dynamic walks or `fsnotify.Watcher.Add` calls are ignored.

## Side Effects
- Holds OS filesystem watch descriptors via `fsnotify.Watcher` and spawns two background goroutines stopped on context cancellation or `StopCh` closure.

## Verification
- Run: `go test -race -v ./pkg/internal/bundlewatch/...`
