package assembly

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/tiktoken-go/tokenizer"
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
	for i := range 200 {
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
	for i := range 30 {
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
	for i := range goroutines {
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
	for i := range 200 {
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

func BenchmarkAssembleContextHeuristic(b *testing.B) {
	bundleObj := bundle.NewBundle("/mock/path")
	for i := range 200 {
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
		TokenEncoding: EncodingHeuristic,
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, err := AssembleContext(g, "concepts/node-0", opts)
		if err != nil {
			b.Fatalf("benchmark failed: %v", err)
		}
	}
}

func TestTokenCounter_ExactBPECounts(t *testing.T) {
	samples := []struct {
		name string
		text string
	}{
		{name: "ascii", text: "Hello, world! Open Knowledge Format context assembly."},
		{name: "yaml", text: "type: Metric\ntitle: Monthly Recurring Revenue\ntags:\n  - finance\n  - kpi\n"},
		{name: "markdown", text: "# Concept: metrics/mrr\n- **Type:** Metric\n\nSee [Users](../tables/users.md).\n"},
		{name: "xml", text: "<context>\n<concept id=\"tables/users\">\n  <title>Users</title>\n</concept>\n</context>\n"},
		{name: "multibyte_utf8", text: "日本語のテスト 🚀 café résumé naïve — Ω≈ç√∫˜µ≤≥÷"},
	}

	encodings := []struct {
		name   string
		tokEnc tokenizer.Encoding
	}{
		{name: EncodingO200kBase, tokEnc: tokenizer.O200kBase},
		{name: EncodingCl100kBase, tokEnc: tokenizer.Cl100kBase},
	}

	for _, enc := range encodings {
		counter, err := NewTokenCounter(enc.name)
		if err != nil {
			t.Fatalf("NewTokenCounter(%q) failed: %v", enc.name, err)
		}
		if counter.Encoding() != enc.name {
			t.Errorf("counter.Encoding() = %q, want %q", counter.Encoding(), enc.name)
		}
		refCodec, err := tokenizer.Get(enc.tokEnc)
		if err != nil {
			t.Fatalf("tokenizer.Get(%q) failed: %v", enc.tokEnc, err)
		}
		for _, s := range samples {
			got, err := counter.Count(s.text)
			if err != nil {
				t.Fatalf("%s Count(%s) failed: %v", enc.name, s.name, err)
			}
			want, err := refCodec.Count(s.text)
			if err != nil {
				t.Fatalf("ref %s Count(%s) failed: %v", enc.name, s.name, err)
			}
			if got != want {
				t.Errorf("%s %s: got %d tokens, want %d", enc.name, s.name, got, want)
			}
		}
	}

	// Verify exact well-known OpenAI BPE count for "Hello, world!"
	o200k, err := NewTokenCounter("")
	if err != nil {
		t.Fatalf("NewTokenCounter default failed: %v", err)
	}
	if o200k.Encoding() != EncodingO200kBase {
		t.Errorf("default encoding = %q, want %q", o200k.Encoding(), EncodingO200kBase)
	}
	n, err := o200k.Count("Hello, world!")
	if err != nil || n != 4 {
		t.Errorf("o200k_base Count('Hello, world!') = (%d, %v), want (4, nil)", n, err)
	}

	// Verify unknown encoding returns actionable error
	if _, err := NewTokenCounter("unknown_encoding"); err == nil {
		t.Errorf("expected error for unknown encoding, got nil")
	} else if !strings.Contains(err.Error(), "unsupported token encoding") {
		t.Errorf("unexpected error message for unknown encoding: %v", err)
	}
}

func TestTokenCounter_RegistryCachesEncoders(t *testing.T) {
	const goroutines = 16
	results := make([]TokenCounter, goroutines)
	var wg sync.WaitGroup
	for i := range goroutines {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c, err := NewTokenCounter(EncodingO200kBase)
			if err != nil {
				t.Errorf("NewTokenCounter failed: %v", err)
				return
			}
			results[idx] = c
		}(i)
	}
	wg.Wait()

	for i := 1; i < goroutines; i++ {
		if results[i] != results[0] {
			t.Fatalf("expected cached encoder instance to be reused across goroutines")
		}
	}
}

func TestAssembleContext_BPEExactAndXMLWrapperAccounting(t *testing.T) {
	b := bundle.NewBundle("/mock/path")
	b.Concepts["concepts/utf8"] = &bundle.Concept{
		ID:   "concepts/utf8",
		Path: "concepts/utf8.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Guide",
			Title: "国際化ガイド 🌍",
			Desc:  "Multi-byte UTF-8 and YAML metadata.",
			Tags:  []string{"i18n", "日本語"},
		},
		Body: "Hello world! 日本語テキストと絵文字 🚀✨. See [Next](next.md).",
	}
	b.Concepts["concepts/next"] = &bundle.Concept{
		ID:   "concepts/next",
		Path: "concepts/next.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Guide",
			Title: "Next Concept",
			Desc:  "Second concept in chain.",
		},
		Body: "Second concept body with some extra words to consume more tokens.",
	}
	g := BuildGraph(b)

	for _, enc := range []string{EncodingO200kBase, EncodingCl100kBase} {
		counter, err := NewTokenCounter(enc)
		if err != nil {
			t.Fatalf("NewTokenCounter(%q) failed: %v", enc, err)
		}

		for _, format := range []string{"xml", "markdown"} {
			res, err := AssembleContext(g, "concepts/utf8", AssemblyOptions{
				MaxDepth:      2,
				Direction:     DirectionOutbound,
				Format:        format,
				TokenEncoding: enc,
			})
			if err != nil {
				t.Fatalf("AssembleContext(%s, %s) failed: %v", enc, format, err)
			}
			if res.Encoding != enc {
				t.Errorf("res.Encoding = %q, want %q", res.Encoding, enc)
			}

			exactFull, err := counter.Count(res.Context)
			if err != nil {
				t.Fatalf("counter.Count(full) failed: %v", err)
			}
			if res.TotalTokens != exactFull {
				t.Errorf("%s/%s: TotalTokens = %d, want exact Count(res.Context) = %d", enc, format, res.TotalTokens, exactFull)
			}

			if format == "xml" {
				nodeSum := 0
				for _, n := range res.Nodes {
					nodeSum += n.Tokens
				}
				if res.TotalTokens <= nodeSum {
					t.Errorf("%s/xml: expected TotalTokens (%d) to exceed sum of node tokens (%d) due to XML wrapper", enc, res.TotalTokens, nodeSum)
				}
			}
		}

		// Verify strict MaxTokens enforcement including XML wrapper overhead
		firstOnly, err := AssembleContext(g, "concepts/utf8", AssemblyOptions{
			MaxDepth:      0,
			Format:        "xml",
			TokenEncoding: enc,
		})
		if err != nil {
			t.Fatalf("AssembleContext depth 0 failed: %v", err)
		}

		// Budget exactly equal to first concept + XML wrapper should include only first concept and never exceed MaxTokens
		exactBudgetRes, err := AssembleContext(g, "concepts/utf8", AssemblyOptions{
			MaxDepth:      2,
			MaxTokens:     firstOnly.TotalTokens,
			Direction:     DirectionOutbound,
			Format:        "xml",
			TokenEncoding: enc,
		})
		if err != nil {
			t.Fatalf("AssembleContext exact budget failed: %v", err)
		}
		if len(exactBudgetRes.Nodes) != 1 || exactBudgetRes.Nodes[0].ID != "concepts/utf8" {
			t.Errorf("%s: expected 1 node with exact budget %d, got %v", enc, firstOnly.TotalTokens, exactBudgetRes.Nodes)
		}
		if exactBudgetRes.TotalTokens > firstOnly.TotalTokens {
			t.Errorf("%s: TotalTokens (%d) exceeded MaxTokens (%d)", enc, exactBudgetRes.TotalTokens, firstOnly.TotalTokens)
		}

		// Budget 1 token less than first concept + XML wrapper should include 0 nodes and still <= MaxTokens
		tightBudget := firstOnly.TotalTokens - 1
		tightRes, err := AssembleContext(g, "concepts/utf8", AssemblyOptions{
			MaxDepth:      2,
			MaxTokens:     tightBudget,
			Direction:     DirectionOutbound,
			Format:        "xml",
			TokenEncoding: enc,
		})
		if err != nil {
			t.Fatalf("AssembleContext tight budget failed: %v", err)
		}
		if len(tightRes.Nodes) != 0 {
			t.Errorf("%s: expected 0 nodes with budget %d, got %d", enc, tightBudget, len(tightRes.Nodes))
		}
		if tightRes.TotalTokens > tightBudget {
			t.Errorf("%s: TotalTokens (%d) exceeded tight MaxTokens (%d)", enc, tightRes.TotalTokens, tightBudget)
		}

		// Budget smaller than XML wrapper itself (e.g., MaxTokens = 1) must still never exceed MaxTokens
		tinyRes, err := AssembleContext(g, "concepts/utf8", AssemblyOptions{
			MaxDepth:      2,
			MaxTokens:     1,
			Direction:     DirectionOutbound,
			Format:        "xml",
			TokenEncoding: enc,
		})
		if err != nil {
			t.Fatalf("AssembleContext tiny budget failed: %v", err)
		}
		if tinyRes.TotalTokens > 1 {
			t.Errorf("%s: TotalTokens (%d) exceeded MaxTokens=1", enc, tinyRes.TotalTokens)
		}
		if tinyRes.Context != "" {
			t.Errorf("%s: expected empty context when wrapper exceeds MaxTokens=1, got %q", enc, tinyRes.Context)
		}
	}
}

type customTestCounter struct {
	name      string
	perCall   int
	failAfter int
	calls     int
}

func (c *customTestCounter) Count(text string) (int, error) {
	c.calls++
	if c.failAfter > 0 && c.calls >= c.failAfter {
		return 0, errors.New("synthetic tokenizer failure")
	}
	if c.perCall > 0 {
		return c.perCall, nil
	}
	return len(strings.Fields(text)), nil
}

func (c *customTestCounter) Encoding() string {
	return c.name
}

func TestAssembleContext_CustomCounterAndHeuristicTraversalOrder(t *testing.T) {
	b := bundle.NewBundle("/mock/path")
	b.Concepts["concepts/a"] = &bundle.Concept{
		ID:   "concepts/a",
		Path: "concepts/a.md",
		Body: "Links to [B](b.md) and [C](c.md).",
	}
	b.Concepts["concepts/b"] = &bundle.Concept{
		ID:   "concepts/b",
		Path: "concepts/b.md",
		Body: "Concept B body.",
	}
	b.Concepts["concepts/c"] = &bundle.Concept{
		ID:   "concepts/c",
		Path: "concepts/c.md",
		Body: "Concept C body.",
	}
	g := BuildGraph(b)

	// Default BPE traversal order
	bpeRes, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		MaxDepth:  2,
		Direction: DirectionOutbound,
		Format:    "markdown",
	})
	if err != nil {
		t.Fatalf("BPE AssembleContext failed: %v", err)
	}

	// Heuristic by name
	heurRes, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		MaxDepth:      2,
		Direction:     DirectionOutbound,
		Format:        "markdown",
		TokenEncoding: EncodingHeuristic,
	})
	if err != nil {
		t.Fatalf("Heuristic AssembleContext failed: %v", err)
	}
	if heurRes.Encoding != EncodingHeuristic {
		t.Errorf("heurRes.Encoding = %q, want %q", heurRes.Encoding, EncodingHeuristic)
	}
	if len(heurRes.Nodes) != len(bpeRes.Nodes) {
		t.Fatalf("heuristic node count %d != BPE node count %d", len(heurRes.Nodes), len(bpeRes.Nodes))
	}
	for i := range bpeRes.Nodes {
		if heurRes.Nodes[i].ID != bpeRes.Nodes[i].ID {
			t.Errorf("traversal order mismatch at %d: heuristic=%q, bpe=%q", i, heurRes.Nodes[i].ID, bpeRes.Nodes[i].ID)
		}
		wantHeurToks := heurRes.Nodes[i].Characters / 4
		if heurRes.Nodes[i].Tokens != wantHeurToks {
			t.Errorf("heuristic node %s tokens = %d, want %d", heurRes.Nodes[i].ID, heurRes.Nodes[i].Tokens, wantHeurToks)
		}
	}

	// Custom injected TokenCounter overrides TokenEncoding
	custom := &customTestCounter{name: "custom-gemini-stub", perCall: 10}
	customRes, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		MaxDepth:      2,
		MaxTokens:     25, // fits 2 nodes (20 tokens), stops before 3rd (30 > 25)
		Direction:     DirectionOutbound,
		Format:        "markdown",
		TokenEncoding: "invalid-ignored-when-counter-injected",
		TokenCounter:  custom,
	})
	if err != nil {
		t.Fatalf("Custom TokenCounter AssembleContext failed: %v", err)
	}
	if customRes.Encoding != "custom-gemini-stub" {
		t.Errorf("customRes.Encoding = %q, want %q", customRes.Encoding, "custom-gemini-stub")
	}
	if len(customRes.Nodes) != 2 || customRes.TotalTokens != 20 {
		t.Errorf("expected 2 nodes and 20 tokens, got %d nodes and %d tokens", len(customRes.Nodes), customRes.TotalTokens)
	}
	if customRes.Nodes[0].ID != bpeRes.Nodes[0].ID || customRes.Nodes[1].ID != bpeRes.Nodes[1].ID {
		t.Errorf("custom counter altered BFS order: got %v", customRes.Nodes)
	}

	// Error propagation from custom TokenCounter
	failing := &customTestCounter{name: "failing", failAfter: 1}
	if _, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		Format:       "markdown",
		TokenCounter: failing,
	}); err == nil || !strings.Contains(err.Error(), "synthetic tokenizer failure") {
		t.Errorf("expected synthetic tokenizer failure, got %v", err)
	}
}

func buildTruncationTestGraph() *ConceptGraph {
	b := bundle.NewBundle("/mock/path")
	b.Concepts["concepts/a"] = &bundle.Concept{
		ID:   "concepts/a",
		Path: "concepts/a.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Concept",
			Title: "Alpha",
		},
		Body: "Alpha links to [Beta](b.md) and [Gamma](c.md).",
	}
	b.Concepts["concepts/b"] = &bundle.Concept{
		ID:   "concepts/b",
		Path: "concepts/b.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Concept",
			Title: "Beta",
		},
		Body: "Beta links to [Delta](d.md).",
	}
	b.Concepts["concepts/c"] = &bundle.Concept{
		ID:   "concepts/c",
		Path: "concepts/c.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Concept",
			Title: "Gamma",
		},
		Body: "Gamma body text.",
	}
	b.Concepts["concepts/d"] = &bundle.Concept{
		ID:   "concepts/d",
		Path: "concepts/d.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Concept",
			Title: "Delta",
		},
		Body: "Delta body text.",
	}
	return BuildGraph(b)
}

func TestAssembleContext_TruncationMetadataAndOmittedOrder(t *testing.T) {
	g := buildTruncationTestGraph()

	// Non-truncated assembly omits truncation fields in JSON and leaves Truncated false
	fullRes, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		MaxDepth:  2,
		Direction: DirectionOutbound,
		Format:    "markdown",
	})
	if err != nil {
		t.Fatalf("full AssembleContext failed: %v", err)
	}
	if fullRes.Truncated || fullRes.TruncationReason != "" || len(fullRes.OmittedNodes) != 0 {
		t.Errorf("expected non-truncated result, got Truncated=%v Reason=%q Omitted=%v",
			fullRes.Truncated, fullRes.TruncationReason, fullRes.OmittedNodes)
	}
	rawFull, err := json.Marshal(fullRes)
	if err != nil {
		t.Fatalf("json.Marshal(fullRes) failed: %v", err)
	}
	if strings.Contains(string(rawFull), "truncated") || strings.Contains(string(rawFull), "truncationReason") || strings.Contains(string(rawFull), "omittedNodes") {
		t.Errorf("expected omitempty to hide truncation fields when not truncated, got %s", string(rawFull))
	}

	// Token truncation: custom counter gives 10 tokens per concept; budget 15 fits only concepts/a,
	// leaving queued BFS neighbors [concepts/b, concepts/c] omitted in exact queue order.
	tokRes, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		MaxDepth:     2,
		MaxTokens:    15,
		Direction:    DirectionOutbound,
		Format:       "markdown",
		TokenCounter: &customTestCounter{name: "fixed-10", perCall: 10},
	})
	if err != nil {
		t.Fatalf("token-truncated AssembleContext failed: %v", err)
	}
	if !tokRes.Truncated {
		t.Errorf("expected Truncated=true on MaxTokens overflow")
	}
	if tokRes.TruncationReason != "max_tokens" {
		t.Errorf("TruncationReason = %q, want %q", tokRes.TruncationReason, "max_tokens")
	}
	wantOmitted := []string{"concepts/b", "concepts/c"}
	if !slices.Equal(tokRes.OmittedNodes, wantOmitted) {
		t.Errorf("OmittedNodes = %v, want %v", tokRes.OmittedNodes, wantOmitted)
	}
	rawTrunc, err := json.Marshal(tokRes)
	if err != nil {
		t.Fatalf("json.Marshal(tokRes) failed: %v", err)
	}
	if !strings.Contains(string(rawTrunc), `"truncated":true`) ||
		!strings.Contains(string(rawTrunc), `"truncationReason":"max_tokens"`) ||
		!strings.Contains(string(rawTrunc), `"omittedNodes":["concepts/b","concepts/c"]`) {
		t.Errorf("unexpected truncated JSON payload: %s", string(rawTrunc))
	}

	// Character truncation: budget fits concepts/a and concepts/b, stops at concepts/c,
	// leaving queued [concepts/c, concepts/d] omitted in BFS order.
	twoNodesRes, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		MaxDepth:     2,
		MaxTokens:    20,
		Direction:    DirectionOutbound,
		Format:       "markdown",
		TokenCounter: &customTestCounter{name: "fixed-10", perCall: 10},
	})
	if err != nil {
		t.Fatalf("two-node AssembleContext failed: %v", err)
	}
	if len(twoNodesRes.Nodes) != 2 {
		t.Fatalf("expected 2 nodes, got %d", len(twoNodesRes.Nodes))
	}
	charRes, err := AssembleContext(g, "concepts/a", AssemblyOptions{
		MaxDepth:      2,
		MaxCharacters: twoNodesRes.TotalCharacters,
		Direction:     DirectionOutbound,
		Format:        "markdown",
	})
	if err != nil {
		t.Fatalf("char-truncated AssembleContext failed: %v", err)
	}
	if !charRes.Truncated {
		t.Errorf("expected Truncated=true on MaxCharacters overflow")
	}
	if charRes.TruncationReason != "max_chars" {
		t.Errorf("TruncationReason = %q, want %q", charRes.TruncationReason, "max_chars")
	}
	wantCharOmitted := []string{"concepts/c", "concepts/d"}
	if !slices.Equal(charRes.OmittedNodes, wantCharOmitted) {
		t.Errorf("OmittedNodes = %v, want %v", charRes.OmittedNodes, wantCharOmitted)
	}
}

func TestAssembleContextMulti_SeedsDeduplicationAndWrapperOverflow(t *testing.T) {
	g := buildTruncationTestGraph()

	// Empty seeds error
	if _, err := AssembleContextMulti(g, nil, DefaultOptions()); err == nil {
		t.Errorf("expected error for empty startIDs, got nil")
	}

	// Missing seed error (even if first seed exists)
	if _, err := AssembleContextMulti(g, []string{"concepts/a", "concepts/missing"}, DefaultOptions()); err == nil ||
		!strings.Contains(err.Error(), `starting concept "concepts/missing" not found in graph`) {
		t.Errorf("expected missing seed error, got %v", err)
	}

	// Multi-seed deduplication in input order at depth 0
	res, err := AssembleContextMulti(g, []string{"concepts/d", "concepts/c", "concepts/d", "concepts/c"}, AssemblyOptions{
		MaxDepth:  0,
		Direction: DirectionOutbound,
		Format:    "markdown",
	})
	if err != nil {
		t.Fatalf("AssembleContextMulti failed: %v", err)
	}
	if res.Truncated {
		t.Errorf("expected non-truncated result, got Truncated=true (%s)", res.TruncationReason)
	}
	gotIDs := make([]string, 0, len(res.Nodes))
	for _, n := range res.Nodes {
		gotIDs = append(gotIDs, n.ID)
	}
	wantIDs := []string{"concepts/d", "concepts/c"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("included node IDs = %v, want %v", gotIDs, wantIDs)
	}

	// Multi-seed with depth 1 traverses neighbors without re-adding already-seeded nodes
	resDepth1, err := AssembleContextMulti(g, []string{"concepts/a", "concepts/b", "concepts/a"}, AssemblyOptions{
		MaxDepth:  1,
		Direction: DirectionOutbound,
		Format:    "markdown",
	})
	if err != nil {
		t.Fatalf("AssembleContextMulti depth 1 failed: %v", err)
	}
	gotDepth1 := make([]string, 0, len(resDepth1.Nodes))
	for _, n := range resDepth1.Nodes {
		gotDepth1 = append(gotDepth1, n.ID)
	}
	wantDepth1 := []string{"concepts/a", "concepts/b", "concepts/c", "concepts/d"}
	if !slices.Equal(gotDepth1, wantDepth1) {
		t.Errorf("depth 1 multi-seed node IDs = %v, want %v", gotDepth1, wantDepth1)
	}

	// XML wrapper overflow lists all unique seeds in input order
	wrapRes, err := AssembleContextMulti(g, []string{"concepts/d", "concepts/a", "concepts/d"}, AssemblyOptions{
		MaxDepth:  2,
		MaxTokens: 1,
		Direction: DirectionOutbound,
		Format:    "xml",
	})
	if err != nil {
		t.Fatalf("XML wrapper overflow AssembleContextMulti failed: %v", err)
	}
	if !wrapRes.Truncated {
		t.Errorf("expected Truncated=true on XML wrapper overflow")
	}
	if wrapRes.TruncationReason != "max_tokens" {
		t.Errorf("TruncationReason = %q, want %q", wrapRes.TruncationReason, "max_tokens")
	}
	if wrapRes.Context != "" || len(wrapRes.Nodes) != 0 {
		t.Errorf("expected empty context and 0 nodes on wrapper overflow, got %d nodes", len(wrapRes.Nodes))
	}
	wantWrapOmitted := []string{"concepts/d", "concepts/a"}
	if !slices.Equal(wrapRes.OmittedNodes, wantWrapOmitted) {
		t.Errorf("wrapper overflow OmittedNodes = %v, want %v", wrapRes.OmittedNodes, wantWrapOmitted)
	}
}
