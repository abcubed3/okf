package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// newTestSession creates an in-memory connected MCP session against the sample testdata.
// It returns the session and a cancel function; the caller must call cancel() to clean up.
func newTestSession(t *testing.T) (*sdk.ClientSession, context.CancelFunc) {
	t.Helper()
	srv, err := NewMCPServer("../../../testdata/bundles/sample")
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())

	go func() { _ = srv.sdkServer.Run(ctx, serverTransport) }()

	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatalf("failed to connect client: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		cancel()
	})
	return session, cancel
}

func TestMCPServer(t *testing.T) {
	// Create a real server pointing to our testdata sample
	srv, err := NewMCPServer("../../../testdata/bundles/sample")
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	// Connect client and server via in-memory transport
	clientTransport, serverTransport := sdk.NewInMemoryTransports()

	// Start server in background
	ctx := t.Context()

	serverErrChan := make(chan error, 1)
	go func() {
		serverErrChan <- srv.sdkServer.Run(ctx, serverTransport)
	}()

	// Start client
	client := sdk.NewClient(&sdk.Implementation{Name: "test-client", Version: "1.0.0"}, nil)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("failed to connect client: %v", err)
	}
	defer func() { _ = session.Close() }()

	// 1. Test Tools list
	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("failed to list tools: %v", err)
	}
	if len(tools.Tools) != 8 {
		t.Errorf("expected 8 tools (6 model+app, 2 app-only), got %d", len(tools.Tools))
	}

	expectedDiscoveryUITools := map[string]string{
		"list_concepts":   uiExplorerURI,
		"search_concepts": uiExplorerURI,
	}
	expectedPlainModelTools := map[string]bool{
		"get_concept":        true,
		"assemble_context":   true,
		"export_agent_skill": true,
		"ask_knowledge_base": true,
	}
	expectedAppOnlyTools := map[string]bool{
		"get_bundle_graph": true,
		"validate_bundle":  true,
	}
	for _, tl := range tools.Tools {
		expectedURI, isDiscoveryUITool := expectedDiscoveryUITools[tl.Name]
		isPlainModelTool := expectedPlainModelTools[tl.Name]
		isAppOnly := expectedAppOnlyTools[tl.Name]
		if !isDiscoveryUITool && !isPlainModelTool && !isAppOnly {
			t.Errorf("unexpected tool: %s", tl.Name)
		}

		if tl.Annotations == nil {
			t.Errorf("tool %q has no annotations", tl.Name)
			continue
		}
		if tl.Annotations.DestructiveHint == nil || *tl.Annotations.DestructiveHint {
			t.Errorf("tool %q should be explicitly non-destructive", tl.Name)
		}
		if tl.Annotations.OpenWorldHint == nil || *tl.Annotations.OpenWorldHint {
			t.Errorf("tool %q should be explicitly closed-world", tl.Name)
		}
		if !tl.Annotations.IdempotentHint {
			t.Errorf("tool %q should be idempotent", tl.Name)
		}
		if !tl.Annotations.ReadOnlyHint {
			t.Errorf("tool %q should be read-only", tl.Name)
		}

		if isPlainModelTool {
			if _, hasUI := tl.Meta["ui"]; hasUI {
				t.Errorf("tool %q should omit _meta.ui, got %#v", tl.Name, tl.Meta["ui"])
			}
			continue
		}

		uiMeta, ok := tl.Meta["ui"].(map[string]any)
		if !ok {
			t.Errorf("tool %q missing _meta.ui map", tl.Name)
			continue
		}
		visRaw, _ := uiMeta["visibility"].([]any)
		if isDiscoveryUITool {
			if gotURI, _ := uiMeta["resourceUri"].(string); gotURI != expectedURI {
				t.Errorf("tool %q _meta.ui.resourceUri = %q, want %q", tl.Name, gotURI, expectedURI)
			}
			if len(visRaw) != 2 || visRaw[0] != "model" || visRaw[1] != "app" {
				t.Errorf("tool %q _meta.ui.visibility = %v, want [model app]", tl.Name, visRaw)
			}
		} else if isAppOnly {
			if len(visRaw) != 1 || visRaw[0] != "app" {
				t.Errorf("app-only tool %q _meta.ui.visibility = %v, want [app]", tl.Name, visRaw)
			}
			if _, hasURI := uiMeta["resourceUri"]; hasURI {
				t.Errorf("app-only tool %q should not declare resourceUri", tl.Name)
			}
		}
	}

	// 2. Test Resources list
	resources, err := session.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("failed to list resources: %v", err)
	}
	foundIndex := false
	for _, res := range resources.Resources {
		if res.URI == "okf://index" {
			foundIndex = true
			break
		}
	}
	if !foundIndex {
		t.Errorf("expected to find okf://index resource")
	}

	// 3. Test Read resource
	resResult, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "okf://index"})
	if err != nil {
		t.Fatalf("failed to read resource okf://index: %v", err)
	}
	if len(resResult.Contents) != 1 || !strings.Contains(resResult.Contents[0].Text, "OKF Bundle Index") {
		t.Errorf("unexpected content for okf://index resource")
	}

	// 4. Test Resource template read (e.g. okf://concept/tables/users)
	conceptRes, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: "okf://concept/tables/users"})
	if err != nil {
		t.Fatalf("failed to read concept resource: %v", err)
	}
	if len(conceptRes.Contents) != 1 || !strings.Contains(conceptRes.Contents[0].Text, "Users Table") {
		t.Errorf("unexpected content for concept resource tables/users")
	}

	// 5. Test Prompts list
	prompts, err := session.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatalf("failed to list prompts: %v", err)
	}
	if len(prompts.Prompts) != 1 || prompts.Prompts[0].Name != "okf_concept_context" {
		t.Errorf("expected 1 prompt okf_concept_context, got: %v", prompts.Prompts)
	}

	// 6. Test Get prompt
	promptResult, err := session.GetPrompt(ctx, &sdk.GetPromptParams{
		Name: "okf_concept_context",
		Arguments: map[string]string{
			"id":    "tables/users",
			"depth": "1",
		},
	})
	if err != nil {
		t.Fatalf("failed to get prompt: %v", err)
	}
	if len(promptResult.Messages) != 1 || !strings.Contains(promptResult.Messages[0].Content.(*sdk.TextContent).Text, "Analyze the following assembled context") {
		t.Errorf("unexpected prompt messages content: %v", promptResult.Messages)
	}

	// 7. Test CallTool - list_concepts
	listCallParams := &sdk.CallToolParams{
		Name: "list_concepts",
	}
	listCallResult, err := session.CallTool(ctx, listCallParams)
	if err != nil {
		t.Fatalf("failed to call list_concepts: %v", err)
	}
	if !strings.Contains(listCallResult.Content[0].(*sdk.TextContent).Text, "Found") {
		t.Errorf("unexpected list_concepts output: %s", listCallResult.Content[0].(*sdk.TextContent).Text)
	}

	// 8. Test CallTool - search_concepts (filter by type)
	searchCallParams := &sdk.CallToolParams{
		Name: "search_concepts",
		Arguments: map[string]any{
			"type": "BigQuery Table",
		},
	}
	searchCallResult, err := session.CallTool(ctx, searchCallParams)
	if err != nil {
		t.Fatalf("failed to call search_concepts: %v", err)
	}
	if !strings.Contains(searchCallResult.Content[0].(*sdk.TextContent).Text, "Found") {
		t.Errorf("unexpected search_concepts output: %s", searchCallResult.Content[0].(*sdk.TextContent).Text)
	}
}

func TestMCPServer_GetConcept(t *testing.T) {
	session, _ := newTestSession(t)
	ctx := context.Background()

	t.Run("existing concept", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name:      "get_concept",
			Arguments: map[string]any{"id": "tables/users"},
		})
		if err != nil {
			t.Fatalf("get_concept tool call failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("get_concept returned error: %v", result.Content)
		}
		text := result.Content[0].(*sdk.TextContent).Text
		if !strings.Contains(text, "Users Table") {
			t.Errorf("expected 'Users Table' in response, got: %s", text)
		}
		// Should include frontmatter
		if !strings.Contains(text, "type:") {
			t.Errorf("expected frontmatter in response, got: %s", text)
		}
	})

	t.Run("nonexistent concept", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name:      "get_concept",
			Arguments: map[string]any{"id": "nonexistent/concept"},
		})
		if err != nil {
			// Some SDK implementations return protocol errors
			return
		}
		// Either IsError is set or the text contains "not found"
		if !result.IsError {
			text := result.Content[0].(*sdk.TextContent).Text
			if !strings.Contains(strings.ToLower(text), "not found") {
				t.Errorf("expected 'not found' for missing concept, got: %s", text)
			}
		}
	})
}

func TestMCPServer_AssembleContext(t *testing.T) {
	session, _ := newTestSession(t)
	ctx := context.Background()

	t.Run("basic assembly", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "assemble_context",
			Arguments: map[string]any{
				"id": "tables/users",
			},
		})
		if err != nil {
			t.Fatalf("assemble_context tool call failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("assemble_context returned error: %v", result.Content)
		}
		text := result.Content[0].(*sdk.TextContent).Text
		if text == "" {
			t.Error("expected non-empty assembled context")
		}
	})

	t.Run("with depth constraint", func(t *testing.T) {
		depth := 1
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "assemble_context",
			Arguments: map[string]any{
				"id":    "tables/users",
				"depth": float64(depth),
			},
		})
		if err != nil {
			t.Fatalf("assemble_context with depth failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("assemble_context with depth returned error")
		}
	})

	t.Run("with markdown format", func(t *testing.T) {
		format := "markdown"
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "assemble_context",
			Arguments: map[string]any{
				"id":     "tables/users",
				"format": format,
			},
		})
		if err != nil {
			t.Fatalf("assemble_context with markdown format failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("assemble_context with markdown format returned error")
		}
	})

	t.Run("with char budget", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "assemble_context",
			Arguments: map[string]any{
				"id":        "tables/users",
				"max_chars": float64(500),
			},
		})
		if err != nil {
			t.Fatalf("assemble_context with char budget failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("assemble_context with char budget returned error")
		}
		text := result.Content[0].(*sdk.TextContent).Text
		// With a tight char budget, the output should still be valid
		if len(text) == 0 {
			t.Error("expected non-empty response even with tight budget")
		}
	})

	t.Run("with max_tokens and token_encoding", func(t *testing.T) {
		for _, enc := range []string{"o200k_base", "cl100k_base", "heuristic"} {
			result, err := session.CallTool(ctx, &sdk.CallToolParams{
				Name: "assemble_context",
				Arguments: map[string]any{
					"id":             "tables/users",
					"max_tokens":     float64(2000),
					"token_encoding": enc,
				},
			})
			if err != nil {
				t.Fatalf("assemble_context(%s) failed: %v", enc, err)
			}
			if result.IsError {
				t.Fatalf("assemble_context(%s) returned error: %v", enc, result.Content)
			}
			rawJSON, err := json.Marshal(result.StructuredContent)
			if err != nil {
				t.Fatalf("marshal structured content: %v", err)
			}
			var parsed AssembleContextResult
			if err := json.Unmarshal(rawJSON, &parsed); err != nil {
				t.Fatalf("unmarshal AssembleContextResult: %v", err)
			}
			if parsed.Encoding != enc {
				t.Errorf("encoding = %q, want %q", parsed.Encoding, enc)
			}
			if parsed.TotalTokens <= 0 || parsed.TotalTokens > 2000 {
				t.Errorf("%s: totalTokens = %d, want in (0, 2000]", enc, parsed.TotalTokens)
			}
		}
	})

	t.Run("max_tokens server cap clamping", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "assemble_context",
			Arguments: map[string]any{
				"id":         "tables/users",
				"max_tokens": float64(999999),
			},
		})
		if err != nil {
			t.Fatalf("assemble_context with huge max_tokens failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("assemble_context with huge max_tokens returned error: %v", result.Content)
		}
		rawJSON, err := json.Marshal(result.StructuredContent)
		if err != nil {
			t.Fatalf("marshal structured content: %v", err)
		}
		var parsed AssembleContextResult
		if err := json.Unmarshal(rawJSON, &parsed); err != nil {
			t.Fatalf("unmarshal AssembleContextResult: %v", err)
		}
		if parsed.Encoding != "o200k_base" {
			t.Errorf("default encoding = %q, want o200k_base", parsed.Encoding)
		}
		if parsed.TotalTokens > maxServerTokens {
			t.Errorf("totalTokens = %d exceeds maxServerTokens (%d)", parsed.TotalTokens, maxServerTokens)
		}
	})

	t.Run("unknown token_encoding returns error", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "assemble_context",
			Arguments: map[string]any{
				"id":             "tables/users",
				"token_encoding": "invalid_encoding",
			},
		})
		if err != nil {
			return // protocol error is acceptable
		}
		if !result.IsError {
			t.Errorf("expected IsError=true for unknown token_encoding")
		}
	})

	t.Run("nonexistent start concept", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name: "assemble_context",
			Arguments: map[string]any{
				"id": "nonexistent/concept",
			},
		})
		if err != nil {
			return // protocol error is acceptable
		}
		// Either the result is an error or has an error message
		if !result.IsError {
			text := result.Content[0].(*sdk.TextContent).Text
			if !strings.Contains(strings.ToLower(text), "not found") && !strings.Contains(strings.ToLower(text), "error") {
				t.Logf("assemble_context nonexistent concept response: %s", text)
			}
		}
	})
}

func TestMCPServer_SearchConcepts(t *testing.T) {
	session, _ := newTestSession(t)
	ctx := context.Background()

	t.Run("search by query keyword", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name:      "search_concepts",
			Arguments: map[string]any{"query": "users"},
		})
		if err != nil {
			t.Fatalf("search_concepts by query failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("search_concepts returned error")
		}
		text := result.Content[0].(*sdk.TextContent).Text
		if !strings.Contains(text, "Found") {
			t.Errorf("expected 'Found' in search results, got: %s", text)
		}
	})

	t.Run("search by tag", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name:      "search_concepts",
			Arguments: map[string]any{"tag": "ecommerce"},
		})
		if err != nil {
			t.Fatalf("search_concepts by tag failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("search_concepts by tag returned error")
		}
		text := result.Content[0].(*sdk.TextContent).Text
		if !strings.Contains(text, "Found") {
			t.Errorf("expected 'Found' in tag search results, got: %s", text)
		}
	})

	t.Run("search with no matches", func(t *testing.T) {
		result, err := session.CallTool(ctx, &sdk.CallToolParams{
			Name:      "search_concepts",
			Arguments: map[string]any{"query": "zzz_definitely_no_match_xyz"},
		})
		if err != nil {
			t.Fatalf("search_concepts failed: %v", err)
		}
		if result.IsError {
			t.Fatalf("search_concepts returned error for empty results")
		}
		text := result.Content[0].(*sdk.TextContent).Text
		if !strings.Contains(text, "Found 0") {
			t.Errorf("expected 'Found 0' for no-match query, got: %s", text)
		}
	})
}

func TestMCPServer_InvalidBundle(t *testing.T) {
	_, err := NewMCPServer("/nonexistent/path/that/does/not/exist")
	if err == nil {
		t.Error("expected error when creating server with nonexistent bundle path")
	}
}

func TestMCPServer_ExportAgentSkill(t *testing.T) {
	session, _ := newTestSession(t)
	ctx := context.Background()

	result, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name: "export_agent_skill",
		Arguments: map[string]any{
			"name": "sample-skill",
		},
	})
	if err != nil {
		t.Fatalf("export_agent_skill tool call failed: %v", err)
	}
	if result.IsError {
		t.Fatalf("export_agent_skill returned error: %v", result.Content)
	}

	text := result.Content[0].(*sdk.TextContent).Text
	if !strings.Contains(text, "name: sample-skill") {
		t.Errorf("expected skill frontmatter with 'name: sample-skill', got: %s", text)
	}
	if !strings.Contains(text, "Users Table") {
		t.Errorf("expected Users Table to be included in exported skill")
	}
}

func TestMCPServer_AskKnowledgeBase(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	session, _ := newTestSession(t)
	ctx := context.Background()

	result, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name: "ask_knowledge_base",
		Arguments: map[string]any{
			"query": "Where are users stored?",
		},
	})
	if err != nil {
		t.Fatalf("ask_knowledge_base tool call failed: %v", err)
	}
	if result.IsError {
		t.Fatalf("ask_knowledge_base returned error: %v", result.Content)
	}

	text := result.Content[0].(*sdk.TextContent).Text
	if !strings.Contains(text, "tables/users") {
		t.Errorf("expected answer to reference tables/users, got: %s", text)
	}
	if strings.Contains(text, "GEMINI_API_KEY") {
		t.Errorf("expected answer text not to contain GEMINI_API_KEY hint, got: %s", text)
	}

	raw, err := json.Marshal(result.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var out AskKnowledgeBaseResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal AskKnowledgeBaseResult: %v", err)
	}
	if !out.Offline {
		t.Errorf("expected StructuredContent offline = true, got %+v", out)
	}
	if strings.Contains(out.Answer, "GEMINI_API_KEY") {
		t.Errorf("expected StructuredContent answer not to contain GEMINI_API_KEY hint, got: %s", out.Answer)
	}
}

func TestMCPServer_AskKnowledgeBase_UsesCachedGraphAndConcurrentSafe(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")

	srv, err := NewMCPServer("../../../testdata/bundles/sample")
	if err != nil {
		t.Fatalf("failed to create server: %v", err)
	}

	seed := "tables/users"
	depth := 1

	snap := srv.snapshot.Load()
	node, ok := snap.graph.Nodes[seed]
	if !ok {
		t.Fatalf("expected %q in cached server graph", seed)
	}
	if len(node.OutLinks)+len(node.InLinks) == 0 {
		t.Fatalf("expected %q to have at least one edge in cached server graph", seed)
	}

	// Remove all links from concept bodies after server initialization.
	// If handleAskKnowledgeBase rebuilt the graph instead of reusing snap.graph,
	// only the seed concept itself would be returned.
	for _, c := range snap.bundle.Concepts {
		c.Body = "Mutated body with no markdown links."
		c.Frontmatter.SupersededBy = ""
	}

	ctx := context.Background()
	args := AskKnowledgeBaseArgs{
		Query:       "Where are users stored?",
		SeedConcept: &seed,
		Depth:       &depth,
	}

	_, singleOut, err := srv.handleAskKnowledgeBase(ctx, nil, args)
	if err != nil {
		t.Fatalf("handleAskKnowledgeBase() error = %v", err)
	}
	if len(singleOut.ReferencedConcepts) <= 1 {
		t.Fatalf("expected cached s.graph neighbors to be traversed, got only %v", singleOut.ReferencedConcepts)
	}

	const workers = 16
	const iters = 5
	errCh := make(chan error, workers*iters)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for range iters {
				_, out, callErr := srv.handleAskKnowledgeBase(ctx, nil, args)
				if callErr != nil {
					errCh <- callErr
					return
				}
				if len(out.ReferencedConcepts) <= 1 {
					errCh <- fmt.Errorf("expected >1 referenced concepts, got %v", out.ReferencedConcepts)
					return
				}
			}
		})
	}
	wg.Wait()
	close(errCh)

	for callErr := range errCh {
		t.Errorf("concurrent handleAskKnowledgeBase failed: %v", callErr)
	}
}

func TestMCPServer_DiscoveryOnlyUIMetadata(t *testing.T) {
	session, _ := newTestSession(t)
	ctx := context.Background()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}

	byName := make(map[string]*sdk.Tool, len(tools.Tools))
	for _, tl := range tools.Tools {
		byName[tl.Name] = tl
	}

	for _, name := range []string{"list_concepts", "search_concepts"} {
		tl, ok := byName[name]
		if !ok {
			t.Fatalf("missing discovery tool %q", name)
		}
		uiMeta, ok := tl.Meta["ui"].(map[string]any)
		if !ok {
			t.Fatalf("discovery tool %q missing _meta.ui", name)
		}
		if gotURI, _ := uiMeta["resourceUri"].(string); gotURI != uiExplorerURI {
			t.Errorf("discovery tool %q _meta.ui.resourceUri = %q, want %q", name, gotURI, uiExplorerURI)
		}
		visRaw, _ := uiMeta["visibility"].([]any)
		if len(visRaw) != 2 || visRaw[0] != "model" || visRaw[1] != "app" {
			t.Errorf("discovery tool %q _meta.ui.visibility = %v, want [model app]", name, visRaw)
		}
	}

	if _, ok := byName["list_concepts"].Meta["com.google.antigravity/ui"].(map[string]any); !ok {
		t.Errorf("list_concepts should preserve com.google.antigravity/ui entrypoints")
	}

	for _, name := range []string{"get_concept", "assemble_context", "export_agent_skill", "ask_knowledge_base"} {
		tl, ok := byName[name]
		if !ok {
			t.Fatalf("missing model tool %q", name)
		}
		if tl.Meta != nil {
			if _, hasUI := tl.Meta["ui"]; hasUI {
				t.Errorf("tool %q should omit _meta.ui to avoid repeated UI renders, got %#v", name, tl.Meta["ui"])
			}
		}
	}

	for _, name := range []string{"get_bundle_graph", "validate_bundle"} {
		tl, ok := byName[name]
		if !ok {
			t.Fatalf("missing app-only tool %q", name)
		}
		uiMeta, ok := tl.Meta["ui"].(map[string]any)
		if !ok {
			t.Fatalf("app-only tool %q missing _meta.ui", name)
		}
		visRaw, _ := uiMeta["visibility"].([]any)
		if len(visRaw) != 1 || visRaw[0] != "app" {
			t.Errorf("app-only tool %q _meta.ui.visibility = %v, want [app]", name, visRaw)
		}
		if _, hasURI := uiMeta["resourceUri"]; hasURI {
			t.Errorf("app-only tool %q should not declare resourceUri", name)
		}
	}
}

func TestStartWatcher_DotPrefixedRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), ".okf-bundle")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatalf("MkdirAll .git failed: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".hidden"), 0o755); err != nil {
		t.Fatalf("MkdirAll .hidden failed: %v", err)
	}
	seedPath := filepath.Join(root, "seed.md")
	writeConceptFile(t, seedPath, "Seed Concept", "Initial seed", "seed-v0")

	srv, err := NewMCPServer(root)
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}
	srv.watchDebounce = 30 * time.Millisecond

	var reloadCount atomic.Int64
	srv.reloadHook = func() {
		reloadCount.Add(1)
	}

	if err := srv.StartWatcher(t.Context()); err != nil {
		t.Fatalf("StartWatcher failed: %v", err)
	}

	// Edits inside hidden subdirectories should not trigger reloads.
	writeConceptFile(t, filepath.Join(root, ".git", "ignored.md"), "Git Ignored", "Should be skipped", "git-body")
	writeConceptFile(t, filepath.Join(root, ".hidden", "ignored.md"), "Hidden Ignored", "Should be skipped", "hidden-body")
	time.Sleep(4 * srv.watchDebounce)
	if got := reloadCount.Load(); got != 0 {
		t.Fatalf("expected 0 reloads for edits in hidden subdirectories, got %d", got)
	}

	// Editing a file inside the dot-prefixed root should trigger a live reload.
	writeConceptFile(t, seedPath, "Seed Concept", "Updated seed", "seed-v1")
	waitForCondition(t, 3*time.Second, "dot-prefixed root edit to reload", func() bool {
		_, got, err := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: "seed"})
		return err == nil && strings.Contains(got.Body, "seed-v1")
	})

	if got := reloadCount.Load(); got < 1 {
		t.Errorf("expected at least 1 reload for dot-prefixed root edit, got %d", got)
	}
}

func TestStartWatcher_NewSubdirectory(t *testing.T) {
	root := t.TempDir()
	writeConceptFile(t, filepath.Join(root, "seed.md"), "Seed Concept", "Initial seed", "seed-body")

	srv, err := NewMCPServer(root)
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}
	srv.watchDebounce = 30 * time.Millisecond

	var reloadCount atomic.Int64
	srv.reloadHook = func() {
		reloadCount.Add(1)
	}

	if err := srv.StartWatcher(t.Context()); err != nil {
		t.Fatalf("StartWatcher failed: %v", err)
	}

	// Creating a hidden subdirectory and writing a markdown file inside it should not trigger reloads.
	hiddenDir := filepath.Join(root, ".hidden", "nested")
	if err := os.MkdirAll(hiddenDir, 0o755); err != nil {
		t.Fatalf("MkdirAll hiddenDir failed: %v", err)
	}
	writeConceptFile(t, filepath.Join(hiddenDir, "secret.md"), "Secret", "Hidden concept", "secret-body")
	time.Sleep(4 * srv.watchDebounce)
	if got := reloadCount.Load(); got != 0 {
		t.Fatalf("expected 0 reloads for new hidden subdirectory, got %d", got)
	}

	// Creating and immediately removing a transient directory should not disrupt the watcher.
	transientDir := filepath.Join(root, "transient")
	if err := os.MkdirAll(transientDir, 0o755); err == nil {
		_ = os.RemoveAll(transientDir)
	}

	// Creating a nested non-hidden subdirectory and writing a markdown file inside it should reload.
	subDir := filepath.Join(root, "domain", "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("MkdirAll subDir failed: %v", err)
	}
	nestedPath := filepath.Join(subDir, "metric.md")
	writeConceptFile(t, nestedPath, "Nested Metric", "Created in new subdir", "nested-v1")

	waitForCondition(t, 3*time.Second, "new subdirectory concept to load", func() bool {
		_, got, err := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: "domain/sub/metric"})
		return err == nil && strings.Contains(got.Body, "nested-v1")
	})

	// Subsequent edits inside the newly watched subdirectory should also trigger reloads.
	writeConceptFile(t, nestedPath, "Nested Metric", "Updated in new subdir", "nested-v2")
	waitForCondition(t, 3*time.Second, "subsequent edit in new subdirectory to reload", func() bool {
		_, got, err := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: "domain/sub/metric"})
		return err == nil && strings.Contains(got.Body, "nested-v2")
	})
}

func TestStartWatcher_RenameMarkdownFile(t *testing.T) {
	root := t.TempDir()
	aPath := filepath.Join(root, "a.md")
	writeConceptFile(t, aPath, "Concept A", "To be renamed", "body-a")
	writeConceptFile(t, filepath.Join(root, "keep.md"), "Concept Keep", "Remains", "body-keep")

	srv, err := NewMCPServer(root)
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}
	srv.watchDebounce = 30 * time.Millisecond

	var reloadCount atomic.Int64
	srv.reloadHook = func() {
		reloadCount.Add(1)
	}

	if err := srv.StartWatcher(t.Context()); err != nil {
		t.Fatalf("StartWatcher failed: %v", err)
	}

	if _, _, err := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: "a"}); err != nil {
		t.Fatalf("expected concept 'a' to exist before rename: %v", err)
	}

	if err := os.Rename(aPath, filepath.Join(root, "a.md.bak")); err != nil {
		t.Fatalf("Rename failed: %v", err)
	}

	waitForCondition(t, 3*time.Second, "renamed markdown file 'a' to be removed from bundle", func() bool {
		_, res, err := srv.handleListConcepts(context.Background(), nil, ListConceptsArgs{})
		if err != nil || len(res.Concepts) != 1 {
			return false
		}
		_, _, getErr := srv.handleGetConcept(context.Background(), nil, GetConceptArgs{ID: "a"})
		return getErr != nil
	})

	if got := reloadCount.Load(); got < 1 {
		t.Errorf("expected at least 1 reload after renaming a.md to a.md.bak, got %d", got)
	}
}
