# mdscan

## Overview
Package `mdscan` (`github.com/abcubed3/okf/pkg/internal/mdscan`) provides shared CommonMark fenced code-block, indented code-line, and inline backtick code-span scanning helpers used by `pkg/bundle` and `pkg/validator`.

## Interface
- `[mdscan.go:ParseFenceDelimiter]` — `func ParseFenceDelimiter(trimmed string) (byte, int)`: Parses a leading backtick (`` ` ``) or tilde (`~`) fence delimiter of length three or more from a whitespace-trimmed line.
- `[mdscan.go:CodeBlockTracker]` — `type CodeBlockTracker struct` with `func (t *CodeBlockTracker) IsCodeLine(line string) bool`: Tracks open fenced code blocks across consecutive lines and reports whether a line is a fence delimiter, inside an open fence, or indented by at least four spaces or a leading tab.
- `[mdscan.go:MapOutsideCodeSpans]` — `func MapOutsideCodeSpans(line string, fn func(string) string) string`: Transforms plain-text segments outside matched CommonMark inline backtick code spans while preserving matched spans verbatim.
- `[mdscan.go:StripInlineCodeSpans]` — `func StripInlineCodeSpans(line string) string`: Replaces matched CommonMark inline backtick code spans with a single ASCII space byte so adjacent plain text does not merge.

## Invariants
- Only uses the Go standard library (`strings`).
- Fast-paths lines containing no backtick characters without allocating a `strings.Builder`.
- Treats unmatched backtick sequences as literal plain text per CommonMark.

## Side Effects
- None

## Verification
- Run: `go test ./pkg/internal/mdscan/...`
