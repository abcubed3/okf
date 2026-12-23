// Package generator compiles an OKF bundle into an interactive static web application.
package generator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/export"
	"github.com/abcubed3/okf/pkg/internal/links"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/uitokens"
	"golang.org/x/sync/errgroup"
)

// ConceptJSON matches the client-side JSON format for a single concept's full data (including body).
type ConceptJSON struct {
	// ID is the unique identifier (e.g. "tables/users").
	ID string `json:"id"`
	// Path is the relative file path within the bundle.
	Path string `json:"path"`
	// Type is the category of the concept.
	Type string `json:"type"`
	// Title is a human-readable title.
	Title string `json:"title"`
	// Description is a short summary description.
	Description string `json:"description"`
	// Resource is the underlying physical resource name.
	Resource string `json:"resource,omitempty"`
	// Tags are label terms for search filtering.
	Tags []string `json:"tags,omitempty"`
	// Timestamp is the RFC3339 formatted generation/update time.
	Timestamp string `json:"timestamp,omitempty"`

	// --- OKF v0.2 / v0.3 Trust, Lifecycle & Computation Signals ---
	Status          string               `json:"status,omitempty"`
	SupersededBy    string               `json:"supersededBy,omitempty"`
	TrustTier       string               `json:"trustTier,omitempty"`
	StaleAfter      string               `json:"staleAfter,omitempty"`
	Sources         []bundle.Source      `json:"sources,omitempty"`
	UsageWindow     *bundle.UsageWindow  `json:"usageWindow,omitempty"`
	Generated       *bundle.ActorInfo    `json:"generated,omitempty"`
	Verified        bundle.ActorInfoList `json:"verified,omitempty"`
	Runtime         string               `json:"runtime,omitempty"`
	Parameters      []bundle.Parameter   `json:"parameters,omitempty"`
	Computation     string               `json:"computation,omitempty"`
	Executor        *bundle.Executor     `json:"executor,omitempty"`
	Attester        *bundle.Attester     `json:"attester,omitempty"`
	SanctionedQuery string               `json:"sanctionedQuery,omitempty"`
	Attestation     *bundle.Attestation  `json:"attestation,omitempty"`

	// Body is the raw markdown content of this concept.
	Body string `json:"body"`
	// Citations holds the list of supporting citations.
	Citations []bundle.Citation `json:"citations,omitempty"`
}

// ConceptIndexEntry is a lightweight summary used for the bundle index — no body.
type ConceptIndexEntry struct {
	// ID is the unique identifier (e.g. "tables/users").
	ID string `json:"id"`
	// Type is the category of the concept.
	Type string `json:"type"`
	// Title is a human-readable title.
	Title string `json:"title"`
	// Description is a short summary description.
	Description string `json:"description"`
	// Resource is the underlying physical resource name.
	Resource string `json:"resource,omitempty"`
	// Tags are label terms for search filtering.
	Tags []string `json:"tags,omitempty"`
	// Timestamp is the RFC3339 formatted generation/update time.
	Timestamp string `json:"timestamp,omitempty"`

	// --- OKF v0.2 / v0.3 Trust Signals ---
	Status       string `json:"status,omitempty"`
	SupersededBy string `json:"supersededBy,omitempty"`
	TrustTier    string `json:"trustTier,omitempty"`
	StaleAfter   string `json:"staleAfter,omitempty"`

	// Excerpt is a short snippet of the body content for search.
	Excerpt string `json:"excerpt,omitempty"`
}

// GraphEdge represents a relationship between two concepts for the visualizer.
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// BundleJSONData matches the client-side JSON format for the entire bundle index.
// Individual concept bodies are NOT included here; they are fetched dynamically from concepts/<id>.json.
type BundleJSONData struct {
	// Title is the overall name of the documentation catalog.
	Title string `json:"title"`
	// Description is the optional bundle overview from root index.md frontmatter (OKF v0.3 §8.1).
	Description string `json:"description,omitempty"`
	// OKFVersion is the targeted OKF spec version from root index.md frontmatter.
	OKFVersion string `json:"okfVersion,omitempty"`
	// License is the optional bundle license from root index.md frontmatter (OKF v0.3 §8.1).
	License string `json:"license,omitempty"`
	// Concepts maps each unique Concept ID to its lightweight index entry.
	Concepts map[string]ConceptIndexEntry `json:"concepts"`
	// Types lists all unique concept types present in the bundle.
	Types []string `json:"types"`
	// Tags lists all unique tags present across all concepts.
	Tags []string `json:"tags"`
	// Index holds the content of the index.md file, if available.
	Index string `json:"index,omitempty"`
	// Log holds the content of the log.md update log, if available.
	Log string `json:"log,omitempty"`
	// Links holds all the edges in the knowledge graph.
	Links []GraphEdge `json:"links"`
}

// templateData is the Go struct passed to the HTML template.
type templateData struct {
	Title            string
	BundleJSON       template.JS
	JSONLD           template.HTML
	TokensCSS        template.CSS
	TypeColorsJSON   template.JS
	DefaultTypeColor template.JS
}

// Generate compiles the OKF bundle into an interactive static web application using default parse options.
// Individual concept bodies are written to separate JSON files under concepts/<id>.json
// to decouple the index bundle from full-body payloads and enable dynamic fetching.
func Generate(bundlePath, outputPath string) error {
	return GenerateWithOptions(bundlePath, outputPath, parser.DefaultParseOptions())
}

// GenerateWithOptions compiles the OKF bundle into an interactive static web application
// using the provided parser options (including ignore rules).
func GenerateWithOptions(bundlePath, outputPath string, parseOpts parser.ParseOptions) error {
	// 1. Verify and parse the bundle
	b, err := parser.ParseBundleWithOptions(context.Background(), bundlePath, parseOpts)
	if err != nil {
		return fmt.Errorf("failed to parse bundle: %w", err)
	}

	bundleRoot, err := links.OpenBundleRoot(bundlePath)
	if err != nil {
		return fmt.Errorf("failed to open bundle root: %w", err)
	}
	defer func() { _ = bundleRoot.Close() }()

	ignoreMatcher, err := parser.NewIgnoreMatcher(bundleRoot, parseOpts)
	if err != nil {
		return fmt.Errorf("failed to initialize ignore matcher: %w", err)
	}

	// 2. Parse reserved files (index.md, log.md) with symlink containment
	var indexContent string
	if data, err := bundleRoot.ReadFile("index.md"); err == nil {
		indexContent = string(data)
	}

	var logContent string
	if data, err := bundleRoot.ReadFile("log.md"); err == nil {
		logContent = string(data)
	}

	// Determine bundle title from root index.md frontmatter, then first heading, then directory name
	title := strings.TrimSpace(b.Title)
	if title == "" {
		title = extractTitleFromMarkdown(indexContent)
	}
	if title == "" {
		title = filepath.Base(b.Path)
		if title == "." || title == "" {
			title = "OKF Knowledge Bundle"
		}
	}

	// 3. Ensure output directory exists
	if err := os.MkdirAll(outputPath, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}

	// 4. Reset concepts sub-directory so removed or renamed concepts do not leave stale JSON files
	conceptsDir := filepath.Join(outputPath, "concepts")
	if err := os.RemoveAll(conceptsDir); err != nil {
		return fmt.Errorf("failed to clean concepts directory: %w", err)
	}
	if err := os.MkdirAll(conceptsDir, 0755); err != nil {
		return fmt.Errorf("failed to create concepts directory: %w", err)
	}

	// 5. Build the lightweight bundle index (no concept bodies)
	jsonData := BundleJSONData{
		Title:       title,
		Description: b.Description,
		OKFVersion:  b.OKFVersion,
		License:     b.License,
		Concepts:    make(map[string]ConceptIndexEntry, len(b.Concepts)),
		Types:       b.ListTypes(),
		Tags:        b.ListTags(),
		Index:       indexContent,
		Log:         logContent,
	}

	graph := assembly.BuildGraph(b)
	for fromID, node := range graph.Nodes {
		for _, toID := range node.OutLinks {
			jsonData.Links = append(jsonData.Links, GraphEdge{From: fromID, To: toID})
		}
	}

	for id, c := range b.Concepts {
		if c.ParseError != "" {
			continue
		}

		excerpt := c.Body
		if len(excerpt) > 300 {
			runes := []rune(excerpt)
			if len(runes) > 300 {
				excerpt = string(runes[:297]) + "..."
			}
		}

		ts := c.Frontmatter.Timestamp
		if ts == "" && c.Frontmatter.Generated != nil {
			ts = c.Frontmatter.Generated.At
		}

		jsonData.Concepts[id] = ConceptIndexEntry{
			ID:           c.ID,
			Type:         c.Frontmatter.Type,
			Title:        c.Frontmatter.Title,
			Description:  c.Frontmatter.Desc,
			Resource:     c.Frontmatter.Resource,
			Tags:         c.Frontmatter.Tags,
			Timestamp:    ts,
			Status:       string(c.Frontmatter.Status),
			SupersededBy: c.Frontmatter.SupersededBy,
			TrustTier:    c.TrustTier(),
			StaleAfter:   c.Frontmatter.StaleAfter,
			Excerpt:      excerpt,
		}
	}

	bundleJSONBytes, err := json.Marshal(jsonData)
	if err != nil {
		return fmt.Errorf("failed to serialize bundle to JSON: %w", err)
	}

	// 6. Copy non-markdown assets from bundle source before writing generated files
	// so freshly generated concept JSONs and viz.html cannot be overwritten by stale bundle files.
	if err := copyAssets(bundleRoot, outputPath, ignoreMatcher); err != nil {
		return fmt.Errorf("failed to copy assets: %w", err)
	}

	// 7. Write individual concept JSON files concurrently
	var g errgroup.Group
	for id, c := range b.Concepts {
		if c.ParseError != "" {
			continue
		}
		g.Go(func() error {
			ts := c.Frontmatter.Timestamp
			if ts == "" && c.Frontmatter.Generated != nil {
				ts = c.Frontmatter.Generated.At
			}
			sq := c.ResolvedQuery(b.Path)
			cJSON := ConceptJSON{
				ID:              c.ID,
				Path:            c.Path,
				Type:            c.Frontmatter.Type,
				Title:           c.Frontmatter.Title,
				Description:     c.Frontmatter.Desc,
				Resource:        c.Frontmatter.Resource,
				Tags:            c.Frontmatter.Tags,
				Timestamp:       ts,
				Status:          string(c.Frontmatter.Status),
				SupersededBy:    c.Frontmatter.SupersededBy,
				TrustTier:       c.TrustTier(),
				StaleAfter:      c.Frontmatter.StaleAfter,
				Sources:         c.Frontmatter.Sources,
				UsageWindow:     c.Frontmatter.UsageWindow,
				Generated:       c.Frontmatter.Generated,
				Verified:        c.Frontmatter.Verified,
				Runtime:         c.Frontmatter.Runtime,
				Parameters:      c.Frontmatter.Parameters,
				Computation:     c.Frontmatter.Computation,
				Executor:        c.Frontmatter.Executor,
				Attester:        c.Frontmatter.Attester,
				SanctionedQuery: sq,
				Attestation:     c.Frontmatter.Attestation,
				Body:            c.Body,
				Citations:       c.Citations,
			}
			cJSONBytes, err := json.Marshal(cJSON)
			if err != nil {
				return fmt.Errorf("failed to serialize concept %q: %w", id, err)
			}

			// The concept JSON path mirrors the concept ID hierarchy, e.g. concepts/tables/users.json
			cPath := filepath.Join(conceptsDir, filepath.FromSlash(id)+".json")
			if err := os.MkdirAll(filepath.Dir(cPath), 0755); err != nil {
				return fmt.Errorf("failed to create concept dir for %q: %w", id, err)
			}
			if err := os.WriteFile(cPath, cJSONBytes, 0644); err != nil {
				return fmt.Errorf("failed to write concept JSON %q: %w", id, err)
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return fmt.Errorf("failed to write concept files: %w", err)
	}

	// 8. Render viz.html using html/template (XSS-safe)
	tmpl, err := template.New("okf-doc").Parse(HTMLTemplate)
	if err != nil {
		return fmt.Errorf("failed to parse HTML template: %w", err)
	}

	destHTMLPath := filepath.Join(outputPath, "viz.html")
	f, err := os.Create(destHTMLPath)
	if err != nil {
		return fmt.Errorf("failed to create destination HTML file: %w", err)
	}
	defer f.Close()

	jsonLdStr, err := export.GetCompactMetadataJSONLD(b)
	if err != nil {
		return fmt.Errorf("failed to generate JSON-LD: %w", err)
	}

	defaultTypeColorJSON, err := json.Marshal(uitokens.DefaultTypeColor)
	if err != nil {
		return fmt.Errorf("failed to serialize default type color: %w", err)
	}

	tmplData := templateData{
		Title:            title,
		BundleJSON:       template.JS(bundleJSONBytes),
		JSONLD:           template.HTML("<!-- Schema.org JSON-LD Graph Bridge -->\n<script type=\"application/ld+json\">\n" + jsonLdStr + "\n</script>"),
		TokensCSS:        template.CSS(uitokens.CSS()),
		TypeColorsJSON:   template.JS(uitokens.TypeColorsJSON()),
		DefaultTypeColor: template.JS(defaultTypeColorJSON),
	}

	if err := tmpl.Execute(f, tmplData); err != nil {
		return fmt.Errorf("failed to execute HTML template: %w", err)
	}

	return nil
}

// extractTitleFromMarkdown pulls the first `# ` header from markdown.
func extractTitleFromMarkdown(md string) string {
	lines := strings.SplitSeq(md, "\n")
	for line := range lines {
		trimmed := strings.TrimSpace(line)
		if after, ok := strings.CutPrefix(trimmed, "# "); ok {
			return strings.TrimSpace(after)
		}
	}
	return ""
}

// copyAssets walks the bundleRoot's resolved directory and copies non-markdown files to destDir,
// skipping hidden/ignored paths and any symlink whose resolved target escapes the bundle root.
func copyAssets(bundleRoot *links.BundleRoot, destDir string, ignoreMatcher *parser.IgnoreMatcher) error {
	walkRoot := bundleRoot.RealRoot()
	return filepath.Walk(walkRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		// Skip hidden files/directories (like .git) and node_modules
		if (strings.HasPrefix(info.Name(), ".") && info.Name() != ".") || (info.IsDir() && info.Name() == "node_modules") {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		relPath, err := filepath.Rel(walkRoot, path)
		if err != nil {
			return err
		}
		if relPath == "." {
			return nil
		}

		if info.IsDir() {
			if ignoreMatcher != nil {
				if ignoreMatcher.Match(relPath, true) {
					return filepath.SkipDir
				}
				if err := ignoreMatcher.LoadDir(relPath); err != nil {
					return err
				}
			}
			destPath := filepath.Join(destDir, relPath)
			return os.MkdirAll(destPath, info.Mode())
		}

		if ignoreMatcher != nil && ignoreMatcher.Match(relPath, false) {
			return nil
		}

		destPath := filepath.Join(destDir, relPath)

		// Skip markdown files (their content is served from concept JSON files)
		ext := filepath.Ext(path)
		if ext == ".md" {
			return nil
		}

		// Skip go module or binary artifacts
		if info.Name() == "go.mod" || info.Name() == "go.sum" || info.Name() == "okf" {
			return nil
		}

		if err := copyFile(bundleRoot, relPath, destPath); err != nil {
			if errors.Is(err, links.ErrPathEscapesRoot) {
				return nil
			}
			return err
		}
		return nil
	})
}

// copyFile copies a single bundle-contained file from bundleRoot/relPath to dst.
func copyFile(bundleRoot *links.BundleRoot, relPath, dst string) error {
	in, err := bundleRoot.Open(relPath)
	if err != nil {
		return err
	}
	defer in.Close()

	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return nil
	}

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	if err != nil {
		return err
	}
	return out.Sync()
}
