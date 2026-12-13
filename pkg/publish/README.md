# publish

## Overview
Package `publish` resolves, parses, assembles link edges for, and uploads local or remote Open Knowledge Format (OKF) bundles to an OKF Hub server via `/api/bundles` (full publish) and `/api/bundles/push` (incremental push), coordinating with `github.com/abcubed3/okf/pkg/parser`, `github.com/abcubed3/okf/pkg/assembly`, and `github.com/abcubed3/okf/pkg/hubclient`.

## Interface
- `[publish.go:PublishPayload]` — ``type PublishPayload struct { Bundle BundlePayload `json:"bundle"` }``
- `[publish.go:BundlePayload]` — ``type BundlePayload struct { ID string `json:"id"`; Name string `json:"name"`; Description string `json:"description"`; Concepts []PublishConcept `json:"concepts"`; Links []GraphEdge `json:"links"` }``
- `[publish.go:GraphEdge]` — ``type GraphEdge struct { From string `json:"from"`; To string `json:"to"` }``
- `[publish.go:PublishConcept]` — ``type PublishConcept struct { ID string `json:"id"`; Type string `json:"type"`; Title string `json:"title"`; Description string `json:"description"`; Resource string `json:"resource"` }``
- `[publish.go:PublishBundle]` — `func PublishBundle(bundlePath, host, apiKey string) error`
- `[publish.go:ResolveBundleID]` — `func ResolveBundleID(b *bundle.Bundle, explicitID string) (string, error)`
- `[publish.go:PublishBundleWithID]` — `func PublishBundleWithID(bundlePath, bundleID, host, apiKey string) error`
- `[publish.go:PushBundleWithID]` — `func PushBundleWithID(bundlePath, bundleID, host, apiKey string) error`

## Invariants
- `[publish.go:ResolveBundleID]` — Resolves and validates the canonical `<org>/<bundle>` Hub ID from an explicit `explicitID` argument or, when empty, the root `index.md` frontmatter `id` field.
- `[publish.go:PublishBundle]` — Delegates directly to `PublishBundleWithID(bundlePath, "", host, apiKey)`.
- `[publish.go:PublishBundleWithID]` — Uses the parsed bundle title and description when non-empty (falling back to `canonicalID` and `"Published OKF Bundle: " + canonicalID`), initializes `BundlePayload.Links` as a non-nil slice (`[]` when empty) populated in sorted node order from `assembly.BuildGraph`, and posts to `/api/bundles`.
- `[publish.go:PushBundleWithID]` — Sets `BundlePayload.Name` to `canonicalID` and `BundlePayload.Description` to `"Incremental push for: " + canonicalID`, leaves `BundlePayload.Links` as `nil` (serializing as JSON `null`) without building a link graph, and posts to `/api/bundles/push`.
- `[publish.go:PublishBundleWithID,PushBundleWithID]` — Share a single upload pipeline that validates `host` via `hubclient.ValidateHubHostURL`, initializes `BundlePayload.Concepts` as a non-nil slice, iterates `b.Concepts` in deterministic sorted order (`slices.Sorted(maps.Keys(b.Concepts))`), skips entries where `c == nil || c.ParseError != ""`, sets `Content-Type: application/json` and `Authorization: Bearer <apiKey>`, enforces a 30-second HTTP timeout (`30 * time.Second`), and treats HTTP status codes in `[200, 299]` as success while bounding error response bodies via `hubclient.ReadErrorBody`.

## Side Effects
- `[publish.go:PublishBundleWithID,PushBundleWithID]` — Resolves and cleans up local or temporary bundle directories via `parser.ResolvePath(bundlePath)` and deferred `cleanup()`, and reads/parses bundle files from disk via `parser.ParseBundle(context.Background(), absPath)`.
- `[publish.go:PublishBundleWithID,PushBundleWithID]` — Writes progress and completion messages directly to standard output via `fmt.Printf` and `fmt.Println`.
- `[publish.go:PublishBundleWithID,PushBundleWithID]` — Executes an outbound HTTP `POST` request to `<host>/api/bundles` or `<host>/api/bundles/push` carrying the JSON-serialized `PublishPayload` and Bearer `apiKey` header.

## Verification
- Run: `go test ./pkg/publish/... ./internal/cli/...`
- Run: `go test ./...`
