package lsp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/validator"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
)

func TestNewServer(t *testing.T) {
	s := NewServer()
	if s == nil {
		t.Fatal("expected non-nil LSP server instance")
	}
	handler := s.buildHandler()
	if handler == nil {
		t.Fatal("expected non-nil protocol handler")
	}
}

func TestUriToPath(t *testing.T) {
	tests := []struct {
		uri      string
		expected string
	}{
		{"file:///path/to/concept.md", "/path/to/concept.md"},
		{"file://localhost/path/to/concept.md", "/path/to/concept.md"},
	}

	for _, tt := range tests {
		got := uriToPath(tt.uri)
		if got != tt.expected {
			t.Errorf("uriToPath(%q) = %q, expected %q", tt.uri, got, tt.expected)
		}
	}
}

func TestServer_Initialize(t *testing.T) {
	s := NewServer()
	rootURI := "file:///tmp/sample-bundle"
	res, err := s.initialize(nil, &protocol.InitializeParams{
		RootURI: &rootURI,
	})
	if err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	initRes, ok := res.(protocol.InitializeResult)
	if !ok {
		t.Fatalf("expected InitializeResult, got %T", res)
	}

	if initRes.ServerInfo == nil || initRes.ServerInfo.Name != "okf-lsp" {
		t.Errorf("unexpected ServerInfo: %v", initRes.ServerInfo)
	}

	if s.workspaceRoot != "/tmp/sample-bundle" {
		t.Errorf("expected workspaceRoot to be set, got %q", s.workspaceRoot)
	}
}

type diagnosticEvent struct {
	uri         string
	diagnostics []protocol.Diagnostic
}

type testNotifier struct {
	mu     sync.Mutex
	events []diagnosticEvent
	ch     chan diagnosticEvent
}

func newTestNotifier() *testNotifier {
	return &testNotifier{
		ch: make(chan diagnosticEvent, 64),
	}
}

func (n *testNotifier) context() *glsp.Context {
	return &glsp.Context{
		Notify: func(method string, params any) {
			if method != protocol.ServerTextDocumentPublishDiagnostics {
				return
			}
			p, ok := params.(protocol.PublishDiagnosticsParams)
			if !ok {
				return
			}
			ev := diagnosticEvent{
				uri:         p.URI,
				diagnostics: p.Diagnostics,
			}
			n.mu.Lock()
			n.events = append(n.events, ev)
			n.mu.Unlock()
			select {
			case n.ch <- ev:
			default:
			}
		},
	}
}

func (n *testNotifier) snapshot() []diagnosticEvent {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := make([]diagnosticEvent, len(n.events))
	copy(out, n.events)
	return out
}

func (n *testNotifier) waitForEvent(t *testing.T, timeout time.Duration) diagnosticEvent {
	t.Helper()
	select {
	case ev := <-n.ch:
		return ev
	case <-time.After(timeout):
		t.Fatalf("timed out after %v waiting for diagnostics notification", timeout)
		return diagnosticEvent{}
	}
}

func writeTestFile(tb testing.TB, path, content string) {
	tb.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		tb.Fatalf("mkdir %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		tb.Fatalf("write %s: %v", path, err)
	}
}

func createTestBundle(tb testing.TB, numConcepts int) string {
	tb.Helper()
	root := tb.TempDir()
	writeTestFile(tb, filepath.Join(root, "index.md"), "---\nokf: \"0.3\"\ntitle: \"Disk Bundle\"\ndescription: \"Disk description\"\n---\n# Disk Bundle\n")
	writeTestFile(tb, filepath.Join(root, "log.md"), "# Log\n\n- 2026-01-01 Initial entry\n")
	for i := range numConcepts {
		name := fmt.Sprintf("concept_%03d", i)
		body := fmt.Sprintf("---\ntype: metric\ntitle: \"Concept %d\"\ndescription: \"Disk concept %d\"\nstatus: stable\n---\n# Concept %d\n\nBody text for concept %d.\n", i, i, i, i)
		writeTestFile(tb, filepath.Join(root, "concepts", name+".md"), body)
	}
	return root
}

func fileURI(path string) string {
	return "file://" + filepath.ToSlash(path)
}

func TestServer_InitializedPreservesInMemoryEdits(t *testing.T) {
	root := createTestBundle(t, 5)
	s := NewServer()
	defer func() { _ = s.shutdown(nil) }()

	rootURI := fileURI(root)
	if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	notifier := newTestNotifier()
	ctx := notifier.context()

	// Edit concept_000, root index.md, log.md, and convert concept_001 into a non-concept file
	// before initialized finishes parsing from disk.
	editedConceptURI := fileURI(filepath.Join(root, "concepts", "concept_000.md"))
	if err := s.textDocumentDidOpen(ctx, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:  editedConceptURI,
			Text: "---\ntype: metric\ntitle: \"Edited Concept\"\ndescription: \"In-memory edited concept\"\nstatus: draft\n---\n# Edited\n",
		},
	}); err != nil {
		t.Fatalf("didOpen concept_000 failed: %v", err)
	}

	removedConceptURI := fileURI(filepath.Join(root, "concepts", "concept_001.md"))
	if err := s.textDocumentDidOpen(ctx, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:  removedConceptURI,
			Text: "# Plain README-style markdown without frontmatter\n",
		},
	}); err != nil {
		t.Fatalf("didOpen concept_001 failed: %v", err)
	}

	indexURI := fileURI(filepath.Join(root, "index.md"))
	if err := s.textDocumentDidOpen(ctx, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:  indexURI,
			Text: "---\nokf: \"0.3\"\ntitle: \"In-Memory Bundle Title\"\ndescription: \"In-memory desc\"\n---\n# In-Memory\n",
		},
	}); err != nil {
		t.Fatalf("didOpen index.md failed: %v", err)
	}

	logURI := fileURI(filepath.Join(root, "log.md"))
	if err := s.textDocumentDidOpen(ctx, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:  logURI,
			Text: "# Log\n\n- 2026-02-02 In-memory log entry\n",
		},
	}); err != nil {
		t.Fatalf("didOpen log.md failed: %v", err)
	}

	if err := s.initialized(ctx, &protocol.InitializedParams{}); err != nil {
		t.Fatalf("initialized failed: %v", err)
	}

	s.mu.RLock()
	b := s.activeBundle
	s.mu.RUnlock()

	if b == nil {
		t.Fatal("expected activeBundle to be populated")
	}
	if got := b.Concepts["concepts/concept_000"]; got == nil || got.Frontmatter.Desc != "In-memory edited concept" {
		t.Fatalf("expected concept_000 in-memory edit to be preserved, got %+v", got)
	}
	if _, exists := b.Concepts["concepts/concept_001"]; exists {
		t.Fatal("expected concept_001 converted to non-concept to stay absent after disk merge")
	}
	if got := b.Concepts["concepts/concept_002"]; got == nil || got.Frontmatter.Desc != "Disk concept 2" {
		t.Fatalf("expected untouched disk concept_002 to be merged, got %+v", got)
	}
	if b.Title != "In-Memory Bundle Title" {
		t.Fatalf("expected root index.md in-memory title to be preserved, got %q", b.Title)
	}
	if got := b.LogFiles["log.md"]; got == nil || got.Body == "" {
		t.Fatalf("expected in-memory log.md to be preserved, got %+v", got)
	}
}

func TestServer_InitializedConcurrentAccess(t *testing.T) {
	root := createTestBundle(t, 80)
	s := NewServer()
	s.debounceDelay = 15 * time.Millisecond
	defer func() { _ = s.shutdown(nil) }()

	rootURI := fileURI(root)
	if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}

	notifier := newTestNotifier()
	ctx := notifier.context()

	var wg sync.WaitGroup
	wg.Go(func() {
		if err := s.initialized(ctx, &protocol.InitializedParams{}); err != nil {
			t.Errorf("initialized failed: %v", err)
		}
	})

	// Concurrently issue didOpen, didChange, and didSave notifications while initialized parses disk files.
	for i := range 10 {
		idx := i
		wg.Go(func() {
			uri := fileURI(filepath.Join(root, "concepts", fmt.Sprintf("concept_%03d.md", idx)))
			text := fmt.Sprintf("---\ntype: metric\ntitle: \"Concurrent %d\"\ndescription: \"Concurrent edit %d\"\nstatus: stable\n---\n# Concurrent %d\n", idx, idx, idx)
			_ = s.textDocumentDidOpen(ctx, &protocol.DidOpenTextDocumentParams{
				TextDocument: protocol.TextDocumentItem{URI: uri, Text: text},
			})
			_ = s.textDocumentDidChange(ctx, &protocol.DidChangeTextDocumentParams{
				TextDocument: protocol.VersionedTextDocumentIdentifier{
					TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
				},
				ContentChanges: []any{
					protocol.TextDocumentContentChangeEventWhole{Text: text + "\nUpdated.\n"},
				},
			})
			_ = s.textDocumentDidSave(ctx, &protocol.DidSaveTextDocumentParams{
				TextDocument: protocol.TextDocumentIdentifier{URI: uri},
				Text:         &text,
			})
		})
	}

	wg.Wait()

	s.mu.RLock()
	b := s.activeBundle
	s.mu.RUnlock()

	if b == nil {
		t.Fatal("expected activeBundle to be non-nil")
	}
	if len(b.Concepts) < 80 {
		t.Fatalf("expected at least 80 concepts after concurrent init+edits, got %d", len(b.Concepts))
	}
	for i := range 10 {
		id := fmt.Sprintf("concepts/concept_%03d", i)
		want := fmt.Sprintf("Concurrent edit %d", i)
		if got := b.Concepts[id]; got == nil || got.Frontmatter.Desc != want {
			t.Errorf("concept %s = %+v, want desc %q", id, got, want)
		}
	}
}

func TestServer_DidChangeDebounceCoalescing(t *testing.T) {
	root := createTestBundle(t, 3)
	s := NewServer()
	s.debounceDelay = 40 * time.Millisecond
	defer func() { _ = s.shutdown(nil) }()

	rootURI := fileURI(root)
	if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	if err := s.initialized(nil, &protocol.InitializedParams{}); err != nil {
		t.Fatalf("initialized failed: %v", err)
	}

	notifier := newTestNotifier()
	ctx := notifier.context()

	uriA := fileURI(filepath.Join(root, "concepts", "concept_000.md"))
	uriB := fileURI(filepath.Join(root, "concepts", "concept_001.md"))

	invalidYAML := "---\ntype: metric\ndescription: [unterminated\n---\n# Broken\n"
	validFinal := "---\ntype: metric\ntitle: \"Final\"\ndescription: \"Final valid concept\"\nstatus: stable\n---\n# Final\n"

	start := time.Now()
	for i := range 8 {
		text := invalidYAML
		if i == 7 {
			text = validFinal
		}
		if err := s.textDocumentDidChange(ctx, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uriA},
			},
			ContentChanges: []any{
				protocol.TextDocumentContentChangeEventWhole{Text: text},
			},
		}); err != nil {
			t.Fatalf("didChange %d failed: %v", i, err)
		}
	}
	if elapsed := time.Since(start); elapsed >= s.debounceDelay {
		t.Fatalf("expected debounced didChange burst to return immediately, took %v", elapsed)
	}

	// Trigger a second independent URI.
	if err := s.textDocumentDidChange(ctx, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uriB},
		},
		ContentChanges: []any{
			protocol.TextDocumentContentChangeEventWhole{Text: invalidYAML},
		},
	}); err != nil {
		t.Fatalf("didChange uriB failed: %v", err)
	}

	ev1 := notifier.waitForEvent(t, time.Second)
	ev2 := notifier.waitForEvent(t, time.Second)

	// Wait past another debounce window to verify no extra notifications arrive.
	time.Sleep(3 * s.debounceDelay)

	events := notifier.snapshot()
	if len(events) != 2 {
		t.Fatalf("expected exactly 2 coalesced diagnostic events (1 per URI), got %d", len(events))
	}

	byURI := map[string]diagnosticEvent{
		ev1.uri: ev1,
		ev2.uri: ev2,
	}
	if evA, ok := byURI[uriA]; !ok {
		t.Fatalf("missing diagnostic event for %s", uriA)
	} else if len(evA.diagnostics) != 0 {
		t.Fatalf("expected final valid edit for %s to have 0 diagnostics, got %+v", uriA, evA.diagnostics)
	}
	if evB, ok := byURI[uriB]; !ok {
		t.Fatalf("missing diagnostic event for %s", uriB)
	} else if len(evB.diagnostics) == 0 {
		t.Fatalf("expected invalid edit for %s to publish error diagnostics", uriB)
	}
}

func TestServer_GenerationCancellationAndStaleSuppression(t *testing.T) {
	root := createTestBundle(t, 2)
	s := NewServer()
	s.debounceDelay = 50 * time.Millisecond
	defer func() { _ = s.shutdown(nil) }()

	rootURI := fileURI(root)
	if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	if err := s.initialized(nil, &protocol.InitializedParams{}); err != nil {
		t.Fatalf("initialized failed: %v", err)
	}

	notifier := newTestNotifier()
	ctx := notifier.context()
	uri := fileURI(filepath.Join(root, "concepts", "concept_000.md"))

	invalidYAML := "---\ntype: metric\ndescription: [broken\n---\n# Broken\n"
	validSaved := "---\ntype: metric\ntitle: \"Saved\"\ndescription: \"Saved valid version\"\nstatus: stable\n---\n# Saved\n"

	// Queue a debounced invalid edit.
	if err := s.textDocumentDidChange(ctx, &protocol.DidChangeTextDocumentParams{
		TextDocument: protocol.VersionedTextDocumentIdentifier{
			TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
		},
		ContentChanges: []any{
			protocol.TextDocumentContentChangeEventWhole{Text: invalidYAML},
		},
	}); err != nil {
		t.Fatalf("didChange failed: %v", err)
	}

	staleGen := s.currentGeneration(uri)

	// Immediately save a valid version; this must cancel the pending timer and bump generation.
	if err := s.textDocumentDidSave(ctx, &protocol.DidSaveTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uri},
		Text:         &validSaved,
	}); err != nil {
		t.Fatalf("didSave failed: %v", err)
	}

	// Simulate an in-flight stale validation attempting to run with the older generation.
	if err := s.parseAndValidate(ctx, uri, invalidYAML, staleGen); err != nil {
		t.Fatalf("stale parseAndValidate failed: %v", err)
	}

	// Wait past debounce delay to confirm the cancelled timer never fires.
	time.Sleep(3 * s.debounceDelay)

	events := notifier.snapshot()
	if len(events) != 1 {
		t.Fatalf("expected exactly 1 diagnostic event from didSave, got %d", len(events))
	}
	if len(events[0].diagnostics) != 0 {
		t.Fatalf("expected 0 diagnostics from saved valid doc, got %+v", events[0].diagnostics)
	}

	s.mu.RLock()
	concept := s.activeBundle.Concepts["concepts/concept_000"]
	pendingTimers := len(s.debounceTimers)
	s.mu.RUnlock()

	if pendingTimers != 0 {
		t.Fatalf("expected 0 pending timers after didSave, got %d", pendingTimers)
	}
	if concept == nil || concept.Frontmatter.Desc != "Saved valid version" {
		t.Fatalf("expected activeBundle to retain saved version, got %+v", concept)
	}
}

func TestServer_TimerCleanupOnCloseAndShutdown(t *testing.T) {
	root := createTestBundle(t, 2)
	s := NewServer()
	s.debounceDelay = 50 * time.Millisecond

	rootURI := fileURI(root)
	if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	if err := s.initialized(nil, &protocol.InitializedParams{}); err != nil {
		t.Fatalf("initialized failed: %v", err)
	}

	notifier := newTestNotifier()
	ctx := notifier.context()

	uriClose := fileURI(filepath.Join(root, "concepts", "concept_000.md"))
	uriShutdown := fileURI(filepath.Join(root, "concepts", "concept_001.md"))
	invalidYAML := "---\ntype: metric\ndesc: [broken\n---\n# Broken\n"

	for _, uri := range []string{uriClose, uriShutdown} {
		if err := s.textDocumentDidChange(ctx, &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
			},
			ContentChanges: []any{
				protocol.TextDocumentContentChangeEventWhole{Text: invalidYAML},
			},
		}); err != nil {
			t.Fatalf("didChange(%s) failed: %v", uri, err)
		}
	}

	// Close uriClose: must stop its timer and publish empty diagnostics.
	if err := s.textDocumentDidClose(ctx, &protocol.DidCloseTextDocumentParams{
		TextDocument: protocol.TextDocumentIdentifier{URI: uriClose},
	}); err != nil {
		t.Fatalf("didClose failed: %v", err)
	}

	s.mu.RLock()
	_, closeTimerPresent := s.debounceTimers[uriClose]
	_, shutdownTimerPresent := s.debounceTimers[uriShutdown]
	s.mu.RUnlock()

	if closeTimerPresent {
		t.Fatal("expected didClose to remove pending timer for closed URI")
	}
	if !shutdownTimerPresent {
		t.Fatal("expected timer for unclosed URI to remain pending before shutdown")
	}

	// Invoke shutdown via buildHandler() to verify handler wiring.
	handler := s.buildHandler()
	if err := handler.Shutdown(ctx); err != nil {
		t.Fatalf("shutdown failed: %v", err)
	}

	s.mu.RLock()
	remainingTimers := len(s.debounceTimers)
	s.mu.RUnlock()

	if remainingTimers != 0 {
		t.Fatalf("expected 0 pending timers after shutdown, got %d", remainingTimers)
	}

	// Wait past debounce delay to verify neither stopped timer publishes diagnostics.
	time.Sleep(3 * s.debounceDelay)

	events := notifier.snapshot()
	if len(events) != 1 {
		t.Fatalf("expected only the 1 empty diagnostic notification from didClose, got %d", len(events))
	}
	if events[0].uri != uriClose || len(events[0].diagnostics) != 0 {
		t.Fatalf("unexpected diagnostic event: %+v", events[0])
	}
}

func TestServer_DiagnosticsLineNumbersAndCodes(t *testing.T) {
	root := createTestBundle(t, 1)
	s := NewServer()
	defer func() { _ = s.shutdown(nil) }()

	rootURI := fileURI(root)
	if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
		t.Fatalf("initialize failed: %v", err)
	}
	if err := s.initialized(nil, &protocol.InitializedParams{}); err != nil {
		t.Fatalf("initialized failed: %v", err)
	}

	notifier := newTestNotifier()
	ctx := notifier.context()

	uri := fileURI(filepath.Join(root, "concepts", "mrr.md"))
	content := strings.Join([]string{
		"---",
		"type: Metric",
		"title: MRR",
		"---",
		"",
		"# MRR",
		"See [Missing](missing.md).",
	}, "\n") + "\n"

	if err := s.textDocumentDidOpen(ctx, &protocol.DidOpenTextDocumentParams{
		TextDocument: protocol.TextDocumentItem{
			URI:  uri,
			Text: content,
		},
	}); err != nil {
		t.Fatalf("didOpen failed: %v", err)
	}

	ev := notifier.waitForEvent(t, time.Second)
	if len(ev.diagnostics) != 2 {
		t.Fatalf("expected 2 diagnostics, got %d: %+v", len(ev.diagnostics), ev.diagnostics)
	}

	byCode := make(map[string]protocol.Diagnostic, len(ev.diagnostics))
	for _, d := range ev.diagnostics {
		if d.Code == nil {
			t.Fatalf("expected non-nil Diagnostic.Code, got %+v", d)
		}
		codeStr, ok := d.Code.Value.(string)
		if !ok {
			t.Fatalf("expected string Diagnostic.Code, got %T (%+v)", d.Code.Value, d.Code)
		}
		byCode[codeStr] = d
	}

	if d, ok := byCode[validator.RuleMissingDescription]; !ok {
		t.Errorf("missing diagnostic with code %q, got %+v", validator.RuleMissingDescription, byCode)
	} else if d.Range.Start.Line != 0 || d.Range.End.Line != 0 {
		t.Errorf("expected 0-based line 0 for %q, got start=%d end=%d", validator.RuleMissingDescription, d.Range.Start.Line, d.Range.End.Line)
	}

	if d, ok := byCode[validator.RuleBrokenLink]; !ok {
		t.Errorf("missing diagnostic with code %q, got %+v", validator.RuleBrokenLink, byCode)
	} else if d.Range.Start.Line != 6 || d.Range.End.Line != 6 {
		t.Errorf("expected 0-based line 6 for %q, got start=%d end=%d", validator.RuleBrokenLink, d.Range.Start.Line, d.Range.End.Line)
	}

	// Edge cases: clamp Line <= 0 to 0 and leave Code nil when RuleID is empty.
	for _, line := range []int{0, -5} {
		d := issueToDiagnostic(validator.Issue{
			Line:     line,
			RuleID:   "",
			Severity: validator.SeverityError,
			Message:  "edge case",
		})
		if d.Range.Start.Line != 0 || d.Range.End.Line != 0 {
			t.Errorf("issueToDiagnostic(Line=%d) got range lines %d..%d, want 0..0", line, d.Range.Start.Line, d.Range.End.Line)
		}
		if d.Code != nil {
			t.Errorf("issueToDiagnostic(RuleID=\"\") got non-nil Code: %+v", d.Code)
		}
	}
}

func BenchmarkServer_DidChange(b *testing.B) {
	root := createTestBundle(b, 300)
	s := NewServer()
	defer func() { _ = s.shutdown(nil) }()

	rootURI := fileURI(root)
	if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
		b.Fatalf("initialize failed: %v", err)
	}
	if err := s.initialized(nil, &protocol.InitializedParams{}); err != nil {
		b.Fatalf("initialized failed: %v", err)
	}

	ctx := &glsp.Context{Notify: func(method string, params any) {}}
	uri := fileURI(filepath.Join(root, "concepts", "concept_000.md"))
	content := "---\ntype: metric\ntitle: \"Benchmark\"\ndescription: \"Benchmark edit\"\nstatus: stable\n---\n# Concept 0\n\nSee [concept 1](concept_001.md).\n"

	b.Run("DebouncedDidChange", func(b *testing.B) {
		params := &protocol.DidChangeTextDocumentParams{
			TextDocument: protocol.VersionedTextDocumentIdentifier{
				TextDocumentIdentifier: protocol.TextDocumentIdentifier{URI: uri},
			},
			ContentChanges: []any{
				protocol.TextDocumentContentChangeEventWhole{Text: content},
			},
		}
		b.ResetTimer()
		for range b.N {
			if err := s.textDocumentDidChange(ctx, params); err != nil {
				b.Fatalf("didChange failed: %v", err)
			}
		}
		b.StopTimer()
		_ = s.shutdown(nil)
	})

	b.Run("SyncParseAndValidate", func(b *testing.B) {
		b.ResetTimer()
		for range b.N {
			s.mu.Lock()
			gen := s.bumpGenerationLocked(uri)
			s.mu.Unlock()
			if err := s.parseAndValidate(ctx, uri, content, gen); err != nil {
				b.Fatalf("parseAndValidate failed: %v", err)
			}
		}
	})
}

func BenchmarkServer_InitializedLockHold(b *testing.B) {
	root := createTestBundle(b, 300)
	rootURI := fileURI(root)

	var totalMaxRLockWait atomic.Int64

	b.ResetTimer()
	for range b.N {
		s := NewServer()
		if _, err := s.initialize(nil, &protocol.InitializeParams{RootURI: &rootURI}); err != nil {
			b.Fatalf("initialize failed: %v", err)
		}

		done := make(chan struct{})
		var maxWait atomic.Int64
		var wg sync.WaitGroup
		wg.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					t0 := time.Now()
					s.mu.RLock()
					_ = s.workspaceRoot
					s.mu.RUnlock()
					wait := time.Since(t0).Nanoseconds()
					for {
						prev := maxWait.Load()
						if wait <= prev || maxWait.CompareAndSwap(prev, wait) {
							break
						}
					}
				}
			}
		})

		if err := s.initialized(nil, &protocol.InitializedParams{}); err != nil {
			b.Fatalf("initialized failed: %v", err)
		}
		close(done)
		wg.Wait()
		totalMaxRLockWait.Add(maxWait.Load())
		_ = s.shutdown(nil)
	}
	b.StopTimer()

	if b.N > 0 {
		b.ReportMetric(float64(totalMaxRLockWait.Load())/float64(b.N), "max-rlock-wait-ns/op")
	}
}
