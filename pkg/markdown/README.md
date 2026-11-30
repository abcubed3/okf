# markdown

## Overview

Package `markdown` (`github.com/abcubed3/okf/pkg/markdown`) provides generic parsing and rendering for Markdown documents with `---`-fenced YAML frontmatter using `go.yaml.in/yaml/v4`.

## Interface

- `[markdown.go:DefaultMaxFileSize]` — `const DefaultMaxFileSize = 10 * 1024 * 1024`: Default 10 MB per-file size limit in bytes.
- `[markdown.go:Document]` — `type Document[F any] struct { Path string; HasFrontmatter bool; Frontmatter F; Body string; ParseError string }`: Generic parsed Markdown document with typed frontmatter.
- `[markdown.go:ParseOptions]` — `type ParseOptions struct { MaxFileSize int64 }`: Document parsing limit configuration.
- `[markdown.go:DefaultParseOptions]` — `func DefaultParseOptions() ParseOptions`: Returns `ParseOptions` with `DefaultMaxFileSize`.
- `[markdown.go:ParseFile]` / `[markdown.go:ParseFileWithLimit]` — Open and parse a Markdown file into `*Document[F]` with default or explicit byte-size limits.
- `[markdown.go:ParseString]` — Parse a Markdown string into `*Document[F]` using `DefaultMaxFileSize`.
- `[markdown.go:ParseReader]` / `[markdown.go:ParseReaderWithLimit]` — Stream-parse a Markdown document from an `io.Reader` into `*Document[F]`.
- `[markdown.go:Render]` — `func Render[F any](fm F, body string, opts ...yaml.Option) (string, error)`: Marshals `fm` with `go.yaml.in/yaml/v4` (2-space indent and double-quote preference by default) and combines it with `body`.
- `[markdown.go:RenderEmptyFrontmatter]` — Formats a document with an empty `---\n---\n` fence followed by `body`.
- `[markdown.go:RenderBodyOnly]` — Formats a document without frontmatter, normalizing a trailing newline for non-empty bodies.

## Invariants

- `[markdown.go:ParseReaderWithLimit]` enforces `maxFileSize` (defaulting to `DefaultMaxFileSize` when `<= 0`) via `io.LimitReader` and returns an error if the stream exceeds the limit.
- Frontmatter is recognized strictly when line 1 (after an optional UTF-8 BOM) equals `"---"` (ignoring trailing spaces, tabs, or CR) up to the next matching `"---"` line; unclosed fences and YAML decode failures return both a partial `*Document[F]` (with `HasFrontmatter: true` and `ParseError` set) and a non-nil error.
- `[markdown.go:Render]` always emits a valid `---` frontmatter fence with trailing newline, followed by a blank line and trailing newline when `body` is non-empty.

## Verification

- Run: `go test ./pkg/markdown/...`
