package generator

import (
	"encoding/json"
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
		`<main class="main">`,
		`<label class="ctrl-label" for="layout-select">Layout</label>`,
		`aria-label="Search concepts"`,
		`aria-label="Filter by concept type"`,
		`aria-label="Close update log"`,
		`aria-pressed="false"`,
		`<nav id="nav-tree" aria-label="Concepts"></nav>`,
		`<div id="graph" role="region" aria-label="Concept relationship graph" tabindex="0" aria-describedby="graph-hint">`,
		`Click a node or use Arrow keys and Enter to inspect`,
		`id="graph-status"`,
		`#graph:focus-visible`,
		`node.kb-focused`,
		`graphEl.addEventListener('keydown'`,
		`var item = document.createElement('button');`,
		`item.type = 'button';`,
		`aria-current`,
		`function makeCodeBlocksFocusable(container)`,
		`makeCodeBlocksFocusable(bodyEl);`,
		`makeCodeBlocksFocusable(logBody);`,
		`.nav-item:focus-visible`,
		`.markdown-body pre:focus-visible`,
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

func TestGenerate_ResponsiveSidebarDrawerAndMobileLayout(t *testing.T) {
	samplePath := filepath.Join("..", "..", "testdata", "bundles", "sample")
	if _, err := os.Stat(samplePath); os.IsNotExist(err) {
		t.Skipf("Skipping TestGenerate_ResponsiveSidebarDrawerAndMobileLayout: sample data directory %q not found", samplePath)
	}

	tempOutDir := t.TempDir()
	if err := Generate(samplePath, tempOutDir); err != nil {
		t.Fatalf("Generate() failed: %v", err)
	}

	contentBytes, err := os.ReadFile(filepath.Join(tempOutDir, "viz.html"))
	if err != nil {
		t.Fatalf("failed to read viz.html: %v", err)
	}
	content := string(contentBytes)

	requiredSubstrings := []string{
		`id="menu-btn"`,
		`aria-controls="sidebar"`,
		`aria-expanded="false"`,
		`aria-label="Toggle navigation"`,
		`id="sidebar"`,
		`aria-label="Concept navigation"`,
		`id="sidebar-backdrop"`,
		`flex-direction: column;`,
		`setSidebarOpen`,
		`cy.resize()`,
	}
	for _, want := range requiredSubstrings {
		if !strings.Contains(content, want) {
			t.Errorf("expected generated viz.html to contain %q, but it did not", want)
		}
	}

	if strings.Contains(content, "aside { display: none; }") {
		t.Error("expected generated viz.html not to contain `aside { display: none; }`")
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
		`<nav id="nav-tree" aria-label="Concepts"></nav>`,
		`<div id="graph" role="region" aria-label="Concept relationship graph" tabindex="0" aria-describedby="graph-hint">`,
		`Click a node or use Arrow keys and Enter to inspect`,
		`id="graph-status"`,
		`#graph:focus-visible`,
		`node.kb-focused`,
		`graphEl.addEventListener('keydown'`,
		`var item = document.createElement('button');`,
		`aria-current`,
		`makeCodeBlocksFocusable`,
		`.nav-item:focus-visible`,
		`.markdown-body pre:focus-visible`,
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
		".markdown-body pre:focus-visible",
		"#graph:focus-visible",
	}
	for _, want := range required {
		if !strings.Contains(HTMLTemplate, want) {
			t.Errorf("HTMLTemplate missing expected focus-visible CSS %q", want)
		}
	}
}

func TestGenerate_SymlinkContainment(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := filepath.Join(baseDir, "outside")
	bundleDir := filepath.Join(baseDir, "bundle")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "shared"), 0o755); err != nil {
		t.Fatal(err)
	}

	const (
		outsideAssetCanary   = "OUTSIDE_ASSET_CANARY_123"
		outsideIndexCanary   = "OUTSIDE_INDEX_CANARY_456"
		outsideLogCanary     = "OUTSIDE_LOG_CANARY_789"
		outsideConceptCanary = "OUTSIDE_CONCEPT_CANARY_000"
	)

	outsideAsset := filepath.Join(outsideDir, "secret_asset.txt")
	outsideIndex := filepath.Join(outsideDir, "secret_index.md")
	outsideLog := filepath.Join(outsideDir, "secret_log.md")
	outsideConcept := filepath.Join(outsideDir, "secret_concept.md")

	if err := os.WriteFile(outsideAsset, []byte(outsideAssetCanary), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideIndex, []byte("# "+outsideIndexCanary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideLog, []byte("# Log\n"+outsideLogCanary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideConcept, []byte("---\ntype: Table\ntitle: Leaked\n---\n"+outsideConceptCanary+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Valid intra-bundle files
	sharedAsset := filepath.Join(bundleDir, "shared", "logo.txt")
	if err := os.WriteFile(sharedAsset, []byte("INTRA_ASSET_OK"), 0o644); err != nil {
		t.Fatal(err)
	}
	sharedConcept := filepath.Join(bundleDir, "shared", "real.md")
	if err := os.WriteFile(sharedConcept, []byte("---\ntype: Table\ntitle: Real Table\n---\nReal body\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Escaping symlinks
	if err := os.Symlink(outsideAsset, filepath.Join(bundleDir, "asset.txt")); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	if err := os.Symlink(outsideIndex, filepath.Join(bundleDir, "index.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideLog, filepath.Join(bundleDir, "log.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideConcept, filepath.Join(bundleDir, "leaked.md")); err != nil {
		t.Fatal(err)
	}

	// Valid intra-bundle symlinks
	if err := os.Symlink(filepath.Join("shared", "logo.txt"), filepath.Join(bundleDir, "linked_asset.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("shared", "real.md"), filepath.Join(bundleDir, "linked_concept.md")); err != nil {
		t.Fatal(err)
	}

	outDir := t.TempDir()
	if err := Generate(bundleDir, outDir); err != nil {
		t.Fatalf("Generate() failed: %v", err)
	}

	// Escaping static asset must NOT be copied
	if _, err := os.Stat(filepath.Join(outDir, "asset.txt")); !os.IsNotExist(err) {
		t.Errorf("expected escaping asset.txt not to be copied, stat err=%v", err)
	}

	// Escaping concept JSON must NOT be generated
	if _, err := os.Stat(filepath.Join(outDir, "concepts", "leaked.json")); !os.IsNotExist(err) {
		t.Errorf("expected escaping concepts/leaked.json not to exist, stat err=%v", err)
	}

	// viz.html must NOT contain any outside canary
	vizBytes, err := os.ReadFile(filepath.Join(outDir, "viz.html"))
	if err != nil {
		t.Fatalf("read viz.html: %v", err)
	}
	viz := string(vizBytes)
	for _, canary := range []string{outsideAssetCanary, outsideIndexCanary, outsideLogCanary, outsideConceptCanary} {
		if strings.Contains(viz, canary) {
			t.Errorf("viz.html leaked outside canary %q", canary)
		}
	}

	// Intra-bundle symlinked asset must be copied
	copiedAsset, err := os.ReadFile(filepath.Join(outDir, "linked_asset.txt"))
	if err != nil {
		t.Fatalf("expected intra-bundle linked_asset.txt to be copied: %v", err)
	}
	if string(copiedAsset) != "INTRA_ASSET_OK" {
		t.Errorf("linked_asset.txt = %q, want %q", string(copiedAsset), "INTRA_ASSET_OK")
	}

	// Intra-bundle symlinked concept must be generated
	linkedConceptBytes, err := os.ReadFile(filepath.Join(outDir, "concepts", "linked_concept.json"))
	if err != nil {
		t.Fatalf("expected intra-bundle concepts/linked_concept.json to exist: %v", err)
	}
	if !strings.Contains(string(linkedConceptBytes), "Real body") {
		t.Errorf("linked_concept.json missing expected body: %s", string(linkedConceptBytes))
	}
}

func TestGenerate_IntraBundleIndexAndLogSymlinks(t *testing.T) {
	baseDir := t.TempDir()
	bundleDir := filepath.Join(baseDir, "bundle")
	if err := os.MkdirAll(filepath.Join(bundleDir, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "docs", "real_index.md"), []byte("---\ntitle: Intra Bundle Title\nokf_version: \"0.3\"\n---\n# Intra Index Body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "docs", "real_log.md"), []byte("# Changelog\nINTRA_LOG_ENTRY\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("docs", "real_index.md"), filepath.Join(bundleDir, "index.md")); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	if err := os.Symlink(filepath.Join("docs", "real_log.md"), filepath.Join(bundleDir, "log.md")); err != nil {
		t.Fatal(err)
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
	for _, want := range []string{"Intra Bundle Title", "Intra Index Body", "INTRA_LOG_ENTRY"} {
		if !strings.Contains(viz, want) {
			t.Errorf("expected viz.html to contain %q", want)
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

func TestGenerate_CompactMetadataJSONLD(t *testing.T) {
	bundleDir := t.TempDir()
	for _, sub := range []string{"playbooks", "tables", "endpoints"} {
		if err := os.MkdirAll(filepath.Join(bundleDir, sub), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", sub, err)
		}
	}

	if err := os.WriteFile(filepath.Join(bundleDir, "index.md"), []byte("# Compact JSON-LD Test Bundle\n"), 0o644); err != nil {
		t.Fatalf("write index.md: %v", err)
	}

	// Place sentinel well past the 300-rune excerpt limit so it is excluded from ConceptIndexEntry.Excerpt.
	const bodySentinel = "UNIQUE_TECH_ARTICLE_BODY_SENTINEL_DO_NOT_EMBED_IN_VIZ_HTML"
	longPrefix := strings.Repeat("Operational runbook context sentence for testing compact metadata JSON-LD. ", 10)
	playbookMD := "---\ntype: Playbook\ntitle: Incident Response Runbook\ndescription: Steps to handle production incidents\ntags:\n  - ops\n  - incident\n---\n\n# Incident Response Runbook\n\n" + longPrefix + "\n\n" + bodySentinel + "\n"
	if err := os.WriteFile(filepath.Join(bundleDir, "playbooks", "incident.md"), []byte(playbookMD), 0o644); err != nil {
		t.Fatalf("write playbook: %v", err)
	}

	tableMD := `---
type: PostgreSQL Table
title: Orders Table
description: Customer order records
resource: public.orders
tags:
  - db
---

# Orders Table

| Column | Type | Nullable | Default | Description |
| --- | --- | --- | --- | --- |
| id | bigint | NO | | Order identifier |
| total_cents | integer | NO | 0 | Order total in cents |
`
	if err := os.WriteFile(filepath.Join(bundleDir, "tables", "orders.md"), []byte(tableMD), 0o644); err != nil {
		t.Fatalf("write table: %v", err)
	}

	endpointMD := `---
type: API Endpoint
title: GET /orders
description: Lists customer orders
resource: /orders
tags:
  - api
---

# GET /orders
`
	if err := os.WriteFile(filepath.Join(bundleDir, "endpoints", "list_orders.md"), []byte(endpointMD), 0o644); err != nil {
		t.Fatalf("write endpoint: %v", err)
	}

	outDir := t.TempDir()
	if err := Generate(bundleDir, outDir); err != nil {
		t.Fatalf("Generate() failed: %v", err)
	}

	// 1. Sentinel must exist in concepts/playbooks/incident.json.
	conceptBytes, err := os.ReadFile(filepath.Join(outDir, "concepts", "playbooks", "incident.json"))
	if err != nil {
		t.Fatalf("read concepts/playbooks/incident.json: %v", err)
	}
	if !strings.Contains(string(conceptBytes), bodySentinel) {
		t.Fatalf("expected concepts/playbooks/incident.json to contain sentinel %q", bodySentinel)
	}

	// 2. Sentinel must NOT exist in viz.html.
	vizBytes, err := os.ReadFile(filepath.Join(outDir, "viz.html"))
	if err != nil {
		t.Fatalf("read viz.html: %v", err)
	}
	viz := string(vizBytes)
	if strings.Contains(viz, bodySentinel) {
		t.Errorf("expected viz.html NOT to contain TechArticle body sentinel %q", bodySentinel)
	}

	// 3. Extract and validate the embedded <script type="application/ld+json"> block.
	const startTag = `<script type="application/ld+json">`
	_, afterStart, ok := strings.Cut(viz, startTag)
	if !ok {
		t.Fatalf("viz.html missing %s tag", startTag)
	}
	rawJSONLD, _, ok := strings.Cut(afterStart, `</script>`)
	if !ok {
		t.Fatalf("viz.html missing closing </script> for JSON-LD")
	}
	jsonLDStr := strings.TrimSpace(rawJSONLD)

	if strings.Contains(jsonLDStr, "\n") {
		t.Errorf("expected embedded JSON-LD to be compact (single line), got:\n%s", jsonLDStr)
	}
	if strings.Contains(jsonLDStr, `"articleBody"`) {
		t.Errorf("expected embedded JSON-LD to omit articleBody, got: %s", jsonLDStr)
	}

	var parsed struct {
		Context string           `json:"@context"`
		Graph   []map[string]any `json:"@graph"`
	}
	if err := json.Unmarshal([]byte(jsonLDStr), &parsed); err != nil {
		t.Fatalf("embedded JSON-LD is not valid JSON: %v\npayload: %s", err, jsonLDStr)
	}
	if parsed.Context != "https://schema.org" {
		t.Errorf("expected @context 'https://schema.org', got %q", parsed.Context)
	}
	if len(parsed.Graph) != 3 {
		t.Fatalf("expected 3 items in @graph, got %d", len(parsed.Graph))
	}

	var foundDataset, foundWebAPI, foundTechArticle bool
	for _, node := range parsed.Graph {
		switch node["@type"] {
		case "Dataset":
			foundDataset = true
			vars, ok := node["variableMeasured"].([]any)
			if !ok || len(vars) != 2 {
				t.Errorf("expected Dataset variableMeasured to retain 2 columns, got %v", node["variableMeasured"])
			}
		case "WebAPI":
			foundWebAPI = true
			if node["documentation"] != "/orders" {
				t.Errorf("expected WebAPI documentation '/orders', got %v", node["documentation"])
			}
		case "TechArticle":
			foundTechArticle = true
			if node["name"] != "Incident Response Runbook" {
				t.Errorf("expected TechArticle name 'Incident Response Runbook', got %v", node["name"])
			}
			if _, hasBody := node["articleBody"]; hasBody {
				t.Errorf("expected TechArticle in viz.html JSON-LD to omit articleBody")
			}
		}
	}
	if !foundDataset || !foundWebAPI || !foundTechArticle {
		t.Errorf("missing expected JSON-LD types: dataset=%v webapi=%v techArticle=%v", foundDataset, foundWebAPI, foundTechArticle)
	}
}
