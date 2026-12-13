package generator

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGenerate(t *testing.T) {
	// Locate testdata sample relative to this package directory
	samplePath := filepath.Join("..", "..", "testdata", "bundles", "sample")

	// Ensure the sample path exists before testing
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("Skipping TestGenerate: sample data directory %q not found", samplePath)
	}

	// Create temporary directory for output
	tempOutDir := t.TempDir()

	// Generate documentation
	err := Generate(samplePath, tempOutDir)
	if err != nil {
		t.Fatalf("Generate() failed: %v", err)
	}

	// Verify viz.html exists
	indexPath := filepath.Join(tempOutDir, "viz.html")
	info, err := os.Stat(indexPath)
	if err != nil {
		t.Fatalf("viz.html was not generated: %v", err)
	}
	if info.IsDir() {
		t.Fatal("expected viz.html to be a file, but it is a directory")
	}

	// Read viz.html content
	contentBytes, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatalf("failed to read viz.html: %v", err)
	}
	content := string(contentBytes)

	// Verify key elements are in viz.html
	expectedSubstrings := []string{
		"<title>GA4 Sample Merchandise Store Knowledge Catalog — OKF Documentation</title>",
		`"title":"GA4 Sample Merchandise Store Knowledge Catalog"`,
		`"id":"tables/users"`,
		`"id":"tables/orders"`,
		`"id":"playbooks/cleanup"`,
		`"type":"BigQuery Table"`,
		`"type":"Playbook"`,
		`# GA4 Sample Merchandise Store Knowledge Catalog`, // Should be in the index key
		`<!-- Schema.org JSON-LD Graph Bridge -->`,
		`"Dataset"`,
		`"TechArticle"`,
	}

	for _, expected := range expectedSubstrings {
		if !strings.Contains(content, expected) {
			t.Errorf("expected generated viz.html to contain %q, but it did not", expected)
		}
	}

	// Verify that markdown files are NOT copied to the output directory
	err = filepath.Walk(tempOutDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if !info.IsDir() && filepath.Ext(path) == ".md" {
			t.Errorf("found copied markdown file in output directory: %s", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("failed to walk output directory: %v", err)
	}
}

func TestExtractTitleFromMarkdown(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		expected string
	}{
		{
			name: "Standard Title",
			input: `# My Awesome Title
Some description here.`,
			expected: "My Awesome Title",
		},
		{
			name: "Title with leading/trailing spaces",
			input: `  
#   Space Title  
More text`,
			expected: "Space Title",
		},
		{
			name:     "No Title",
			input:    `No title heading here`,
			expected: "",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := extractTitleFromMarkdown(tt.input)
			if result != tt.expected {
				t.Errorf("expected %q, got %q", tt.expected, result)
			}
		})
	}
}

func BenchmarkGenerate(b *testing.B) {
	samplePath := filepath.Join("..", "..", "testdata", "bundles", "sample")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		b.Skipf("sample data directory %q not found", samplePath)
	}

	tempOutDir, err := os.MkdirTemp("", "okf-bench-gen-*")
	if err != nil {
		b.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempOutDir)

	for b.Loop() {
		err := Generate(samplePath, tempOutDir)
		if err != nil {
			b.Fatalf("Generate() failed: %v", err)
		}
	}
}

func TestGenerate_V03BundlePortalAndRootLinks(t *testing.T) {
	v03Path := filepath.Join("..", "..", "testdata", "bundles", "v0_3-example")
	if _, err := os.Stat(v03Path); os.IsNotExist(err) {
		t.Skipf("v0_3-example bundle %q not found", v03Path)
	}

	outDir := t.TempDir()
	if err := Generate(v03Path, outDir); err != nil {
		t.Fatalf("Generate(v0_3-example) failed: %v", err)
	}

	vizBytes, err := os.ReadFile(filepath.Join(outDir, "viz.html"))
	if err != nil {
		t.Fatalf("read viz.html: %v", err)
	}
	viz := string(vizBytes)
	for _, want := range []string{
		`"okfVersion":"0.3"`,
		`"license":"Apache-2.0"`,
		`if (path.charAt(0) === '/')`,
	} {
		if !strings.Contains(viz, want) {
			t.Errorf("expected viz.html to contain %q", want)
		}
	}

	compJSONBytes, err := os.ReadFile(filepath.Join(outDir, "concepts", "computations", "mrr.json"))
	if err != nil {
		t.Fatalf("read concepts/computations/mrr.json: %v", err)
	}
	compJSON := string(compJSONBytes)
	for _, want := range []string{
		`"type":"Attested Computation"`,
		`"runtime":"bigquery"`,
		`"sanctionedQuery":"SELECT`,
	} {
		if !strings.Contains(compJSON, want) {
			t.Errorf("expected computations/mrr.json to contain %q, got:\n%s", want, compJSON)
		}
	}
}

func TestHTMLTemplate_FocusVisibleTokensAndNoOutlineSuppression(t *testing.T) {
	for _, forbidden := range []string{"outline: none", "outline:none", "outline: 0", "outline:0"} {
		if strings.Contains(HTMLTemplate, forbidden) {
			t.Errorf("HTMLTemplate must not suppress focus outlines with %q", forbidden)
		}
	}

	required := []string{
		"--focus-ring-color:",
		"--focus-ring-width:",
		"--focus-ring-offset:",
		"outline: var(--focus-ring-width) solid var(--focus-ring-color);",
		"outline-offset: var(--focus-ring-offset);",
		"select.ctrl-select:focus-visible",
		"button.ctrl-btn:focus-visible",
		"button.icon-btn:focus-visible",
		"input#search:focus-visible",
		"select#filter-type:focus-visible",
		".nav-item:focus-visible",
		"button.log-btn:focus-visible",
		"button.close-log:focus-visible",
		"#detail-backlinks a:focus-visible",
	}
	for _, want := range required {
		if !strings.Contains(HTMLTemplate, want) {
			t.Errorf("HTMLTemplate missing expected focus-visible CSS %q", want)
		}
	}
}

func TestGenerate_XSSSanitizationInVizHTML(t *testing.T) {
	bundleDir := t.TempDir()
	tablesDir := filepath.Join(bundleDir, "tables")
	if err := os.MkdirAll(tablesDir, 0755); err != nil {
		t.Fatalf("mkdir tables: %v", err)
	}

	indexMD := "# XSS Regression Bundle\n\nTest bundle for viz.html sanitization.\n"
	if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte(indexMD), 0644); err != nil {
		t.Fatalf("write index.md: %v", err)
	}

	logMD := "# Update Log\n\n<iframe src=\"about:blank\" data-inert-marker=\"okf-xss-check\"></iframe>\n\nSafe log entry.\n"
	if err := os.WriteFile(filepath.Join(bundleDir, "log.md"), []byte(logMD), 0644); err != nil {
		t.Fatalf("write log.md: %v", err)
	}

	conceptMD := `---
type: BigQuery Table
title: XSS Check Table
description: Verifies quote escaping and HTML sanitization
resource: 'https://example.com/" data-inert-attr="okf-attr-breakout'
status: 'active" data-inert-status="okf-status-breakout'
tags:
  - 'tag"quote'
---

<iframe src="about:blank" data-inert-marker="okf-xss-check"></iframe>

> [!NOTE]
> Preserved GFM alert content.

[Unsafe JS](javascript:alert(1))
![Unsafe Data Img](data:image/svg+xml,<svg/>)

## Citations
[1] [Data Scheme Citation](data:text/plain,okf-uri-scheme-check)
[2] [Relative Spec](./docs/spec.pdf)
`
	if err := os.WriteFile(filepath.Join(tablesDir, "xss_check.md"), []byte(conceptMD), 0644); err != nil {
		t.Fatalf("write concept md: %v", err)
	}

	outDir := t.TempDir()
	if err := Generate(bundleDir, outDir); err != nil {
		t.Fatalf("Generate() failed: %v", err)
	}

	vizBytes, err := os.ReadFile(filepath.Join(outDir, "viz.html"))
	if err != nil {
		t.Fatalf("read viz.html: %v", err)
	}
	viz := string(vizBytes)

	required := []string{
		`dompurify@3.2.4/dist/purify.min.js`,
		`integrity="sha256-`,
		`.replace(/"/g, '&quot;')`,
		`.replace(/'/g, '&#39;')`,
		`function safeHref(uri)`,
		`function safeClassToken(s)`,
		`function sanitizeHtml(dirty)`,
		`bodyEl.innerHTML = sanitizeHtml(marked.parse(`,
		`logBody.innerHTML = sanitizeHtml(marked.parse(bundle.log))`,
		`var safeUri = safeHref(rawUri);`,
		`var safeRes = safeHref(meta.resource);`,
	}
	for _, want := range required {
		if !strings.Contains(viz, want) {
			t.Errorf("expected viz.html to contain %q", want)
		}
	}

	forbidden := []string{
		`bodyEl.innerHTML = marked.parse(`,
		`logBody.innerHTML = marked.parse(`,
		`d.textContent = String(s);`,
		`href="javascript:void(0)"`,
		`a.href = 'javascript:void(0)'`,
	}
	for _, bad := range forbidden {
		if strings.Contains(viz, bad) {
			t.Errorf("expected viz.html NOT to contain unsafe pattern %q", bad)
		}
	}

	// Ensure concept JSON was generated with parsed citations
	conceptBytes, err := os.ReadFile(filepath.Join(outDir, "concepts", "tables", "xss_check.json"))
	if err != nil {
		t.Fatalf("expected concept JSON to exist: %v", err)
	}
	if !strings.Contains(string(conceptBytes), `"citations":[`) {
		t.Errorf("expected concept JSON to include parsed citations, got: %s", string(conceptBytes))
	}
}
