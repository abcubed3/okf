// Package mcp implements a Model Context Protocol (MCP) server for OKF.
// It exposes resources, prompts, and tools to search and assemble context from the concept graph.
package mcp

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/abcubed3/okf/pkg/ai"
	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/abcubed3/okf/pkg/skill"
	"github.com/abcubed3/okf/pkg/telemetry"
	"github.com/fsnotify/fsnotify"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/propagation"
	"go.yaml.in/yaml/v4"
)

const defaultWatchDebounce = 150 * time.Millisecond

// bundleSnapshot holds an immutable, consistent view of the parsed OKF bundle,
// its concept relationship graph, and its precomputed lowercase search index.
// Once stored in Server.snapshot, a bundleSnapshot and all of its fields must
// be treated as strictly read-only.
type bundleSnapshot struct {
	bundle      *bundle.Bundle
	graph       *assembly.ConceptGraph
	searchTexts map[string]string
}

// Server wraps the MCP Server implementation and references the OKF bundle/graph.
type Server struct {
	// bundlePath is the absolute path to the bundle directory.
	bundlePath string
	// sdkServer is the underlying Model Context Protocol SDK server instance.
	sdkServer *sdk.Server
	// Token is an optional authentication token for HTTP transport.
	Token string

	// snapshot holds the currently active immutable bundle snapshot for lock-free reads.
	snapshot atomic.Pointer[bundleSnapshot]
	// reloadMu serializes background and direct reloadBundle calls without blocking readers.
	reloadMu sync.Mutex
	// watchDebounce configures the debounce window for StartWatcher (defaults to defaultWatchDebounce).
	watchDebounce time.Duration
	// reloadHook is an optional test hook invoked inside reloadBundle before publishing the new snapshot.
	reloadHook func()
	// propagator extracts W3C TraceContext and Baggage on incoming HTTP and stdio requests.
	propagator propagation.TextMapPropagator
}

// NewMCPServer parses the OKF bundle and initializes the MCP Server with no-op OpenTelemetry providers.
func NewMCPServer(bundlePath string) (*Server, error) {
	return NewMCPServerWithOptions(bundlePath, Options{})
}

// NewMCPServerWithOptions parses the OKF bundle and initializes the MCP Server with optional telemetry providers.
func NewMCPServerWithOptions(bundlePath string, opts Options) (*Server, error) {
	absPath, err := filepath.Abs(bundlePath)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve absolute path of bundle: %w", err)
	}

	b, err := parser.ParseBundle(context.Background(), absPath)
	if err != nil {
		return nil, fmt.Errorf("failed to parse OKF bundle: %w", err)
	}
	g := assembly.BuildGraph(b)

	caps := &sdk.ServerCapabilities{
		Logging: &sdk.LoggingCapabilities{},
	}
	caps.AddExtension(uiExtensionID, map[string]any{
		"mimeTypes": []string{uiMIMEType},
	})

	sdkServer := sdk.NewServer(
		&sdk.Implementation{
			Name:    "okf-server",
			Version: "1.0.0",
		},
		&sdk.ServerOptions{
			Capabilities: caps,
		},
	)

	prop := opts.Propagator
	if prop == nil {
		prop = telemetry.NewPropagator()
	}
	sdkServer.AddReceivingMiddleware(newOTelReceivingMiddleware(opts.TracerProvider, opts.MeterProvider, prop))

	s := &Server{
		bundlePath:    absPath,
		sdkServer:     sdkServer,
		watchDebounce: defaultWatchDebounce,
		propagator:    prop,
	}
	s.snapshot.Store(&bundleSnapshot{
		bundle:      b,
		graph:       g,
		searchTexts: buildSearchIndex(b),
	})

	s.registerCapabilities()

	return s, nil
}

// registerCapabilities registers resources, tools, and prompts with the MCP Server.
func (s *Server) registerCapabilities() {
	// 1. Resources: okf://index
	s.sdkServer.AddResource(&sdk.Resource{
		URI:         "okf://index",
		Name:        "OKF Bundle Index",
		MIMEType:    "text/markdown",
		Description: "List of all concepts in the OKF bundle",
	}, func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		snap := s.snapshot.Load()

		var indexBuilder strings.Builder
		bundleTitle := snap.bundle.Title
		if bundleTitle == "" {
			bundleTitle = "OKF Bundle Index"
		}
		_, _ = fmt.Fprintf(&indexBuilder, "# %s\n\n", bundleTitle)
		if bundleTitle != "OKF Bundle Index" {
			indexBuilder.WriteString("<!-- OKF Bundle Index -->\n")
		}
		if snap.bundle.Description != "" {
			indexBuilder.WriteString(snap.bundle.Description)
			indexBuilder.WriteString("\n\n")
		}
		if snap.bundle.OKFVersion != "" || snap.bundle.License != "" {
			ver := snap.bundle.OKFVersion
			if ver == "" {
				ver = "0.3"
			}
			_, _ = fmt.Fprintf(&indexBuilder, "- **OKF Version:** `%s`\n", ver)
			if snap.bundle.License != "" {
				_, _ = fmt.Fprintf(&indexBuilder, "- **License:** `%s`\n", snap.bundle.License)
			}
			indexBuilder.WriteString("\n")
		}
		ids := sortedValidConceptIDs(snap.bundle)
		for _, id := range ids {
			c := snap.bundle.Concepts[id]
			_, _ = fmt.Fprintf(&indexBuilder, "- [%s](okf://concept/%s) (%s): %s\n", c.Frontmatter.Title, c.ID, c.Frontmatter.Type, c.Frontmatter.Desc)
		}
		return &sdk.ReadResourceResult{
			Contents: []*sdk.ResourceContents{
				{
					URI:      "okf://index",
					MIMEType: "text/markdown",
					Text:     indexBuilder.String(),
				},
			},
		}, nil
	})

	// 2. Resource Template: okf://concept/{id}
	s.sdkServer.AddResourceTemplate(&sdk.ResourceTemplate{
		URITemplate: "okf://concept/{+id}",
		Name:        "OKF Concept Document",
		MIMEType:    "text/markdown",
		Description: "Raw OKF concept document including frontmatter and body",
	}, func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		snap := s.snapshot.Load()

		uri := req.Params.URI
		id := strings.TrimPrefix(uri, "okf://concept/")
		concept, exists := snap.bundle.GetConcept(id)
		if !exists {
			return nil, fmt.Errorf("concept %q not found", id)
		}
		content := formatRawConcept(concept)
		return &sdk.ReadResourceResult{
			Contents: []*sdk.ResourceContents{
				{
					URI:      uri,
					MIMEType: "text/markdown",
					Text:     content,
				},
			},
		}, nil
	})

	// 2b. UI App Resources and Graph JSON
	s.registerUIResources()

	// 3. Prompts: okf_concept_context
	s.sdkServer.AddPrompt(&sdk.Prompt{
		Name:        "okf_concept_context",
		Description: "Generate context for a concept and ask the model to analyze it",
		Arguments: []*sdk.PromptArgument{
			{
				Name:        "id",
				Description: "The ID of the concept to start the analysis from (e.g. tables/users)",
				Required:    true,
			},
			{
				Name:        "depth",
				Description: "Optional depth of links to traverse (default 2)",
				Required:    false,
			},
		},
	}, func(ctx context.Context, req *sdk.GetPromptRequest) (*sdk.GetPromptResult, error) {
		snap := s.snapshot.Load()

		id, ok := req.Params.Arguments["id"]
		if !ok || id == "" {
			return nil, fmt.Errorf("argument 'id' is required")
		}

		opts := assembly.DefaultOptions()
		if depthStr, ok := req.Params.Arguments["depth"]; ok && depthStr != "" {
			var d int
			if _, err := fmt.Sscanf(depthStr, "%d", &d); err == nil {
				opts.MaxDepth = d
			}
		}

		res, err := assembly.AssembleContext(snap.graph, id, opts)
		if err != nil {
			return nil, err
		}

		promptText := fmt.Sprintf("Analyze the following assembled context related to concept %q:\n\n%s\n\nProvide a comprehensive summary of this concept, its metadata, and how it relates to other concepts in the graph.", id, res.Context)

		return &sdk.GetPromptResult{
			Description: fmt.Sprintf("Analysis prompt for concept %q", id),
			Messages: []*sdk.PromptMessage{
				{
					Role: sdk.Role("user"),
					Content: &sdk.TextContent{
						Text: promptText,
					},
				},
			},
		}, nil
	})

	// 4. Tools
	commonToolAnnotation := &sdk.ToolAnnotations{
		DestructiveHint: new(false),
		IdempotentHint:  true,
		OpenWorldHint:   new(false),
		ReadOnlyHint:    true,
	}

	modelAndApp := []string{"model", "app"}

	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "list_concepts",
		Description: "List all concepts in the OKF bundle with their types and descriptions.",
		Annotations: commonToolAnnotation,
		Meta:        uiToolMetaWithEntrypoints(uiExplorerURI, modelAndApp, "OKF Explorer"),
	}, s.handleListConcepts)

	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "search_concepts",
		Description: "Search concepts in the OKF bundle by query (matching ID, title, description, or tags) or filter by type or tag.",
		Annotations: commonToolAnnotation,
		Meta:        uiToolMeta(uiExplorerURI, modelAndApp),
	}, s.handleSearchConcepts)

	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "get_concept",
		Description: "Retrieve a specific OKF concept document by its unique ID (e.g. tables/users).",
		Annotations: commonToolAnnotation,
	}, s.handleGetConcept)

	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "assemble_context",
		Description: "Build a pruned, cohesive context subset of the concept graph starting from a concept ID, traversing related links.",
		Annotations: commonToolAnnotation,
	}, s.handleAssembleContext)

	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "export_agent_skill",
		Description: "Compile the OKF bundle (or a filtered tag/type subset) into an AI Agent Skill (SKILL.md) for IDE coding agents.",
		Annotations: commonToolAnnotation,
	}, s.handleExportAgentSkill)

	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "ask_knowledge_base",
		Description: "Answer natural language questions grounded strictly against the OKF bundle concepts and attested computations.",
		Annotations: commonToolAnnotation,
	}, s.handleAskKnowledgeBase)

	s.registerAppOnlyTools(commonToolAnnotation)
}

// StartStdio starts the server using the standard input/output transport.
func (s *Server) StartStdio(ctx context.Context) error {
	if err := s.StartWatcher(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to start file watcher: %v\n", err)
	}
	ctx = withNetworkTransport(ctx, "pipe")
	transport := &sdk.StdioTransport{}
	return s.sdkServer.Run(ctx, transport)
}

func isAllowedLocalOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil {
		return false
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// IsLoopbackHost reports whether host is a loopback hostname or IP address
// (localhost, 127.0.0.0/8, or ::1).
func IsLoopbackHost(host string) bool {
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ValidateHTTPBind validates the HTTP listen address and ensures a bearer token
// is configured whenever the server binds to a non-loopback interface.
func ValidateHTTPBind(addr, token string) (isLoopback bool, err error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false, fmt.Errorf("invalid HTTP listen address %q: %w", addr, err)
	}
	isLoopback = IsLoopbackHost(host)
	if !isLoopback && strings.TrimSpace(token) == "" {
		return false, fmt.Errorf("refusing to bind MCP HTTP server to non-loopback address %q without a bearer token; set OKF_MCP_TOKEN (recommended) or pass --token", addr)
	}
	return isLoopback, nil
}

// isAllowedLoopbackHostHeader validates an HTTP Host header against loopback hosts
// to mitigate DNS rebinding attacks when the server is bound to loopback.
func isAllowedLoopbackHostHeader(hostHeader string) bool {
	if hostHeader == "" {
		return false
	}
	host := hostHeader
	if h, port, err := net.SplitHostPort(hostHeader); err == nil {
		if port == "" {
			return false
		}
		for i := 0; i < len(port); i++ {
			if port[i] < '0' || port[i] > '9' {
				return false
			}
		}
		if strings.HasPrefix(hostHeader, "[") && net.ParseIP(h) == nil {
			return false
		}
		host = h
	} else if strings.HasPrefix(hostHeader, "[") && strings.HasSuffix(hostHeader, "]") {
		inner := hostHeader[1 : len(hostHeader)-1]
		ip := net.ParseIP(inner)
		return ip != nil && ip.IsLoopback()
	} else if strings.Contains(hostHeader, ":") {
		ip := net.ParseIP(hostHeader)
		return ip != nil && ip.IsLoopback()
	}
	return IsLoopbackHost(host)
}

func (s *Server) httpHandler(loopbackOnly bool) http.Handler {
	handler := sdk.NewStreamableHTTPHandler(func(req *http.Request) *sdk.Server {
		return s.sdkServer
	}, nil)

	// Secure HTTP Handler with Host validation, CORS boundaries, and Bearer Token authentication
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Host header validation when bound to loopback (DNS rebinding protection)
		if loopbackOnly && !isAllowedLoopbackHostHeader(r.Host) {
			http.Error(w, "Forbidden host", http.StatusForbidden)
			return
		}

		// 2. CORS check
		origin := r.Header.Get("Origin")
		if origin != "" {
			// Restrict origin to localhost / local IP addresses
			if isAllowedLocalOrigin(origin) {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Access-Control-Allow-Credentials", "true")
				w.Header().Set("Access-Control-Expose-Headers", "Mcp-Session-Id")
				w.Header().Add("Vary", "Origin")
			} else {
				http.Error(w, "Forbidden origin", http.StatusForbidden)
				return
			}
		}

		if r.Method == "OPTIONS" {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, Mcp-Session-Id, MCP-Protocol-Version, traceparent, tracestate, baggage")
			w.WriteHeader(http.StatusOK)
			return
		}

		// 3. Bearer token authentication validation (Authorization header only)
		if s.Token != "" {
			var reqToken string
			if scheme, tok, ok := strings.Cut(r.Header.Get("Authorization"), " "); ok && strings.EqualFold(scheme, "Bearer") {
				reqToken = tok
			}

			if subtle.ConstantTimeCompare([]byte(reqToken), []byte(s.Token)) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="okf-mcp"`)
				http.Error(w, "Unauthorized: invalid or missing bearer token", http.StatusUnauthorized)
				return
			}
		}

		// 4. Extract W3C TraceContext and Baggage headers into request context
		reqCtx := r.Context()
		if s.propagator != nil {
			reqCtx = s.propagator.Extract(reqCtx, propagation.HeaderCarrier(r.Header))
		}
		reqCtx = withNetworkTransport(reqCtx, "tcp")

		handler.ServeHTTP(w, r.WithContext(reqCtx))
	})
}

// StartHTTP starts the server using HTTP transport (HTTP/streaming endpoint).
func (s *Server) StartHTTP(addr string) error {
	return s.StartHTTPContext(context.Background(), addr)
}

// StartHTTPContext starts the HTTP transport server and shuts it down gracefully when ctx is canceled.
func (s *Server) StartHTTPContext(ctx context.Context, addr string) error {
	loopbackOnly, err := ValidateHTTPBind(addr, s.Token)
	if err != nil {
		return err
	}

	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	if err := s.StartWatcher(watchCtx); err != nil {
		fmt.Fprintf(os.Stderr, "Warning: Failed to start file watcher: %v\n", err)
	}

	server := &http.Server{
		Addr:              addr,
		Handler:           s.httpHandler(loopbackOnly),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	if ctx.Done() != nil {
		go func() {
			<-ctx.Done()
			shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer shutdownCancel()
			_ = server.Shutdown(shutdownCtx)
		}()
	}

	err = server.ListenAndServe()
	if err == http.ErrServerClosed && ctx.Err() != nil {
		return nil
	}
	return err
}

// StartWatcher sets up fsnotify to monitor bundle updates in the background.
func (s *Server) StartWatcher(ctx context.Context) error {
	watcher, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}

	if _, err := addWatchDirs(watcher, s.bundlePath); err != nil {
		_ = watcher.Close()
		return err
	}

	debounce := s.watchDebounce
	if debounce <= 0 {
		debounce = defaultWatchDebounce
	}

	reloadCh := make(chan struct{}, 1)

	// Single background reload worker ensures at most one follow-up reload is queued
	// while watcher.Events stays continuously drained.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case _, ok := <-reloadCh:
				if !ok {
					return
				}
				if ctx.Err() != nil {
					return
				}
				s.reloadBundle()
			}
		}
	}()

	go func() {
		var (
			timer   *time.Timer
			timerCh <-chan time.Time
		)
		defer func() {
			if timer != nil {
				timer.Stop()
			}
			_ = watcher.Close()
			close(reloadCh)
		}()
		scheduleReload := func() {
			if timer == nil {
				timer = time.NewTimer(debounce)
			} else {
				timer.Reset(debounce)
			}
			timerCh = timer.C
		}
		for {
			select {
			case <-ctx.Done():
				return
			case event, ok := <-watcher.Events:
				if !ok {
					return
				}
				// Dynamically watch newly created non-hidden subdirectories.
				if event.Has(fsnotify.Create) {
					if info, statErr := os.Stat(event.Name); statErr == nil && info.IsDir() {
						if !strings.HasPrefix(info.Name(), ".") {
							if hasMD, _ := addWatchDirs(watcher, event.Name); hasMD {
								scheduleReload()
							}
						}
					}
				}
				if filepath.Ext(event.Name) == ".md" {
					if event.Has(fsnotify.Write) || event.Has(fsnotify.Create) || event.Has(fsnotify.Remove) || event.Has(fsnotify.Rename) {
						scheduleReload()
					}
				}
			case <-timerCh:
				timerCh = nil
				select {
				case reloadCh <- struct{}{}:
				default:
				}
			case err, ok := <-watcher.Errors:
				if !ok {
					return
				}
				fmt.Fprintf(os.Stderr, "Watcher error: %v\n", err)
			}
		}
	}()

	return nil
}

// addWatchDirs recursively registers non-hidden directories under rootDir with watcher
// and reports whether any Markdown files were encountered during the walk.
func addWatchDirs(watcher *fsnotify.Watcher, rootDir string) (bool, error) {
	rootDir = filepath.Clean(rootDir)
	hasMarkdown := false
	err := filepath.Walk(rootDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			if path != rootDir && errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if info.IsDir() {
			if path != rootDir && strings.HasPrefix(info.Name(), ".") {
				return filepath.SkipDir
			}
			if addErr := watcher.Add(path); addErr != nil {
				if path != rootDir && errors.Is(addErr, os.ErrNotExist) {
					return nil
				}
				return addErr
			}
			return nil
		}
		if filepath.Ext(path) == ".md" {
			hasMarkdown = true
		}
		return nil
	})
	return hasMarkdown, err
}

// reloadBundle parses the bundle root directory again to load modifications.
func (s *Server) reloadBundle() {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()

	b, err := parser.ParseBundle(context.Background(), s.bundlePath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Failed to reload bundle: %v\n", err)
		return
	}
	snap := &bundleSnapshot{
		bundle:      b,
		graph:       assembly.BuildGraph(b),
		searchTexts: buildSearchIndex(b),
	}
	if s.reloadHook != nil {
		s.reloadHook()
	}
	s.snapshot.Store(snap)
	fmt.Fprintln(os.Stderr, "Successfully reloaded OKF bundle in memory!")
}

// buildSearchIndex builds lowercase text caches to perform fast full-text querying.
func buildSearchIndex(b *bundle.Bundle) map[string]string {
	if b == nil {
		return make(map[string]string)
	}
	searchTexts := make(map[string]string, len(b.Concepts))
	for id, c := range b.Concepts {
		var builder strings.Builder
		builder.WriteString(id)
		builder.WriteByte(' ')
		builder.WriteString(c.Frontmatter.Title)
		builder.WriteByte(' ')
		builder.WriteString(c.Frontmatter.Desc)
		builder.WriteByte(' ')
		builder.WriteString(c.Body)
		for _, tag := range c.Frontmatter.Tags {
			builder.WriteByte(' ')
			builder.WriteString(tag)
		}

		searchTexts[id] = strings.ToLower(builder.String())
	}
	return searchTexts
}

// tokenize splits a text string into lowercase alphanumeric words.
func tokenize(text string) []string {
	lower := strings.ToLower(text)
	var tokens []string
	var current strings.Builder
	for _, r := range lower {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			current.WriteRune(r)
		} else {
			if current.Len() > 0 {
				tokens = append(tokens, current.String())
				current.Reset()
			}
		}
	}
	if current.Len() > 0 {
		tokens = append(tokens, current.String())
	}
	return tokens
}

// formatRawConcept formats the raw concept markdown representation (re-marshaled YAML frontmatter + body).
func formatRawConcept(c *bundle.Concept) string {
	fmBytes, err := yaml.Marshal(c.Frontmatter)
	if err != nil {
		return c.Body
	}
	return fmt.Sprintf("---\n%s---\n%s", string(fmBytes), c.Body)
}

// --- Tool Handlers ---

// ListConceptsArgs represents arguments for the list_concepts tool.
type ListConceptsArgs struct {
	ExcludeDeprecated *bool `json:"exclude_deprecated,omitempty" jsonschema:"optional flag to omit deprecated concepts"`
}

// ConceptSummary provides a concise overview of a concept.
type ConceptSummary struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Tags         []string `json:"tags,omitempty"`
	Status       string   `json:"status,omitempty"`
	TrustTier    string   `json:"trust_tier,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
}

// ListConceptsResult encapsulates the search response containing lists of concepts.
type ListConceptsResult struct {
	Concepts []ConceptSummary `json:"concepts"`
}

func sortedValidConceptIDs(b *bundle.Bundle) []string {
	if b == nil {
		return nil
	}
	ids := make([]string, 0, len(b.Concepts))
	for id, c := range b.Concepts {
		if c == nil || c.ParseError != "" {
			continue
		}
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// handleListConcepts returns a summary list of all available concepts in the bundle.
func (s *Server) handleListConcepts(ctx context.Context, req *sdk.CallToolRequest, args ListConceptsArgs) (*sdk.CallToolResult, ListConceptsResult, error) {
	snap := s.snapshot.Load()

	excludeDep := args.ExcludeDeprecated != nil && *args.ExcludeDeprecated
	list := make([]ConceptSummary, 0)
	for _, id := range sortedValidConceptIDs(snap.bundle) {
		c := snap.bundle.Concepts[id]
		if excludeDep && c.IsDeprecated() {
			continue
		}
		list = append(list, ConceptSummary{
			ID:           id,
			Type:         c.Frontmatter.Type,
			Title:        c.Frontmatter.Title,
			Description:  c.Frontmatter.Desc,
			Tags:         c.Frontmatter.Tags,
			Status:       string(c.Frontmatter.Status),
			TrustTier:    c.TrustTier(),
			SupersededBy: c.Frontmatter.SupersededBy,
		})
	}
	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: fmt.Sprintf("Found %d concepts in the bundle.", len(list)),
			},
		},
	}, ListConceptsResult{Concepts: list}, nil
}

// SearchConceptsArgs defines search criteria for searching/filtering concepts.
type SearchConceptsArgs struct {
	Query             string `json:"query,omitempty" jsonschema:"optional keyword query to match against ID, title, description, or tags"`
	Type              string `json:"type,omitempty" jsonschema:"optional concept type to filter by (e.g. BigQuery Table)"`
	Tag               string `json:"tag,omitempty" jsonschema:"optional tag to filter by"`
	ExcludeDeprecated *bool  `json:"exclude_deprecated,omitempty" jsonschema:"optional flag to omit deprecated concepts"`
}

// SearchConceptsResult encapsulates the search outcomes.
type SearchConceptsResult struct {
	Concepts []ConceptSummary `json:"concepts"`
}

// handleSearchConcepts executes searching and filtering based on the provided SearchConceptsArgs.
func (s *Server) handleSearchConcepts(ctx context.Context, req *sdk.CallToolRequest, args SearchConceptsArgs) (*sdk.CallToolResult, SearchConceptsResult, error) {
	snap := s.snapshot.Load()

	results := make([]ConceptSummary, 0)
	qTokens := tokenize(args.Query)
	filterType := strings.ToLower(args.Type)
	filterTag := strings.ToLower(args.Tag)
	excludeDep := args.ExcludeDeprecated != nil && *args.ExcludeDeprecated

	for _, id := range sortedValidConceptIDs(snap.bundle) {
		c := snap.bundle.Concepts[id]
		if excludeDep && c.IsDeprecated() {
			continue
		}
		if filterType != "" && strings.ToLower(c.Frontmatter.Type) != filterType {
			continue
		}

		if filterTag != "" {
			tagFound := false
			for _, t := range c.Frontmatter.Tags {
				if strings.ToLower(t) == filterTag {
					tagFound = true
					break
				}
			}
			if !tagFound {
				continue
			}
		}

		// Perform high-performance text search
		if len(qTokens) > 0 {
			matchAll := true
			textToSearch := snap.searchTexts[id]
			for _, qTok := range qTokens {
				if !strings.Contains(textToSearch, qTok) {
					matchAll = false
					break
				}
			}
			if !matchAll {
				continue
			}
		}

		results = append(results, ConceptSummary{
			ID:           id,
			Type:         c.Frontmatter.Type,
			Title:        c.Frontmatter.Title,
			Description:  c.Frontmatter.Desc,
			Tags:         c.Frontmatter.Tags,
			Status:       string(c.Frontmatter.Status),
			TrustTier:    c.TrustTier(),
			SupersededBy: c.Frontmatter.SupersededBy,
		})
	}

	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: fmt.Sprintf("Found %d search results.", len(results)),
			},
		},
	}, SearchConceptsResult{Concepts: results}, nil
}

// GetConceptArgs represents the target concept ID parameter.
type GetConceptArgs struct {
	ID string `json:"id" jsonschema:"the unique ID of the concept (e.g. tables/users)"`
}

// GetConceptResult provides the full content of a requested concept.
type GetConceptResult struct {
	ID            string            `json:"id"`
	Path          string            `json:"path"`
	Frontmatter   any               `json:"frontmatter"`
	Body          string            `json:"body"`
	TrustTier     string            `json:"trust_tier,omitempty"`
	ResolvedQuery string            `json:"resolved_query,omitempty"`
	Citations     []bundle.Citation `json:"citations,omitempty"`
}

// handleGetConcept retrieves a specific OKF concept document by its unique ID.
func (s *Server) handleGetConcept(ctx context.Context, req *sdk.CallToolRequest, args GetConceptArgs) (*sdk.CallToolResult, GetConceptResult, error) {
	snap := s.snapshot.Load()

	c, exists := snap.bundle.GetConcept(args.ID)
	if !exists {
		return nil, GetConceptResult{}, fmt.Errorf("concept %q not found", args.ID)
	}

	rawContent := formatRawConcept(c)

	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: rawContent,
			},
		},
	}, GetConceptResult{
		ID:            c.ID,
		Path:          c.Path,
		Frontmatter:   c.Frontmatter,
		Body:          c.Body,
		TrustTier:     c.TrustTier(),
		ResolvedQuery: c.ResolvedQuery(snap.bundle.Path),
		Citations:     c.Citations,
	}, nil
}

// AssembleContextArgs represents the parameters configuring relationship graph context building.
type AssembleContextArgs struct {
	ID            string  `json:"id" jsonschema:"the unique starting ID of the concept"`
	Depth         *int    `json:"depth,omitempty" jsonschema:"optional maximum depth of links to traverse (default 2)"`
	Direction     *string `json:"direction,omitempty" jsonschema:"optional direction of links to follow: outbound, inbound, bidirectional (default bidirectional)"`
	MaxTokens     *int    `json:"max_tokens,omitempty" jsonschema:"optional maximum token budget (default 4000, max 50000)"`
	TokenEncoding *string `json:"token_encoding,omitempty" jsonschema:"optional tokenizer encoding: o200k_base, cl100k_base, or heuristic (default o200k_base)"`
	MaxChars      *int    `json:"max_chars,omitempty" jsonschema:"optional maximum character budget (default 16000, max 200000)"`
	Format        *string `json:"format,omitempty" jsonschema:"optional format of assembled context: xml or markdown (default xml)"`
}

// AssembleContextResult contains the output text of the assembled context.
type AssembleContextResult struct {
	Context         string              `json:"context"`
	TotalTokens     int                 `json:"totalTokens"`
	TotalCharacters int                 `json:"totalCharacters"`
	Encoding        string              `json:"encoding"`
	Nodes           []assembly.NodeStat `json:"nodes"`
}

const (
	maxServerDepth  = 10
	maxServerChars  = 200000
	maxServerTokens = 50000
)

// handleAssembleContext builds a pruned, cohesive context subset starting from a concept ID.
func (s *Server) handleAssembleContext(ctx context.Context, req *sdk.CallToolRequest, args AssembleContextArgs) (*sdk.CallToolResult, AssembleContextResult, error) {
	snap := s.snapshot.Load()

	opts := assembly.DefaultOptions()

	if args.Depth != nil {
		d := *args.Depth
		if d < 0 {
			d = 0
		} else if d > maxServerDepth {
			d = maxServerDepth
		}
		opts.MaxDepth = d
	}
	if args.Direction != nil {
		opts.Direction = assembly.Direction(*args.Direction)
	}
	if args.TokenEncoding != nil && *args.TokenEncoding != "" {
		opts.TokenEncoding = *args.TokenEncoding
	}

	switch {
	case args.MaxTokens != nil && args.MaxChars == nil:
		mt := *args.MaxTokens
		if mt < 1 {
			mt = 1
		} else if mt > maxServerTokens {
			mt = maxServerTokens
		}
		opts.MaxTokens = mt
		opts.MaxCharacters = 0
	case args.MaxChars != nil && args.MaxTokens == nil:
		mc := *args.MaxChars
		if mc < 1 {
			mc = 1
		} else if mc > maxServerChars {
			mc = maxServerChars
		}
		opts.MaxCharacters = mc
		opts.MaxTokens = 0
	case args.MaxTokens != nil && args.MaxChars != nil:
		mt := *args.MaxTokens
		if mt < 1 {
			mt = 1
		} else if mt > maxServerTokens {
			mt = maxServerTokens
		}
		mc := *args.MaxChars
		if mc < 1 {
			mc = 1
		} else if mc > maxServerChars {
			mc = maxServerChars
		}
		opts.MaxTokens = mt
		opts.MaxCharacters = mc
	}
	if args.Format != nil {
		opts.Format = *args.Format
	}

	res, err := assembly.AssembleContext(snap.graph, args.ID, opts)
	if err != nil {
		return nil, AssembleContextResult{}, err
	}

	nodes := res.Nodes
	if nodes == nil {
		nodes = []assembly.NodeStat{}
	}

	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: res.Context,
			},
		},
	}, AssembleContextResult{
		Context:         res.Context,
		TotalTokens:     res.TotalTokens,
		TotalCharacters: res.TotalCharacters,
		Encoding:        res.Encoding,
		Nodes:           nodes,
	}, nil
}

// ExportAgentSkillArgs defines parameters for exporting an agent skill.
type ExportAgentSkillArgs struct {
	Name                *string `json:"name,omitempty" jsonschema:"optional skill name (e.g. finance-metrics)"`
	Description         *string `json:"description,omitempty" jsonschema:"optional description for agent activation"`
	Tag                 *string `json:"tag,omitempty" jsonschema:"optional tag to filter concepts"`
	Type                *string `json:"type,omitempty" jsonschema:"optional concept type to filter"`
	IncludeAttestations *bool   `json:"include_attestations,omitempty" jsonschema:"whether to include sanctioned computation queries (default true)"`
}

// ExportAgentSkillResult contains the generated SKILL.md.
type ExportAgentSkillResult struct {
	Name          string `json:"name"`
	SkillMarkdown string `json:"skillMarkdown"`
}

// handleExportAgentSkill compiles the OKF bundle into an Agent Skill.
func (s *Server) handleExportAgentSkill(ctx context.Context, req *sdk.CallToolRequest, args ExportAgentSkillArgs) (*sdk.CallToolResult, ExportAgentSkillResult, error) {
	snap := s.snapshot.Load()

	name := "okf-domain-knowledge"
	if args.Name != nil && *args.Name != "" {
		name = *args.Name
	}

	desc := ""
	if args.Description != nil {
		desc = *args.Description
	}

	var tags []string
	if args.Tag != nil && *args.Tag != "" {
		tags = []string{*args.Tag}
	}

	var types []string
	if args.Type != nil && *args.Type != "" {
		types = []string{*args.Type}
	}

	includeAttestations := true
	if args.IncludeAttestations != nil {
		includeAttestations = *args.IncludeAttestations
	}

	opts := skill.ExportOptions{
		Name:                name,
		Description:         desc,
		Tags:                tags,
		Types:               types,
		IncludeAttestations: includeAttestations,
	}

	rendered, err := skill.ExportBundleToSkill(snap.bundle, opts)
	if err != nil {
		return nil, ExportAgentSkillResult{}, err
	}

	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: rendered,
			},
		},
	}, ExportAgentSkillResult{Name: name, SkillMarkdown: rendered}, nil
}

// AskKnowledgeBaseArgs defines parameters for asking questions over the bundle.
type AskKnowledgeBaseArgs struct {
	Query       string  `json:"query" jsonschema:"the natural language question to ask"`
	SeedConcept *string `json:"seed_concept,omitempty" jsonschema:"optional seed concept ID"`
	Depth       *int    `json:"depth,omitempty" jsonschema:"optional traversal depth (default 2)"`
}

// AskKnowledgeBaseResult contains the grounded answer and citations.
type AskKnowledgeBaseResult struct {
	Query              string   `json:"query"`
	Answer             string   `json:"answer"`
	SeedConcept        string   `json:"seedConcept"`
	ReferencedConcepts []string `json:"referencedConcepts"`
	Attestations       []string `json:"attestations"`
	Offline            bool     `json:"offline,omitempty"`
}

// handleAskKnowledgeBase performs grounded Q&A over the OKF knowledge graph.
func (s *Server) handleAskKnowledgeBase(ctx context.Context, req *sdk.CallToolRequest, args AskKnowledgeBaseArgs) (*sdk.CallToolResult, AskKnowledgeBaseResult, error) {
	snap := s.snapshot.Load()

	seed := ""
	if args.SeedConcept != nil {
		seed = *args.SeedConcept
	}

	depth := assembly.DefaultOptions().MaxDepth
	if args.Depth != nil {
		depth = *args.Depth
		if depth < 0 {
			depth = 0
		} else if depth > maxServerDepth {
			depth = maxServerDepth
		}
	}

	opts := ai.AskOptions{
		Depth:       depth,
		SeedConcept: seed,
		Graph:       snap.graph,
	}

	res, err := ai.AskBundle(ctx, snap.bundle, args.Query, opts)
	if err != nil {
		return nil, AskKnowledgeBaseResult{}, err
	}

	refConcepts := res.ReferencedConcepts
	if refConcepts == nil {
		refConcepts = []string{}
	}
	attestations := res.Attestations
	if attestations == nil {
		attestations = []string{}
	}

	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: res.Answer,
			},
		},
	}, AskKnowledgeBaseResult{
		Query:              res.Query,
		Answer:             res.Answer,
		SeedConcept:        res.SeedConcept,
		ReferencedConcepts: refConcepts,
		Attestations:       attestations,
		Offline:            res.Offline,
	}, nil
}
