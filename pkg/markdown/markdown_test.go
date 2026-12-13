package markdown

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v4"
)

type sampleFrontmatter struct {
	Type  string   `yaml:"type,omitempty"`
	Title string   `yaml:"title,omitempty"`
	Tags  []string `yaml:"tags,omitempty"`
}

func TestParseReader_ValidAndPlain(t *testing.T) {
	tests := []struct {
		name      string
		input     string
		wantHasFM bool
		wantType  string
		wantTitle string
		wantBody  string
		wantErr   string
	}{
		{
			name:      "valid frontmatter and body",
			input:     "---\ntype: Metric\ntitle: MRR\ntags:\n  - finance\n---\n# MRR\nBody text.",
			wantHasFM: true,
			wantType:  "Metric",
			wantTitle: "MRR",
			wantBody:  "# MRR\nBody text.",
		},
		{
			name:      "bom prefixed frontmatter",
			input:     "\uFEFF---\ntype: Table\ntitle: Users\n---\n\nUsers body",
			wantHasFM: true,
			wantType:  "Table",
			wantTitle: "Users",
			wantBody:  "Users body",
		},
		{
			name:      "no frontmatter",
			input:     "# Plain Markdown\nHello world.",
			wantHasFM: false,
			wantBody:  "# Plain Markdown\nHello world.",
		},
		{
			name:      "empty frontmatter block",
			input:     "---\n---\n# Heading",
			wantHasFM: true,
			wantBody:  "# Heading",
		},
		{
			name:      "unclosed frontmatter fence",
			input:     "---\ntype: Metric\ntitle: Broken\n",
			wantHasFM: true,
			wantErr:   "unclosed frontmatter",
		},
		{
			name:      "invalid yaml returns partial doc",
			input:     "---\ntype: Metric\ntitle: : invalid:yaml\n---\nBody line",
			wantHasFM: true,
			wantBody:  "Body line",
			wantErr:   "failed to parse frontmatter YAML",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := ParseString[sampleFrontmatter](tt.input, "doc.md")
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("expected error containing %q, got %v", tt.wantErr, err)
				}
				if doc == nil {
					t.Fatal("expected partial document on error, got nil")
				}
				if doc.ParseError == "" {
					t.Error("expected doc.ParseError to be populated")
				}
			} else if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if doc.HasFrontmatter != tt.wantHasFM {
				t.Errorf("HasFrontmatter = %v, want %v", doc.HasFrontmatter, tt.wantHasFM)
			}
			if doc.Frontmatter.Type != tt.wantType {
				t.Errorf("Frontmatter.Type = %q, want %q", doc.Frontmatter.Type, tt.wantType)
			}
			if doc.Frontmatter.Title != tt.wantTitle {
				t.Errorf("Frontmatter.Title = %q, want %q", doc.Frontmatter.Title, tt.wantTitle)
			}
			if doc.Body != tt.wantBody {
				t.Errorf("Body = %q, want %q", doc.Body, tt.wantBody)
			}
		})
	}
}

func TestParseReaderWithLimit(t *testing.T) {
	input := "---\ntype: Table\n---\n" + strings.Repeat("a", 200)
	doc, err := ParseReaderWithLimit[sampleFrontmatter](strings.NewReader(input), "big.md", 100)
	if err == nil || !strings.Contains(err.Error(), "exceeds the limit") {
		t.Fatalf("expected size limit error, got doc=%+v err=%v", doc, err)
	}

	hugeDoc, err := ParseReaderWithLimit[sampleFrontmatter](strings.NewReader("---\ntype: Metric\n---\nBody"), "huge.md", math.MaxInt64)
	if err != nil {
		t.Fatalf("ParseReaderWithLimit(math.MaxInt64) unexpected error: %v", err)
	}
	if hugeDoc.Frontmatter.Type != "Metric" || hugeDoc.Body != "Body" {
		t.Fatalf("unexpected doc from huge maxFileSize: %+v", hugeDoc)
	}
}

func TestParseFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.md")
	content := "---\ntype: Skill\ntitle: Demo\n---\n\n# Demo\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	doc, err := ParseFile[sampleFrontmatter](path, "sample.md")
	if err != nil {
		t.Fatalf("ParseFile failed: %v", err)
	}
	if !doc.HasFrontmatter || doc.Frontmatter.Type != "Skill" || doc.Frontmatter.Title != "Demo" {
		t.Fatalf("unexpected parsed doc: %+v", doc)
	}
}

func TestRenderRoundTrip(t *testing.T) {
	fm := sampleFrontmatter{
		Type:  "Metric",
		Title: "Monthly Recurring Revenue",
		Tags:  []string{"finance", "revenue"},
	}

	rendered, err := Render(fm, "# MRR\nDetails here.", yaml.WithLineWidth(-1))
	if err != nil {
		t.Fatalf("Render failed: %v", err)
	}
	if !strings.HasPrefix(rendered, "---\n") || !strings.HasSuffix(rendered, "\n") {
		t.Fatalf("unexpected rendered format:\n%s", rendered)
	}

	doc, err := ParseString[sampleFrontmatter](rendered, "mrr.md")
	if err != nil {
		t.Fatalf("ParseString failed: %v", err)
	}
	if !doc.HasFrontmatter || doc.Frontmatter.Type != fm.Type || doc.Frontmatter.Title != fm.Title {
		t.Fatalf("round-trip frontmatter mismatch: got %+v, want %+v", doc.Frontmatter, fm)
	}
	if len(doc.Frontmatter.Tags) != 2 || doc.Frontmatter.Tags[0] != "finance" {
		t.Fatalf("round-trip tags mismatch: %+v", doc.Frontmatter.Tags)
	}
	if strings.TrimSpace(doc.Body) != "# MRR\nDetails here." {
		t.Fatalf("round-trip body mismatch: %q", doc.Body)
	}
}

func TestRenderHelpers(t *testing.T) {
	if got := RenderEmptyFrontmatter("# Title"); got != "---\n---\n\n# Title\n" {
		t.Errorf("RenderEmptyFrontmatter = %q", got)
	}
	if got := RenderBodyOnly(""); got != "" {
		t.Errorf("RenderBodyOnly empty = %q", got)
	}
	if got := RenderBodyOnly("\n# Title"); got != "# Title\n" {
		t.Errorf("RenderBodyOnly = %q", got)
	}
}
