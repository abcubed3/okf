// Package markdown provides generic parsing and rendering for Markdown documents
// with YAML frontmatter using go.yaml.in/yaml/v4.
package markdown

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"sync"

	"go.yaml.in/yaml/v4"
)

// DefaultMaxFileSize is the default maximum allowed document size in bytes (10MB).
const DefaultMaxFileSize = 10 * 1024 * 1024

const (
	defaultScannerBufSize   = 4 * 1024
	maxPooledScannerBufSize = 64 * 1024
)

var (
	utf8BOM     = []byte("\uFEFF")
	fenceMarker = []byte("---")

	scannerBufPool = sync.Pool{
		New: func() any {
			buf := make([]byte, 0, defaultScannerBufSize)
			return &buf
		},
	}
)

// Document represents a generic Markdown document with typed YAML frontmatter.
type Document[F any] struct {
	Path           string
	HasFrontmatter bool
	Frontmatter    F
	Body           string
	BodyStartLine  int
	ParseError     string
}

// ParseOptions configures document parsing limits.
type ParseOptions struct {
	// MaxFileSize is the maximum allowed file size in bytes. Defaults to DefaultMaxFileSize (10MB).
	MaxFileSize int64
}

// DefaultParseOptions returns sensible parsing defaults.
func DefaultParseOptions() ParseOptions {
	return ParseOptions{
		MaxFileSize: DefaultMaxFileSize,
	}
}

// ParseFile reads a Markdown document from disk and parses its YAML frontmatter into F.
func ParseFile[F any](fullPath, relPath string) (*Document[F], error) {
	return ParseFileWithLimit[F](fullPath, relPath, DefaultMaxFileSize)
}

// ParseFileWithLimit reads a Markdown document from disk with a maximum byte size limit
// and parses its YAML frontmatter into F.
func ParseFileWithLimit[F any](fullPath, relPath string, maxFileSize int64) (*Document[F], error) {
	file, err := os.Open(fullPath)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	return ParseReaderWithLimit[F](file, relPath, maxFileSize)
}

// ParseString parses a Markdown document string into a Document[F].
func ParseString[F any](content, relPath string) (*Document[F], error) {
	return ParseReaderWithLimit[F](strings.NewReader(content), relPath, DefaultMaxFileSize)
}

// ParseReader parses a Markdown document from an io.Reader using DefaultMaxFileSize.
func ParseReader[F any](r io.Reader, relPath string) (*Document[F], error) {
	return ParseReaderWithLimit[F](r, relPath, DefaultMaxFileSize)
}

type countingReader struct {
	r io.Reader
	n int64
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.n += int64(n)
	return n, err
}

// ParseReaderWithLimit parses a Markdown document from r with a maximum byte size limit.
//
// Frontmatter is recognized strictly when line 1 (after an optional UTF-8 BOM) equals "---"
// (ignoring trailing spaces, tabs, or CR) up to the next matching "---" line.
// If an opening "---" is not closed before EOF, a partial Document and error are returned.
// If YAML decoding fails, a partial Document (with Body and ParseError populated) and a
// wrapped error are returned.
func ParseReaderWithLimit[F any](r io.Reader, relPath string, maxFileSize int64) (*Document[F], error) {
	if maxFileSize <= 0 {
		maxFileSize = DefaultMaxFileSize
	}

	limit := maxFileSize + 1
	if maxFileSize == math.MaxInt64 {
		limit = math.MaxInt64
	}
	cr := &countingReader{r: io.LimitReader(r, limit)}
	scanner := bufio.NewScanner(cr)
	var maxTokenSize int
	if maxFileSize >= int64(math.MaxInt)-1 {
		maxTokenSize = math.MaxInt
	} else {
		maxTokenSize = int(maxFileSize) + 1
	}
	if maxTokenSize < 64*1024 {
		maxTokenSize = 64 * 1024
	}
	bufPtr := scannerBufPool.Get().(*[]byte)
	buf := (*bufPtr)[:0]
	defer func() {
		if cap(buf) <= maxPooledScannerBufSize {
			*bufPtr = buf[:0]
			scannerBufPool.Put(bufPtr)
		}
	}()
	scanner.Buffer(buf, maxTokenSize)

	var fmBuf bytes.Buffer
	var fmLineCount int
	var bodyBuilder strings.Builder

	frontmatterChecked := false
	hasFrontmatter := false

	lineCount := 0
	bodyStartLine := 0
	for scanner.Scan() {
		if cr.n > maxFileSize {
			return nil, fmt.Errorf("file size exceeds the limit of %d bytes", maxFileSize)
		}
		line := scanner.Bytes()
		lineCount++

		if lineCount == 1 {
			line = bytes.TrimPrefix(line, utf8BOM)
			if bytes.Equal(bytes.TrimRight(line, " \t\r"), fenceMarker) {
				hasFrontmatter = true
				continue
			}
			// First line is not "---", so no frontmatter block exists.
			frontmatterChecked = true
		}

		if hasFrontmatter && !frontmatterChecked {
			if bytes.Equal(bytes.TrimRight(line, " \t\r"), fenceMarker) {
				frontmatterChecked = true
				continue
			}
			if fmLineCount > 0 {
				fmBuf.WriteByte('\n')
			}
			fmBuf.Write(line)
			fmLineCount++
		} else {
			if bodyStartLine == 0 && len(line) > 0 {
				bodyStartLine = lineCount
			}
			if bodyBuilder.Len() > 0 {
				bodyBuilder.WriteByte('\n')
			}
			bodyBuilder.Write(line)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if cr.n > maxFileSize {
		return nil, fmt.Errorf("file size exceeds the limit of %d bytes", maxFileSize)
	}

	if hasFrontmatter && !frontmatterChecked {
		err := fmt.Errorf("unclosed frontmatter '---' fence")
		return &Document[F]{
			Path:           relPath,
			HasFrontmatter: true,
			ParseError:     err.Error(),
		}, err
	}

	body := bodyBuilder.String()

	var fm F
	if hasFrontmatter {
		fmBytes := fmBuf.Bytes()
		if len(bytes.TrimSpace(fmBytes)) > 0 {
			if err := yaml.Load(fmBytes, &fm); err != nil {
				wrapped := fmt.Errorf("failed to parse frontmatter YAML: %w", err)
				return &Document[F]{
					Path:           relPath,
					HasFrontmatter: true,
					Body:           body,
					BodyStartLine:  bodyStartLine,
					ParseError:     wrapped.Error(),
				}, wrapped
			}
		}
	}

	return &Document[F]{
		Path:           relPath,
		HasFrontmatter: hasFrontmatter,
		Frontmatter:    fm,
		Body:           body,
		BodyStartLine:  bodyStartLine,
	}, nil
}

// Render marshals frontmatter fm using go.yaml.in/yaml/v4 and combines it with body.
// By default it uses 2-space indentation and double quotes when quoting is needed;
// callers may pass additional yaml.Option values to customize YAML serialization.
func Render[F any](fm F, body string, opts ...yaml.Option) (string, error) {
	dumpOpts := make([]yaml.Option, 0, len(opts)+2)
	dumpOpts = append(dumpOpts, yaml.WithIndent(2), yaml.WithQuotePreference(yaml.QuoteDouble))
	dumpOpts = append(dumpOpts, opts...)

	fmBytes, err := yaml.Dump(&fm, dumpOpts...)
	if err != nil {
		return "", fmt.Errorf("failed to marshal frontmatter: %w", err)
	}

	var builder strings.Builder
	builder.WriteString("---\n")
	builder.Write(fmBytes)
	if len(fmBytes) > 0 && fmBytes[len(fmBytes)-1] != '\n' {
		builder.WriteByte('\n')
	}
	builder.WriteString("---\n")
	writeBody(&builder, body)
	return builder.String(), nil
}

// RenderEmptyFrontmatter formats a Markdown document with an empty frontmatter fence ("---\n---\n")
// followed by body.
func RenderEmptyFrontmatter(body string) string {
	var builder strings.Builder
	builder.WriteString("---\n---\n")
	writeBody(&builder, body)
	return builder.String()
}

// RenderBodyOnly formats a Markdown document without frontmatter, ensuring a trailing newline
// when body is non-empty.
func RenderBodyOnly(body string) string {
	if body == "" {
		return ""
	}
	trimmed := strings.TrimPrefix(body, "\n")
	if !strings.HasSuffix(trimmed, "\n") {
		trimmed += "\n"
	}
	return trimmed
}

func writeBody(builder *strings.Builder, body string) {
	if body == "" {
		return
	}
	if !strings.HasPrefix(body, "\n") {
		builder.WriteByte('\n')
	}
	builder.WriteString(body)
	if !strings.HasSuffix(body, "\n") {
		builder.WriteByte('\n')
	}
}
