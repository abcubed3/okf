// Package parser implements parsing logic to read OKF (Open Knowledge Format) concept files
// and organize them into a bundle structure.
package parser

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/markdown"
)

const DefaultMaxFileSize = markdown.DefaultMaxFileSize // 10MB

var citationLineRe = regexp.MustCompile(`^\[(\d+)\]\s+(?:\[([^\]]+)\]\(([^)]+)\)|(\S+))`)

// ParseOptions configures the parser settings.
type ParseOptions struct {
	// MaxFileSize is the maximum allowed file size in bytes. Defaults to 10MB.
	MaxFileSize int64
}

// DefaultParseOptions returns sensible parsing defaults.
func DefaultParseOptions() ParseOptions {
	return ParseOptions{
		MaxFileSize: DefaultMaxFileSize, // 10MB
	}
}

// ParseBundle traverses the directory and parses all OKF concepts.
// It scans the workspace for markdown files, skipping reserved documents like index.md and log.md.
func ParseBundle(ctx context.Context, rootPath string) (*bundle.Bundle, error) {
	return ParseBundleWithOptions(ctx, rootPath, DefaultParseOptions())
}

// ParseBundleWithOptions parses all OKF concepts in the rootPath with custom options.
// It parallelizes concept file parsing for scalability and restricts large files.
func ParseBundleWithOptions(ctx context.Context, rootPath string, opts ParseOptions) (*bundle.Bundle, error) {
	if opts.MaxFileSize <= 0 {
		opts.MaxFileSize = DefaultMaxFileSize // Fallback using default
	}

	absRoot, err := filepath.Abs(rootPath)
	if err != nil {
		return nil, fmt.Errorf("failed to get absolute path: %w", err)
	}

	info, err := os.Stat(absRoot)
	if err != nil {
		return nil, fmt.Errorf("root path does not exist: %w", err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("root path is not a directory")
	}

	b := bundle.NewBundle(absRoot)

	type fileJob struct {
		path      string
		relPath   string
		conceptID string
		size      int64
	}

	var jobs []fileJob

	// 1. Walk directory sequentially to collect all candidate file paths (fast metadata-only check)
	err = filepath.Walk(absRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}

		// Skip dot-directories (.git, .okf, .okf_cache, etc.) and node_modules
		if info.IsDir() {
			name := info.Name()
			if path != absRoot && (strings.HasPrefix(name, ".") || name == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}

		// Check if it's a markdown file
		if filepath.Ext(path) != ".md" {
			return nil
		}

		// Get relative path
		relPath, err := filepath.Rel(absRoot, path)
		if err != nil {
			return err
		}

		filename := filepath.Base(relPath)
		// Skip reserved files from being parsed as regular concepts.
		// Record index.md and log.md files for metadata extraction, structural conformance, and link checks.
		if filename == "index.md" || filename == "log.md" {
			relSlash := filepath.ToSlash(relPath)
			id := strings.TrimSuffix(relSlash, ".md")
			var reservedDoc *bundle.Concept
			if info.Size() > opts.MaxFileSize {
				reservedDoc = &bundle.Concept{
					ID:         id,
					Path:       relPath,
					ParseError: fmt.Sprintf("file size %d bytes exceeds the limit of %d bytes", info.Size(), opts.MaxFileSize),
				}
			} else {
				doc, parseErr := markdown.ParseFileWithLimit[bundle.Frontmatter](path, relPath, opts.MaxFileSize)
				c := conceptFromMarkdownDoc(doc, id)
				if parseErr != nil {
					if c == nil {
						c = &bundle.Concept{ID: id, Path: relPath}
					}
					c.ParseError = parseErr.Error()
				}
				reservedDoc = c
			}
			if reservedDoc != nil {
				if filename == "index.md" {
					if relSlash == "index.md" && reservedDoc.ParseError == "" {
						b.OKFVersion = reservedDoc.Frontmatter.OKFVersion
						b.Title = reservedDoc.Frontmatter.Title
						b.Description = reservedDoc.Frontmatter.Desc
						b.License = reservedDoc.Frontmatter.License
					}
					b.IndexFiles[relSlash] = reservedDoc
				} else {
					b.LogFiles[relSlash] = reservedDoc
				}
			}
			return nil
		}

		// Calculate Concept ID (relative path without .md)
		conceptID := strings.TrimSuffix(filepath.ToSlash(relPath), ".md")
		jobs = append(jobs, fileJob{
			path:      path,
			relPath:   relPath,
			conceptID: conceptID,
			size:      info.Size(),
		})

		return nil
	})

	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("error walking bundle path: %w", err)
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}

	if len(jobs) == 0 {
		return b, nil
	}

	// 2. Setup parallel parsing workers
	numWorkers := runtime.NumCPU()
	if numWorkers > len(jobs) {
		numWorkers = len(jobs)
	}

	jobsChan := make(chan fileJob, len(jobs))
	resultsChan := make(chan *bundle.Concept, len(jobs))

	var wg sync.WaitGroup
	wg.Add(numWorkers)

	for i := 0; i < numWorkers; i++ {
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case job, ok := <-jobsChan:
					if !ok {
						return
					}
					var concept *bundle.Concept
					if job.size > opts.MaxFileSize {
						parseErr := fmt.Errorf("file size %d bytes exceeds the limit of %d bytes", job.size, opts.MaxFileSize)
						concept = &bundle.Concept{
							ID:         job.conceptID,
							Path:       job.relPath,
							ParseError: parseErr.Error(),
						}
					} else {
						doc, parseErr := markdown.ParseFileWithLimit[bundle.Frontmatter](job.path, job.relPath, opts.MaxFileSize)
						if parseErr != nil {
							concept = &bundle.Concept{
								ID:         job.conceptID,
								Path:       job.relPath,
								ParseError: parseErr.Error(),
							}
						} else {
							concept = conceptFromMarkdownDoc(doc, job.conceptID)
						}
					}
					select {
					case <-ctx.Done():
						return
					case resultsChan <- concept:
					}
				}
			}
		}()
	}

	// Push jobs to channel
	for _, job := range jobs {
		jobsChan <- job
	}
	close(jobsChan)

	// Wait for workers to finish and close results channel
	go func() {
		wg.Wait()
		close(resultsChan)
	}()

	// Collect parsed concepts; per OKF v0.3 §4.1 & §11, non-reserved .md files without
	// parseable YAML errors that lack frontmatter or a non-empty 'type' field (such as
	// README.md, AGENTS.md, CONTRIBUTING.md, or SKILL.md) are skipped as non-concepts.
	for concept := range resultsChan {
		if concept.ParseError != "" {
			b.Concepts[concept.ID] = concept
			continue
		}
		if !concept.HasFrontmatter || strings.TrimSpace(concept.Frontmatter.Type) == "" {
			b.SkippedFiles = append(b.SkippedFiles, filepath.ToSlash(concept.Path))
			continue
		}
		b.Concepts[concept.ID] = concept
	}
	slices.Sort(b.SkippedFiles)

	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}

	return b, nil
}

// ParseConceptFile reads a single file from the filesystem and splits it into frontmatter and body.
func ParseConceptFile(fullPath, relPath, conceptID string) (*bundle.Concept, error) {
	doc, err := markdown.ParseFile[bundle.Frontmatter](fullPath, relPath)
	return conceptFromMarkdownDoc(doc, conceptID), err
}

// ParseConceptReader parses from an io.Reader (useful for unit testing).
// It extracts the YAML frontmatter block enclosed between "---" markers and retrieves the markdown body.
func ParseConceptReader(r io.Reader, relPath, conceptID string) (*bundle.Concept, error) {
	doc, err := markdown.ParseReader[bundle.Frontmatter](r, relPath)
	return conceptFromMarkdownDoc(doc, conceptID), err
}

func conceptFromMarkdownDoc(doc *markdown.Document[bundle.Frontmatter], conceptID string) *bundle.Concept {
	if doc == nil {
		return nil
	}
	var citations []bundle.Citation
	if doc.Body != "" {
		citations = ParseCitationsFromMarkdown(doc.Body)
	}
	return &bundle.Concept{
		ID:             conceptID,
		Path:           doc.Path,
		Frontmatter:    doc.Frontmatter,
		HasFrontmatter: doc.HasFrontmatter,
		Body:           doc.Body,
		Citations:      citations,
	}
}

// ParseCitationsFromMarkdown extracts concept citations from under the '# Citations' section.
func ParseCitationsFromMarkdown(body string) []bundle.Citation {
	var citations []bundle.Citation
	lines := strings.Split(body, "\n")
	inCitations := false

	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		// Detect # Citations header
		if strings.HasPrefix(line, "#") {
			headerText := strings.TrimSpace(strings.TrimLeft(line, "#"))
			if strings.ToLower(headerText) == "citations" {
				inCitations = true
				continue
			} else {
				inCitations = false
			}
		}

		if inCitations {
			matches := citationLineRe.FindStringSubmatch(line)
			if len(matches) > 0 {
				var numVal int
				_, _ = fmt.Sscanf(matches[1], "%d", &numVal)

				title := matches[2]
				uri := matches[3]
				if uri == "" {
					uri = matches[4]
					title = uri
				}

				citations = append(citations, bundle.Citation{
					Number: numVal,
					Title:  title,
					URI:    uri,
				})
			}
		}
	}
	return citations
}
