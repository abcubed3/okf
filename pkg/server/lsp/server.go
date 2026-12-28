// Package lsp implements an OKF Language Server Protocol (LSP) server.
// It provides real-time diagnostics for OKF concept markdown files as they
// are edited inside any LSP-compatible editor (VS Code, Neovim, etc.).
package lsp

import (
	stdcontext "context"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/validator"
	"github.com/tliron/glsp"
	protocol "github.com/tliron/glsp/protocol_3_16"
	"github.com/tliron/glsp/server"
)

const defaultDebounceDelay = 150 * time.Millisecond

// Server holds all LSP server state. Each field is safe for concurrent access
// via the embedded mutex. Using a struct eliminates the package-level global
// variable anti-pattern and makes the server testable in isolation.
type Server struct {
	mu       sync.RWMutex
	notifyMu sync.Mutex

	workspaceRoot string
	activeBundle  *bundle.Bundle

	debounceDelay  time.Duration
	debounceTimers map[string]*time.Timer
	docGenerations map[string]uint64

	touchedConcepts   map[string]struct{}
	touchedIndexFiles map[string]struct{}
	touchedLogFiles   map[string]struct{}
}

// NewServer allocates a new LSP Server instance.
func NewServer() *Server {
	return &Server{
		debounceDelay:     defaultDebounceDelay,
		debounceTimers:    make(map[string]*time.Timer),
		docGenerations:    make(map[string]uint64),
		touchedConcepts:   make(map[string]struct{}),
		touchedIndexFiles: make(map[string]struct{}),
		touchedLogFiles:   make(map[string]struct{}),
	}
}

// Run starts the LSP server on Standard I/O. This call blocks until the editor
// closes the connection.
func Run() {
	s := NewServer()
	handler := s.buildHandler()
	srv := server.NewServer(handler, "okf-lsp", true)
	_ = srv.RunStdio()
}

// buildHandler constructs the protocol.Handler, binding each LSP method to a
// method on this Server instance (avoiding package-level globals).
func (s *Server) buildHandler() *protocol.Handler {
	return &protocol.Handler{
		Initialize:            s.initialize,
		Initialized:           s.initialized,
		Shutdown:              s.shutdown,
		SetTrace:              setTrace,
		TextDocumentDidOpen:   s.textDocumentDidOpen,
		TextDocumentDidChange: s.textDocumentDidChange,
		TextDocumentDidSave:   s.textDocumentDidSave,
		TextDocumentDidClose:  s.textDocumentDidClose,
	}
}

// initialize handles the LSP 'initialize' request.
// It advertises the server capabilities and captures the workspace root URI.
func (s *Server) initialize(context *glsp.Context, params *protocol.InitializeParams) (any, error) {
	capabilities := protocol.ServerCapabilities{
		TextDocumentSync: protocol.TextDocumentSyncKindFull,
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if params.RootURI != nil {
		s.workspaceRoot = uriToPath(*params.RootURI)
	} else if params.RootPath != nil {
		s.workspaceRoot = *params.RootPath
	}

	return protocol.InitializeResult{
		Capabilities: capabilities,
		ServerInfo: &protocol.InitializeResultServerInfo{
			Name:    "okf-lsp",
			Version: func(v string) *string { return &v }("0.1.0"),
		},
	}, nil
}

// initialized handles the LSP 'initialized' notification sent after initialize completes.
// It performs an initial bundle parse outside s.mu so concurrent notifications are not blocked,
// then merges disk-parsed entries into s.activeBundle without overwriting newer in-memory edits.
func (s *Server) initialized(context *glsp.Context, params *protocol.InitializedParams) error {
	s.mu.RLock()
	root := s.workspaceRoot
	s.mu.RUnlock()

	if root == "" {
		return nil
	}

	parsed, err := parser.ParseBundle(stdcontext.Background(), root)
	if err != nil || parsed == nil {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.workspaceRoot != root {
		return nil
	}

	if s.activeBundle == nil &&
		len(s.touchedConcepts) == 0 &&
		len(s.touchedIndexFiles) == 0 &&
		len(s.touchedLogFiles) == 0 {
		s.activeBundle = parsed
		return nil
	}

	base := s.activeBundle
	if base == nil {
		base = bundle.NewBundle(parsed.Path)
	}

	merged := &bundle.Bundle{
		Path:         base.Path,
		Concepts:     cloneConceptMap(base.Concepts),
		IndexFiles:   cloneConceptMap(base.IndexFiles),
		LogFiles:     cloneConceptMap(base.LogFiles),
		SkippedFiles: slices.Clone(parsed.SkippedFiles),
		OKFVersion:   base.OKFVersion,
		Title:        base.Title,
		Description:  base.Description,
		License:      base.License,
	}
	if merged.Path == "" {
		merged.Path = parsed.Path
	}

	for id, concept := range parsed.Concepts {
		if _, touched := s.touchedConcepts[id]; !touched {
			merged.Concepts[id] = concept
		}
	}
	for relSlash, idx := range parsed.IndexFiles {
		if _, touched := s.touchedIndexFiles[relSlash]; !touched {
			merged.IndexFiles[relSlash] = idx
		}
	}
	for relSlash, lg := range parsed.LogFiles {
		if _, touched := s.touchedLogFiles[relSlash]; !touched {
			merged.LogFiles[relSlash] = lg
		}
	}
	if _, touched := s.touchedIndexFiles["index.md"]; !touched {
		merged.OKFVersion = parsed.OKFVersion
		merged.Title = parsed.Title
		merged.Description = parsed.Description
		merged.License = parsed.License
	}

	s.activeBundle = merged
	return nil
}

// shutdown handles the LSP 'shutdown' request.
func (s *Server) shutdown(context *glsp.Context) error {
	s.mu.Lock()
	for uri, timer := range s.debounceTimers {
		if timer != nil {
			timer.Stop()
		}
		delete(s.debounceTimers, uri)
	}
	for uri := range s.docGenerations {
		s.docGenerations[uri]++
	}
	s.mu.Unlock()

	protocol.SetTraceValue(protocol.TraceValueOff)
	return nil
}

// setTrace handles the LSP '$/setTrace' notification.
func setTrace(context *glsp.Context, params *protocol.SetTraceParams) error {
	protocol.SetTraceValue(params.Value)
	return nil
}

func (s *Server) textDocumentDidOpen(context *glsp.Context, params *protocol.DidOpenTextDocumentParams) error {
	uri := params.TextDocument.URI
	s.mu.Lock()
	gen := s.bumpGenerationLocked(uri)
	s.stopTimerLocked(uri)
	s.mu.Unlock()

	return s.parseAndValidate(context, uri, params.TextDocument.Text, gen)
}

func (s *Server) textDocumentDidChange(context *glsp.Context, params *protocol.DidChangeTextDocumentParams) error {
	if len(params.ContentChanges) == 0 {
		return nil
	}
	change, ok := params.ContentChanges[0].(protocol.TextDocumentContentChangeEventWhole)
	if !ok {
		return nil
	}

	uri := params.TextDocument.URI
	content := change.Text

	s.mu.Lock()
	gen := s.bumpGenerationLocked(uri)
	s.stopTimerLocked(uri)
	delay := s.debounceDelay
	if delay <= 0 {
		delay = defaultDebounceDelay
	}
	if s.debounceTimers == nil {
		s.debounceTimers = make(map[string]*time.Timer)
	}
	s.debounceTimers[uri] = time.AfterFunc(delay, func() {
		s.mu.Lock()
		currentGen := s.docGenerations[uri]
		if currentGen == gen {
			delete(s.debounceTimers, uri)
		}
		s.mu.Unlock()

		if currentGen != gen {
			return
		}
		_ = s.parseAndValidate(context, uri, content, gen)
	})
	s.mu.Unlock()

	return nil
}

func (s *Server) textDocumentDidSave(context *glsp.Context, params *protocol.DidSaveTextDocumentParams) error {
	uri := params.TextDocument.URI
	s.mu.Lock()
	gen := s.bumpGenerationLocked(uri)
	s.stopTimerLocked(uri)
	s.mu.Unlock()

	if params.Text != nil {
		return s.parseAndValidate(context, uri, *params.Text, gen)
	}
	if data, err := os.ReadFile(uriToPath(uri)); err == nil {
		return s.parseAndValidate(context, uri, string(data), gen)
	}
	return nil
}

func (s *Server) textDocumentDidClose(context *glsp.Context, params *protocol.DidCloseTextDocumentParams) error {
	uri := params.TextDocument.URI

	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()

	s.mu.Lock()
	s.bumpGenerationLocked(uri)
	s.stopTimerLocked(uri)
	s.mu.Unlock()

	if context != nil && context.Notify != nil {
		context.Notify(protocol.ServerTextDocumentPublishDiagnostics, protocol.PublishDiagnosticsParams{
			URI:         uri,
			Diagnostics: []protocol.Diagnostic{},
		})
	}
	return nil
}

// parseAndValidate parses the given concept file content, updates the in-memory
// bundle via copy-on-write snapshot, validates outside s.mu, and publishes diagnostics
// if the document generation is still current.
func (s *Server) parseAndValidate(context *glsp.Context, uri string, content string, gen uint64) error {
	s.mu.RLock()
	root := s.workspaceRoot
	s.mu.RUnlock()

	if root == "" {
		return nil
	}

	filePath := uriToPath(uri)
	relPath, err := filepath.Rel(root, filePath)
	if err != nil {
		return nil
	}
	relSlash := filepath.ToSlash(relPath)
	conceptID := strings.TrimSuffix(relSlash, ".md")
	baseName := filepath.Base(relSlash)

	c, err := parser.ParseConceptReader(strings.NewReader(content), relPath, conceptID)
	if err != nil {
		if c == nil {
			c = &bundle.Concept{
				ID:   conceptID,
				Path: relPath,
			}
		}
		c.ParseError = err.Error()
	}

	type validationKind int
	const (
		validateNone validationKind = iota
		validateIndex
		validateLog
		validateConcept
	)

	var kind validationKind
	var snapshot *bundle.Bundle

	s.mu.Lock()
	if s.docGenerations[uri] != gen {
		s.mu.Unlock()
		return nil
	}

	base := s.activeBundle
	if base == nil {
		base = bundle.NewBundle(root)
	}
	next := &bundle.Bundle{
		Path:         base.Path,
		Concepts:     base.Concepts,
		IndexFiles:   base.IndexFiles,
		LogFiles:     base.LogFiles,
		SkippedFiles: base.SkippedFiles,
		OKFVersion:   base.OKFVersion,
		Title:        base.Title,
		Description:  base.Description,
		License:      base.License,
	}

	switch {
	case baseName == "index.md":
		next.IndexFiles = cloneConceptMap(base.IndexFiles)
		next.IndexFiles[relSlash] = c
		s.markTouchedIndexLocked(relSlash)
		if relSlash == "index.md" && c.ParseError == "" {
			next.OKFVersion = c.Frontmatter.OKFVersion
			next.Title = c.Frontmatter.Title
			next.Description = c.Frontmatter.Desc
			next.License = c.Frontmatter.License
		}
		kind = validateIndex
	case baseName == "log.md":
		next.LogFiles = cloneConceptMap(base.LogFiles)
		next.LogFiles[relSlash] = c
		s.markTouchedLogLocked(relSlash)
		kind = validateLog
	case c.ParseError == "" && (!c.HasFrontmatter || strings.TrimSpace(c.Frontmatter.Type) == ""):
		// OKF v0.3 §11: non-concept Markdown files (README.md, AGENTS.md, SKILL.md) are ignored cleanly
		if _, exists := base.Concepts[conceptID]; exists {
			next.Concepts = cloneConceptMap(base.Concepts)
			delete(next.Concepts, conceptID)
		}
		s.markTouchedConceptLocked(conceptID)
		kind = validateNone
	default:
		next.Concepts = cloneConceptMap(base.Concepts)
		next.Concepts[conceptID] = c
		s.markTouchedConceptLocked(conceptID)
		kind = validateConcept
	}

	s.activeBundle = next
	snapshot = next
	s.mu.Unlock()

	var issues []validator.Issue
	switch kind {
	case validateIndex:
		issues = validator.ValidateIndexFile(relSlash, c, snapshot, validator.Options{}, nil)
	case validateLog:
		issues = validator.ValidateLogFile(relSlash, c, snapshot, validator.Options{}, nil)
	case validateConcept:
		issues = validator.ValidateConcept(c, snapshot, validator.Options{}, nil)
	}

	var diagnostics []protocol.Diagnostic
	for _, issue := range issues {
		diagnostics = append(diagnostics, issueToDiagnostic(issue))
	}

	if diagnostics == nil {
		diagnostics = []protocol.Diagnostic{}
	}

	s.notifyMu.Lock()
	defer s.notifyMu.Unlock()

	if s.currentGeneration(uri) != gen {
		return nil
	}

	if context != nil && context.Notify != nil {
		context.Notify(protocol.ServerTextDocumentPublishDiagnostics, protocol.PublishDiagnosticsParams{
			URI:         uri,
			Diagnostics: diagnostics,
		})
	}

	return nil
}

func issueToDiagnostic(issue validator.Issue) protocol.Diagnostic {
	severity := protocol.DiagnosticSeverityError
	if issue.Severity == validator.SeverityWarning {
		severity = protocol.DiagnosticSeverityWarning
	}
	var line protocol.UInteger
	if issue.Line > 0 {
		line = protocol.UInteger(issue.Line - 1)
	}
	var code *protocol.IntegerOrString
	if issue.RuleID != "" {
		code = &protocol.IntegerOrString{Value: issue.RuleID}
	}
	return protocol.Diagnostic{
		Range: protocol.Range{
			Start: protocol.Position{Line: line, Character: 0},
			End:   protocol.Position{Line: line, Character: 100},
		},
		Severity: &severity,
		Code:     code,
		Source:   func(s string) *string { return &s }("okf"),
		Message:  issue.Message,
	}
}

func (s *Server) bumpGenerationLocked(uri string) uint64 {
	if s.docGenerations == nil {
		s.docGenerations = make(map[string]uint64)
	}
	s.docGenerations[uri]++
	return s.docGenerations[uri]
}

func (s *Server) currentGeneration(uri string) uint64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.docGenerations[uri]
}

func (s *Server) stopTimerLocked(uri string) {
	if timer, ok := s.debounceTimers[uri]; ok {
		if timer != nil {
			timer.Stop()
		}
		delete(s.debounceTimers, uri)
	}
}

func (s *Server) markTouchedConceptLocked(id string) {
	if s.touchedConcepts == nil {
		s.touchedConcepts = make(map[string]struct{})
	}
	s.touchedConcepts[id] = struct{}{}
}

func (s *Server) markTouchedIndexLocked(relSlash string) {
	if s.touchedIndexFiles == nil {
		s.touchedIndexFiles = make(map[string]struct{})
	}
	s.touchedIndexFiles[relSlash] = struct{}{}
}

func (s *Server) markTouchedLogLocked(relSlash string) {
	if s.touchedLogFiles == nil {
		s.touchedLogFiles = make(map[string]struct{})
	}
	s.touchedLogFiles[relSlash] = struct{}{}
}

func cloneConceptMap(m map[string]*bundle.Concept) map[string]*bundle.Concept {
	if m == nil {
		return make(map[string]*bundle.Concept)
	}
	return maps.Clone(m)
}

func uriToPath(uri string) string {
	u, err := url.Parse(uri)
	if err != nil {
		path := strings.TrimPrefix(uri, "file://")
		return path
	}
	return u.Path
}
