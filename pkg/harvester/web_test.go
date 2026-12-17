package harvester

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/validator"
)

func TestWebConceptBaseID(t *testing.T) {
	tests := []struct {
		rawPath string
		wantID  string
	}{
		{rawPath: "", wantID: "web/overview"},
		{rawPath: "/", wantID: "web/overview"},
		{rawPath: "/docs/", wantID: "web/docs/overview"},
		{rawPath: "/guides/", wantID: "web/guides/overview"},
		{rawPath: "/guides/intro", wantID: "web/guides/intro"},
		{rawPath: "/index", wantID: "web/index-page"},
		{rawPath: "/index.md", wantID: "web/index-page"},
		{rawPath: "/log", wantID: "web/log-page"},
		{rawPath: "/log.md", wantID: "web/log-page"},
		{rawPath: "/docs/index", wantID: "web/docs/index-page"},
		{rawPath: "/docs/index.md", wantID: "web/docs/index-page"},
		{rawPath: "/docs/log", wantID: "web/docs/log-page"},
		{rawPath: "/docs/log.md", wantID: "web/docs/log-page"},
		{rawPath: "/docs/INDEX", wantID: "web/docs/index-page"},
		{rawPath: "/docs/index/", wantID: "web/docs/index/overview"},
	}

	for _, tc := range tests {
		got := webConceptBaseID(tc.rawPath)
		if got != tc.wantID {
			t.Errorf("webConceptBaseID(%q) = %q, want %q", tc.rawPath, got, tc.wantID)
		}
		base := filepath.Base(got + ".md")
		if base == "index.md" || base == "log.md" {
			t.Errorf("webConceptBaseID(%q) produced reserved filename %q", tc.rawPath, base)
		}
	}
}

func TestAllocateWebConceptID_Collisions(t *testing.T) {
	seen := make(map[string]struct{})

	id1, path1 := allocateWebConceptID("web/guides/overview", seen)
	if id1 != "web/guides/overview" || path1 != "web/guides/overview.md" {
		t.Fatalf("first allocation = (%q, %q), want (web/guides/overview, web/guides/overview.md)", id1, path1)
	}

	id2, path2 := allocateWebConceptID("web/guides/overview", seen)
	if id2 != "web/guides/overview-2" || path2 != "web/guides/overview-2.md" {
		t.Fatalf("second allocation = (%q, %q), want (web/guides/overview-2, web/guides/overview-2.md)", id2, path2)
	}

	id3, path3 := allocateWebConceptID("web/guides/overview", seen)
	if id3 != "web/guides/overview-3" || path3 != "web/guides/overview-3.md" {
		t.Fatalf("third allocation = (%q, %q), want (web/guides/overview-3, web/guides/overview-3.md)", id3, path3)
	}
}

func TestWebHarvester_InvalidStartURL(t *testing.T) {
	tests := []string{
		"",
		"/relative/path",
		"http://",
	}

	for _, startURL := range tests {
		h := NewWebHarvester(startURL, 1, nil)
		if _, err := h.Harvest(t.Context()); err == nil {
			t.Errorf("Harvest(%q) expected error for missing hostname, got nil", startURL)
		}
	}
}

func TestWebHarvester_CanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	h := NewWebHarvester("http://127.0.0.1:8080/", 1, nil)
	if _, err := h.Harvest(ctx); err == nil {
		t.Fatal("expected error for canceled context, got nil")
	}
}

func TestWebHarvester_RoundTripExplicitPortNavLinksAndCollisions(t *testing.T) {
	var reqMu sync.Mutex
	requestCounts := make(map[string]int)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		reqMu.Lock()
		requestCounts[r.URL.Path]++
		reqMu.Unlock()

		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		switch r.URL.Path {
		case "/":
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Home Page</title></head>
<body>
  <header>HEADER_CHROME <a href="/">Home</a></header>
  <nav>
    NAV_CHROME
    <a href="">Empty</a>
    <a href="#top">Jump Top</a>
    <a href="/docs/">Docs</a>
    <a href="/docs/#section">Docs Section</a>
    <a href="/guides/">Guides</a>
    <a href="mailto:team@example.com">Email</a>
  </nav>
  <aside class="sidebar">SIDEBAR_CHROME <a href="/guides/intro">Intro</a></aside>
  <main>
    <h1>Welcome</h1>
    <p>See the <a href="/guides/intro">intro guide</a> for details.</p>
  </main>
  <footer>FOOTER_CHROME <a href="/docs/index">Docs Index</a> <a href="/docs/log">Docs Log</a></footer>
</body>
</html>`))
		case "/docs/":
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Docs Overview</title></head>
<body>
  <nav>NAV_CHROME <a href="/docs/index">Docs Index</a></nav>
  <main><h1>Docs</h1><p>Documentation overview.</p></main>
</body>
</html>`))
		case "/guides/":
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Guides Directory</title></head>
<body>
  <nav>NAV_CHROME <a href="/guides/overview">Guides Overview Page</a></nav>
  <main><h1>Guides Directory</h1><p>Landing page for guides.</p></main>
</body>
</html>`))
		case "/guides/overview":
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Guides Explicit Overview</title></head>
<body>
  <main><h1>Guides Explicit Overview</h1><p>Colliding overview page.</p></main>
</body>
</html>`))
		case "/guides/intro":
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Intro Guide</title></head>
<body>
  <main><h1>Intro Guide</h1><p>Getting started guide.</p></main>
</body>
</html>`))
		case "/docs/index":
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Docs Index Page</title></head>
<body>
  <main><h1>Docs Index</h1><p>Reserved index leaf.</p></main>
</body>
</html>`))
		case "/docs/log":
			_, _ = w.Write([]byte(`<!doctype html>
<html>
<head><title>Docs Log Page</title></head>
<body>
  <main><h1>Docs Log</h1><p>Reserved log leaf.</p></main>
</body>
</html>`))
		default:
			http.NotFound(w, r)
		}
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	parsedTS, err := url.Parse(ts.URL)
	if err != nil {
		t.Fatalf("failed to parse test server URL: %v", err)
	}
	if parsedTS.Port() == "" {
		t.Fatalf("expected httptest.Server URL %q to include an explicit port", ts.URL)
	}

	h := NewWebHarvester(ts.URL, 3, nil)
	concepts, err := h.Harvest(t.Context())
	if err != nil {
		t.Fatalf("Harvest(%q) unexpected error: %v", ts.URL, err)
	}

	expectedURLs := []string{
		ts.URL,
		ts.URL + "/docs/",
		ts.URL + "/guides/",
		ts.URL + "/guides/overview",
		ts.URL + "/guides/intro",
		ts.URL + "/docs/index",
		ts.URL + "/docs/log",
	}
	if len(concepts) != len(expectedURLs) {
		var gotPaths []string
		for _, c := range concepts {
			gotPaths = append(gotPaths, c.Path+" ("+c.Frontmatter.Resource+")")
		}
		t.Fatalf("got %d concepts, want %d: %v", len(concepts), len(expectedURLs), gotPaths)
	}

	// Verify no duplicate requests for identical normalized URLs.
	reqMu.Lock()
	for reqPath, count := range requestCounts {
		if count != 1 {
			t.Errorf("expected path %q to be fetched once, got %d", reqPath, count)
		}
	}
	reqMu.Unlock()

	byPath := make(map[string]*bundle.Concept, len(concepts))
	byResource := make(map[string]*bundle.Concept, len(concepts))
	for _, c := range concepts {
		if _, dup := byPath[c.Path]; dup {
			t.Errorf("duplicate concept path emitted: %q", c.Path)
		}
		byPath[c.Path] = c
		byResource[c.Frontmatter.Resource] = c

		base := filepath.Base(c.Path)
		if base == "index.md" || base == "log.md" {
			t.Errorf("concept %q uses reserved filename %q", c.ID, base)
		}

		for _, chrome := range []string{"HEADER_CHROME", "NAV_CHROME", "SIDEBAR_CHROME", "FOOTER_CHROME"} {
			if strings.Contains(c.Body, chrome) {
				t.Errorf("concept %q body unexpectedly contains stripped chrome %q", c.ID, chrome)
			}
		}
	}

	// Verify key path mappings.
	if _, ok := byPath["web/overview.md"]; !ok {
		t.Errorf("expected root page at web/overview.md")
	}
	if _, ok := byPath["web/docs/overview.md"]; !ok {
		t.Errorf("expected /docs/ at web/docs/overview.md")
	}
	if _, ok := byPath["web/guides/intro.md"]; !ok {
		t.Errorf("expected non-trailing-slash /guides/intro to keep web/guides/intro.md")
	}
	if _, ok := byPath["web/docs/index-page.md"]; !ok {
		t.Errorf("expected /docs/index at web/docs/index-page.md")
	}
	if _, ok := byPath["web/docs/log-page.md"]; !ok {
		t.Errorf("expected /docs/log at web/docs/log-page.md")
	}
	if _, ok := byPath["web/guides/overview.md"]; !ok {
		t.Errorf("expected first colliding guides overview at web/guides/overview.md")
	}
	if _, ok := byPath["web/guides/overview-2.md"]; !ok {
		t.Errorf("expected second colliding guides overview at web/guides/overview-2.md")
	}

	// Verify Markdown conversion preserves explicit port in relative links.
	rootConcept := byPath["web/overview.md"]
	if rootConcept != nil && !strings.Contains(rootConcept.Body, parsedTS.Host+"/guides/intro") {
		t.Errorf("expected root concept Markdown to preserve explicit port host %q in links, got:\n%s", parsedTS.Host, rootConcept.Body)
	}

	// Verify both colliding resources were harvested with distinct paths.
	if c1, ok := byResource[ts.URL+"/guides/"]; !ok {
		t.Errorf("missing harvested concept for /guides/")
	} else if c2, ok := byResource[ts.URL+"/guides/overview"]; !ok {
		t.Errorf("missing harvested concept for /guides/overview")
	} else if c1.Path == c2.Path {
		t.Errorf("colliding URLs /guides/ and /guides/overview shared path %q", c1.Path)
	}

	// Round-trip: WriteConcepts -> ParseBundle -> ValidateBundle.
	outputDir := t.TempDir()
	if err := WriteConcepts(concepts, outputDir); err != nil {
		t.Fatalf("WriteConcepts failed: %v", err)
	}

	b, err := parser.ParseBundle(t.Context(), outputDir)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}
	if len(b.Concepts) != len(expectedURLs) {
		t.Errorf("ParseBundle parsed %d concepts, want %d", len(b.Concepts), len(expectedURLs))
	}
	if len(b.IndexFiles) != 0 {
		t.Errorf("expected 0 reserved index.md files, got %d", len(b.IndexFiles))
	}
	if len(b.LogFiles) != 0 {
		t.Errorf("expected 0 reserved log.md files, got %d", len(b.LogFiles))
	}

	issues := validator.ValidateBundle(b, validator.Options{})
	for _, issue := range issues {
		if issue.Severity == validator.SeverityError {
			t.Errorf("unexpected validation error on %s (%s): %s", issue.Path, issue.RuleID, issue.Message)
		}
	}
}

func TestWebHarvester_ContextCancelDuringCrawl(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var secondPageVisited sync.Mutex
	visitedSecond := false

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/" {
			cancel()
			_, _ = w.Write([]byte(`<html><head><title>Root</title></head><body><nav><a href="/second">Second</a></nav></body></html>`))
			return
		}
		secondPageVisited.Lock()
		visitedSecond = true
		secondPageVisited.Unlock()
		_, _ = w.Write([]byte(`<html><head><title>Second</title></head><body><p>Second page</p></body></html>`))
	})

	ts := httptest.NewServer(mux)
	defer ts.Close()

	h := NewWebHarvester(ts.URL, 2, nil)
	if _, err := h.Harvest(ctx); err == nil {
		t.Fatal("expected context cancellation error from Harvest, got nil")
	}

	secondPageVisited.Lock()
	if visitedSecond {
		t.Error("expected /second not to be visited after context cancellation")
	}
	secondPageVisited.Unlock()
}
