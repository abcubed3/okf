# internal

## Overview
Groups private helper packages shared internally within `okf/pkg` and withheld from external module consumers via Go's `internal` visibility boundary.

## Subdirectories & Boundaries
- `bundlewatch`: [`./bundlewatch/README.md`](./bundlewatch/README.md) - Shared recursive `fsnotify` bundle watcher (`[bundlewatch/watcher.go:Start]`) with watched-directory tracking, rename/remove watch pruning, ancestor `.gitignore`/`.okfignore` filtering, and debounced single-worker reloads.
- `links`: [`./links/README.md`](./links/README.md) - Stateless URL scheme prefix classifier (`[links/links.go:IsExternal]`) identifying `http://`, `https://`, `mailto:`, `ftp://`, and `file://` targets as external links.
- `mdscan`: [`./mdscan/README.md`](./mdscan/README.md) - Shared CommonMark fenced code-block tracker (`[mdscan/mdscan.go:CodeBlockTracker]`) and inline backtick code-span scanners (`[mdscan/mdscan.go:MapOutsideCodeSpans]`, `[mdscan/mdscan.go:StripInlineCodeSpans]`).
