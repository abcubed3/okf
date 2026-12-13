package assembly

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
)

func TestDefaultOptionsMaxHops(t *testing.T) {
	if got := DefaultOptions().MaxHops; got != 8 {
		t.Errorf("DefaultOptions().MaxHops = %d, want 8", got)
	}
}

func TestBuildGraphAndAssemble(t *testing.T) {
	// Create a mock bundle
	b := bundle.NewBundle("/mock/path")

	// Create three concepts: A, B, and C.
	// A references B: [Concept B](../concepts/b.md)
	// B references C: [Concept C](c.md)
	b.Concepts["concepts/a"] = &bundle.Concept{
		ID:   "concepts/a",
		Path: "concepts/a.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "ConceptType",
			Title: "Concept A",
			Desc:  "First concept",
		},
		Body: "This is A, referencing [Concept B](../concepts/b.md).",
	}

	b.Concepts["concepts/b"] = &bundle.Concept{
		ID:   "concepts/b",
		Path: "concepts/b.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "ConceptType",
			Title: "Concept B",
			Desc:  "Second concept",
		},
		Body: "This is B, referencing [Concept C](c.md).",
	}

	b.Concepts["concepts/c"] = &bundle.Concept{
		ID:   "concepts/c",
		Path: "concepts/c.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "ConceptType",
			Title: "Concept C",
			Desc:  "Third concept",
		},
		Body: "This is C, referencing nothing.",
	}

	b.Concepts["concepts/d"] = &bundle.Concept{
		ID:   "concepts/d",
		Path: "concepts/d.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "ConceptType",
			Title: "Concept D",
			Desc:  "Fourth concept",
		},
		Body: "This is D, referencing absolute [Concept C](/concepts/c.md).",
	}

	g := BuildGraph(b)

	// Check graph edges
	nodeA := g.Nodes["concepts/a"]
	if len(nodeA.OutLinks) != 1 || nodeA.OutLinks[0] != "concepts/b" {
		t.Errorf("expected A to link to B, got %v", nodeA.OutLinks)
	}

	nodeB := g.Nodes["concepts/b"]
	if len(nodeB.OutLinks) != 1 || nodeB.OutLinks[0] != "concepts/c" {
		t.Errorf("expected B to link to C, got %v", nodeB.OutLinks)
	}
	if len(nodeB.InLinks) != 1 || nodeB.InLinks[0] != "concepts/a" {
		t.Errorf("expected B to have inlink from A, got %v", nodeB.InLinks)
	}

	nodeD := g.Nodes["concepts/d"]
	if len(nodeD.OutLinks) != 1 || nodeD.OutLinks[0] != "concepts/c" {
		t.Errorf("expected D to link to C, got %v", nodeD.OutLinks)
	}

	// Test assembly with depth 0
	opts := AssemblyOptions{
		MaxDepth:      0,
		MaxCharacters: 0,
		MaxTokens:     0,
		Direction:     DirectionOutbound,
		Format:        "xml",
	}
	res, err := AssembleContext(g, "concepts/a", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ctxStr := res.Context
	if !strings.Contains(ctxStr, `id="concepts/a"`) || strings.Contains(ctxStr, `id="concepts/b"`) {
		t.Errorf("expected depth 0 to only contain concept A, got:\n%s", ctxStr)
	}

	// Test assembly with depth 1
	opts.MaxDepth = 1
	res, err = AssembleContext(g, "concepts/a", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ctxStr = res.Context
	if !strings.Contains(ctxStr, `id="concepts/a"`) || !strings.Contains(ctxStr, `id="concepts/b"`) || strings.Contains(ctxStr, `id="concepts/c"`) {
		t.Errorf("expected depth 1 to contain concept A and B, but not C. Got:\n%s", ctxStr)
	}

	// Test assembly with depth 2
	opts.MaxDepth = 2
	res, err = AssembleContext(g, "concepts/a", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ctxStr = res.Context
	if !strings.Contains(ctxStr, `id="concepts/a"`) || !strings.Contains(ctxStr, `id="concepts/b"`) || !strings.Contains(ctxStr, `id="concepts/c"`) {
		t.Errorf("expected depth 2 to contain concept A, B, and C. Got:\n%s", ctxStr)
	}

	// Test budget constraints (MaxCharacters)
	opts.MaxDepth = 2
	opts.MaxCharacters = 500 // Too small for all three, A is around ~350 chars
	res, err = AssembleContext(g, "concepts/a", opts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	ctxStr = res.Context
	if !strings.Contains(ctxStr, `id="concepts/a"`) || strings.Contains(ctxStr, `id="concepts/b"`) || strings.Contains(ctxStr, `id="concepts/c"`) {
		t.Errorf("expected budget pruning to limit to concept A, got:\n%s", ctxStr)
	}
}

func BenchmarkAssembleContext(b *testing.B) {
	// Create a large mock bundle
	bundleObj := bundle.NewBundle("/mock/path")
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("concepts/node-%d", i)
		bundleObj.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: fmt.Sprintf("concepts/node-%d.md", i),
			Frontmatter: bundle.Frontmatter{
				Type:  "ConceptType",
				Title: fmt.Sprintf("Node %d", i),
				Desc:  fmt.Sprintf("Node description %d", i),
			},
			Body: fmt.Sprintf("Link to [node-%d](../concepts/node-%d.md) and [node-%d](../concepts/node-%d.md)", (i*2)%200, (i*2)%200, (i*3)%200, (i*3)%200),
		}
	}

	g := BuildGraph(bundleObj)
	opts := AssemblyOptions{
		MaxDepth:      3,
		MaxCharacters: 16000,
		MaxTokens:     4000,
		Direction:     DirectionBidirectional,
		Format:        "xml",
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := AssembleContext(g, "concepts/node-0", opts)
		if err != nil {
			b.Fatalf("benchmark failed: %v", err)
		}
	}
}

type failingYAMLMarshaler struct{}

func (failingYAMLMarshaler) MarshalYAML() (any, error) {
	return nil, errors.New("synthetic marshal failure")
}

func TestAssembleContextFormattingExactBytes(t *testing.T) {
	b := bundle.NewBundle("/mock/path")
	b.Concepts["concepts/full"] = &bundle.Concept{
		ID:   "concepts/full",
		Path: "concepts/full.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "guide",
			Title: "Full Concept",
			Desc:  "Detailed description",
			Tags:  []string{"alpha", "beta"},
		},
		Body: "Line one.\nLine two.",
	}
	b.Concepts["concepts/minimal"] = &bundle.Concept{
		ID:          "concepts/minimal",
		Path:        "concepts/minimal.md",
		Frontmatter: bundle.Frontmatter{},
		Body:        "Just body.",
	}

	g := BuildGraph(b)

	// Verify BuildGraph does not eagerly populate caches.
	if g.Nodes["concepts/full"].yamlFrontmatter != "" ||
		g.Nodes["concepts/full"].xmlCached != "" ||
		g.Nodes["concepts/full"].mdCached != "" {
		t.Fatalf("expected BuildGraph to leave lazy caches empty")
	}

	// Exact XML output for full concept
	xmlOpts := AssemblyOptions{MaxDepth: 0, Direction: DirectionOutbound, Format: "xml"}
	xmlRes, err := AssembleContext(g, "concepts/full", xmlOpts)
	if err != nil {
		t.Fatalf("AssembleContext XML failed: %v", err)
	}
	wantXML := "<context>\n" +
		"<concept id=\"concepts/full\">\n" +
		"  <type>guide</type>\n" +
		"  <title>Full Concept</title>\n" +
		"  <description>Detailed description</description>\n" +
		"  <metadata>\n" +
		"    type: guide\n" +
		"    title: Full Concept\n" +
		"    description: Detailed description\n" +
		"    tags:\n" +
		"        - alpha\n" +
		"        - beta\n" +
		"  </metadata>\n" +
		"  <body>\n" +
		"Line one.&#xA;Line two.\n" +
		"  </body>\n" +
		"</concept>\n" +
		"</context>\n"
	if xmlRes.Context != wantXML {
		t.Errorf("XML output mismatch:\ngot:\n%q\nwant:\n%q", xmlRes.Context, wantXML)
	}

	// Repeated call returns byte-for-byte identical output and stats
	xmlRes2, err := AssembleContext(g, "concepts/full", xmlOpts)
	if err != nil {
		t.Fatalf("second AssembleContext XML failed: %v", err)
	}
	if xmlRes2.Context != xmlRes.Context || xmlRes2.TotalCharacters != xmlRes.TotalCharacters || xmlRes2.TotalTokens != xmlRes.TotalTokens {
		t.Errorf("repeated XML call diverged: got %+v, want %+v", xmlRes2, xmlRes)
	}

	// Exact Markdown output for full concept (case-insensitive format)
	mdOpts := AssemblyOptions{MaxDepth: 0, Direction: DirectionOutbound, Format: "Markdown"}
	mdRes, err := AssembleContext(g, "concepts/full", mdOpts)
	if err != nil {
		t.Fatalf("AssembleContext Markdown failed: %v", err)
	}
	wantMD := "# Concept: concepts/full\n" +
		"- **Type:** guide\n" +
		"- **Title:** Full Concept\n" +
		"- **Description:** Detailed description\n" +
		"\n## Metadata\n```yaml\n" +
		"type: guide\n" +
		"title: Full Concept\n" +
		"description: Detailed description\n" +
		"tags:\n" +
		"    - alpha\n" +
		"    - beta\n" +
		"```\n\n## Body\n" +
		"Line one.\nLine two.\n\n---\n"
	if mdRes.Context != wantMD {
		t.Errorf("Markdown output mismatch:\ngot:\n%q\nwant:\n%q", mdRes.Context, wantMD)
	}

	// Minimal concept with empty optional fields
	minXML, err := AssembleContext(g, "concepts/minimal", xmlOpts)
	if err != nil {
		t.Fatalf("AssembleContext minimal XML failed: %v", err)
	}
	wantMinXML := "<context>\n" +
		"<concept id=\"concepts/minimal\">\n" +
		"  <metadata>\n" +
		"    {}\n" +
		"  </metadata>\n" +
		"  <body>\n" +
		"Just body.\n" +
		"  </body>\n" +
		"</concept>\n" +
		"</context>\n"
	if minXML.Context != wantMinXML {
		t.Errorf("minimal XML mismatch:\ngot:\n%q\nwant:\n%q", minXML.Context, wantMinXML)
	}

	minMD, err := AssembleContext(g, "concepts/minimal", mdOpts)
	if err != nil {
		t.Fatalf("AssembleContext minimal Markdown failed: %v", err)
	}
	wantMinMD := "# Concept: concepts/minimal\n" +
		"\n## Metadata\n```yaml\n" +
		"{}\n" +
		"```\n\n## Body\n" +
		"Just body.\n\n---\n"
	if minMD.Context != wantMinMD {
		t.Errorf("minimal Markdown mismatch:\ngot:\n%q\nwant:\n%q", minMD.Context, wantMinMD)
	}
}

func TestAssembleContextXMLSpecialCharactersAndManualNode(t *testing.T) {
	// Manually constructed ConceptGraph & ConceptNode (zero-value sync.Once)
	id := `concepts/a"b\c<d>&e`
	g := &ConceptGraph{
		Nodes: map[string]*ConceptNode{
			id: {
				Concept: &bundle.Concept{
					ID: id,
					Frontmatter: bundle.Frontmatter{
						Type:  `type<&>"'`,
						Title: `A & B < C > D "E" 'F'`,
						Desc:  `desc with <tags> & "quotes"`,
					},
					Body: "Body <script>alert('x' & \"y\")</script>\t\r\nNext",
				},
			},
		},
	}

	res, err := AssembleContext(g, id, AssemblyOptions{Format: "xml"})
	if err != nil {
		t.Fatalf("AssembleContext failed: %v", err)
	}

	wantHeader := fmt.Sprintf("<concept id=%q>\n", id)
	if !strings.Contains(res.Context, wantHeader) {
		t.Errorf("expected header %q in output:\n%s", wantHeader, res.Context)
	}
	if !strings.Contains(res.Context, "  <type>type&lt;&amp;&gt;&#34;&#39;</type>\n") {
		t.Errorf("type not escaped properly:\n%s", res.Context)
	}
	if !strings.Contains(res.Context, "  <title>A &amp; B &lt; C &gt; D &#34;E&#34; &#39;F&#39;</title>\n") {
		t.Errorf("title not escaped properly:\n%s", res.Context)
	}
	if !strings.Contains(res.Context, "  <description>desc with &lt;tags&gt; &amp; &#34;quotes&#34;</description>\n") {
		t.Errorf("description not escaped properly:\n%s", res.Context)
	}
	if !strings.Contains(res.Context, "Body &lt;script&gt;alert(&#39;x&#39; &amp; &#34;y&#34;)&lt;/script&gt;&#x9;&#xD;&#xA;Next\n") {
		t.Errorf("body not escaped properly:\n%s", res.Context)
	}
}

func TestAssembleContextFrontmatterErrorFallback(t *testing.T) {
	g := &ConceptGraph{
		Nodes: map[string]*ConceptNode{
			"concepts/bad": {
				Concept: &bundle.Concept{
					ID: "concepts/bad",
					Frontmatter: bundle.Frontmatter{
						Title: "Bad Metadata",
						Extra: map[string]any{
							"broken": failingYAMLMarshaler{},
						},
					},
					Body: "Still renders body.",
				},
			},
		},
	}

	xmlRes, err := AssembleContext(g, "concepts/bad", AssemblyOptions{Format: "xml"})
	if err != nil {
		t.Fatalf("AssembleContext XML failed: %v", err)
	}
	if !strings.Contains(xmlRes.Context, "    error marshaling metadata: yaml: synthetic marshal failure\n") {
		t.Errorf("expected YAML error fallback in XML output, got:\n%s", xmlRes.Context)
	}

	mdRes, err := AssembleContext(g, "concepts/bad", AssemblyOptions{Format: "markdown"})
	if err != nil {
		t.Fatalf("AssembleContext Markdown failed: %v", err)
	}
	if !strings.Contains(mdRes.Context, "```yaml\nerror marshaling metadata: yaml: synthetic marshal failure```") {
		t.Errorf("expected YAML error fallback in Markdown output, got:\n%s", mdRes.Context)
	}
}

func TestAssembleContextConcurrentAccess(t *testing.T) {
	b := bundle.NewBundle("/mock/path")
	for i := 0; i < 30; i++ {
		id := fmt.Sprintf("concepts/n-%d", i)
		next := (i + 1) % 30
		b.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: fmt.Sprintf("concepts/n-%d.md", i),
			Frontmatter: bundle.Frontmatter{
				Type:  "Concept",
				Title: fmt.Sprintf("Title %d", i),
				Desc:  fmt.Sprintf("Desc %d", i),
			},
			Body: fmt.Sprintf("See [next](n-%d.md)", next),
		}
	}
	g := BuildGraph(b)

	xmlOpts := AssemblyOptions{MaxDepth: 3, Direction: DirectionBidirectional, Format: "xml"}
	mdOpts := AssemblyOptions{MaxDepth: 3, Direction: DirectionBidirectional, Format: "markdown"}

	const goroutines = 16
	xmlResults := make([]string, goroutines)
	mdResults := make([]string, goroutines)
	errs := make(chan error, goroutines*2)

	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			res, err := AssembleContext(g, "concepts/n-0", xmlOpts)
			if err != nil {
				errs <- err
				return
			}
			xmlResults[idx] = res.Context
		}(i)
		go func(idx int) {
			defer wg.Done()
			res, err := AssembleContext(g, "concepts/n-0", mdOpts)
			if err != nil {
				errs <- err
				return
			}
			mdResults[idx] = res.Context
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent AssembleContext error: %v", err)
	}
	for i := 1; i < goroutines; i++ {
		if xmlResults[i] != xmlResults[0] {
			t.Fatalf("XML result diverged across goroutines")
		}
		if mdResults[i] != mdResults[0] {
			t.Fatalf("Markdown result diverged across goroutines")
		}
	}
}

func TestAssembleContextWarmGraphAllocs(t *testing.T) {
	bundleObj := bundle.NewBundle("/mock/path")
	for i := 0; i < 200; i++ {
		id := fmt.Sprintf("concepts/node-%d", i)
		bundleObj.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: fmt.Sprintf("concepts/node-%d.md", i),
			Frontmatter: bundle.Frontmatter{
				Type:  "ConceptType",
				Title: fmt.Sprintf("Node %d", i),
				Desc:  fmt.Sprintf("Node description %d", i),
			},
			Body: fmt.Sprintf("Link to [node-%d](../concepts/node-%d.md) and [node-%d](../concepts/node-%d.md)", (i*2)%200, (i*2)%200, (i*3)%200, (i*3)%200),
		}
	}
	g := BuildGraph(bundleObj)

	for _, format := range []string{"xml", "markdown"} {
		opts := AssemblyOptions{
			MaxDepth:      3,
			MaxCharacters: 16000,
			MaxTokens:     4000,
			Direction:     DirectionBidirectional,
			Format:        format,
		}
		// Warm up the cache once.
		if _, err := AssembleContext(g, "concepts/node-0", opts); err != nil {
			t.Fatalf("warmup %s failed: %v", format, err)
		}

		allocs := testing.AllocsPerRun(50, func() {
			if _, err := AssembleContext(g, "concepts/node-0", opts); err != nil {
				t.Fatalf("warm AssembleContext %s failed: %v", format, err)
			}
		})
		// Before caching, each call performed ~871 allocs due to repeated YAML marshaling and XML escaping.
		const maxWarmAllocs = 100
		if allocs > maxWarmAllocs {
			t.Errorf("warm graph %s AssembleContext allocated %.1f allocs/run, want <= %d", format, allocs, maxWarmAllocs)
		}
	}
}
