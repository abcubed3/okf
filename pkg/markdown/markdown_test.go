package markdown

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

func TestParseReaderWithLimit_EdgeCases(t *testing.T) {
	longTitle := strings.Repeat("x", 8*1024)
	longBodyLine := strings.Repeat("b", 70*1024)

	tests := []struct {
		name      string
		input     string
		wantHasFM bool
		wantType  string
		wantTitle string
		wantBody  string
	}{
		{
			name:      "lines over 4 KiB and 64 KiB",
			input:     "---\ntype: Metric\ntitle: " + longTitle + "\n---\n" + longBodyLine + "\nsecond line",
			wantHasFM: true,
			wantType:  "Metric",
			wantTitle: longTitle,
			wantBody:  longBodyLine + "\nsecond line",
		},
		{
			name:      "CRLF line endings with trailing spaces on fences",
			input:     "---  \t\r\ntype: Table\r\ntitle: Orders\r\n--- \r\n# Orders\r\nLine two\r\n",
			wantHasFM: true,
			wantType:  "Table",
			wantTitle: "Orders",
			wantBody:  "# Orders\nLine two",
		},
		{
			name:      "BOM prefix without frontmatter",
			input:     "\uFEFF# Plain Heading\nBody content",
			wantHasFM: false,
			wantBody:  "# Plain Heading\nBody content",
		},
		{
			name:      "leading blank lines inside frontmatter and body",
			input:     "---\n\n\ntype: Metric\ntitle: ARR\n---\n\n\n# ARR\nLine 2",
			wantHasFM: true,
			wantType:  "Metric",
			wantTitle: "ARR",
			wantBody:  "# ARR\nLine 2",
		},
		{
			name:      "whitespace-only frontmatter",
			input:     "---\n   \n\t\n---\nBody only",
			wantHasFM: true,
			wantBody:  "Body only",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := ParseReaderWithLimit[sampleFrontmatter](strings.NewReader(tt.input), "edge.md", DefaultMaxFileSize)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if doc.HasFrontmatter != tt.wantHasFM {
				t.Errorf("HasFrontmatter = %v, want %v", doc.HasFrontmatter, tt.wantHasFM)
			}
			if doc.Frontmatter.Type != tt.wantType {
				t.Errorf("Frontmatter.Type = %q, want %q", doc.Frontmatter.Type, tt.wantType)
			}
			if doc.Frontmatter.Title != tt.wantTitle {
				t.Errorf("Frontmatter.Title length = %d, want %d", len(doc.Frontmatter.Title), len(tt.wantTitle))
			}
			if doc.Body != tt.wantBody {
				t.Errorf("Body length = %d, want %d", len(doc.Body), len(tt.wantBody))
			}
		})
	}
}

func TestParseReaderWithLimit_ExactAndExceededLimits(t *testing.T) {
	input := "---\ntype: Metric\n---\n" + strings.Repeat("a", 5000)

	// Exact size limit succeeds even when a line exceeds the 4 KiB initial pooled buffer.
	doc, err := ParseReaderWithLimit[sampleFrontmatter](strings.NewReader(input), "exact.md", int64(len(input)))
	if err != nil {
		t.Fatalf("expected exact limit (%d bytes) to succeed, got error: %v", len(input), err)
	}
	if doc.Frontmatter.Type != "Metric" || len(doc.Body) != 5000 {
		t.Fatalf("unexpected doc at exact limit: type=%q bodyLen=%d", doc.Frontmatter.Type, len(doc.Body))
	}

	// One byte below input length fails.
	_, err = ParseReaderWithLimit[sampleFrontmatter](strings.NewReader(input), "over.md", int64(len(input)-1))
	if err == nil || !strings.Contains(err.Error(), "exceeds the limit") {
		t.Fatalf("expected size limit error for limit=%d, got %v", len(input)-1, err)
	}
}

func TestParseReaderWithLimit_Concurrent(t *testing.T) {
	const workers = 16
	const iterations = 50

	var wg sync.WaitGroup
	errCh := make(chan error, workers)

	for w := range workers {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for i := range iterations {
				title := fmt.Sprintf("Doc-%d-%d", workerID, i)
				bodyLine := fmt.Sprintf("body-%d-%d", workerID, i)
				if (workerID+i)%5 == 0 {
					// Mix in lines larger than the 4 KiB initial pooled buffer.
					bodyLine = strings.Repeat(fmt.Sprintf("%d", workerID%10), 6*1024)
				}
				input := fmt.Sprintf("---\ntype: Metric\ntitle: %s\n---\n%s\n", title, bodyLine)
				doc, err := ParseReaderWithLimit[sampleFrontmatter](strings.NewReader(input), title+".md", DefaultMaxFileSize)
				if err != nil {
					errCh <- fmt.Errorf("worker %d iter %d: unexpected error: %w", workerID, i, err)
					return
				}
				if doc.Frontmatter.Title != title {
					errCh <- fmt.Errorf("worker %d iter %d: title = %q, want %q", workerID, i, doc.Frontmatter.Title, title)
					return
				}
				if doc.Body != bodyLine {
					errCh <- fmt.Errorf("worker %d iter %d: body mismatch (got len %d, want len %d)", workerID, i, len(doc.Body), len(bodyLine))
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
}

func TestParseReaderWithLimit_PooledAllocations(t *testing.T) {
	input := "---\ntype: Metric\ntitle: MRR\ntags:\n  - finance\n---\n# MRR\nBody text.\n"

	// Warm up the scanner buffer pool.
	for range 4 {
		if _, err := ParseReaderWithLimit[sampleFrontmatter](strings.NewReader(input), "doc.md", DefaultMaxFileSize); err != nil {
			t.Fatalf("warmup parse failed: %v", err)
		}
	}

	res := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ParseReaderWithLimit[sampleFrontmatter](strings.NewReader(input), "doc.md", DefaultMaxFileSize); err != nil {
				b.Fatal(err)
			}
		}
	})

	const maxBytesPerOp = 32 * 1024
	if got := res.AllocedBytesPerOp(); got >= maxBytesPerOp {
		t.Fatalf("ParseReaderWithLimit allocated %d B/op, want < %d B/op (scanner buffer should be pooled)", got, maxBytesPerOp)
	}
}

func TestParseReader_BodyStartLine(t *testing.T) {
	tests := []struct {
		name              string
		input             string
		wantBodyStartLine int
		wantErr           bool
	}{
		{
			name:              "frontmatter directly followed by body",
			input:             "---\ntype: Metric\n---\n# Title\nLine 5\n",
			wantBodyStartLine: 4,
		},
		{
			name:              "frontmatter followed by blank line then body",
			input:             "---\ntype: Metric\ntitle: MRR\n---\n\n# MRR\nBody line\n",
			wantBodyStartLine: 6,
		},
		{
			name:              "bom prefixed frontmatter with blank line",
			input:             "\uFEFF---\ntype: Table\n---\n\n\nBody",
			wantBodyStartLine: 6,
		},
		{
			name:              "no frontmatter",
			input:             "# Plain\nSecond line\n",
			wantBodyStartLine: 1,
		},
		{
			name:              "no frontmatter with leading blank lines",
			input:             "\n\n# Plain\n",
			wantBodyStartLine: 3,
		},
		{
			name:              "empty body after frontmatter",
			input:             "---\ntype: Metric\n---\n",
			wantBodyStartLine: 0,
		},
		{
			name:              "invalid yaml still tracks body start line",
			input:             "---\ntype: Metric\ntitle: : bad\n---\n\nBody\n",
			wantBodyStartLine: 6,
			wantErr:           true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, err := ParseString[sampleFrontmatter](tt.input, "doc.md")
			if tt.wantErr && err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if doc.BodyStartLine != tt.wantBodyStartLine {
				t.Errorf("BodyStartLine = %d, want %d", doc.BodyStartLine, tt.wantBodyStartLine)
			}
		})
	}
}
