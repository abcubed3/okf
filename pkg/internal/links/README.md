# links

## Overview
Package `links` (`github.com/abcubed3/okf/pkg/internal/links`) provides internal URL scheme classification shared across `pkg` packages to distinguish external URIs from bundle-relative file links.

## Interface
- `[links.go:IsExternal]` — `func IsExternal(url string) bool`: Performs case-insensitive scheme matching (`http://`, `https://`, `mailto:`, `ftp://`, or `file://`) and recognizes protocol-relative URLs beginning with `//` (but not `///`, which is normalized as a bundle-root path).
- `[links.go:IsSchemeURI]` — `func IsSchemeURI(value string) bool`: Reports recognized external URLs, `hub://` URIs, and other explicit URI schemes while excluding Windows drive-letter paths.

## Invariants
- `ResolveBundlePath` treats repeated leading slashes as bundle-root-relative paths after distinguishing protocol-relative URLs.

## Side Effects
- None

## Verification
- Run: `go test ./...`
