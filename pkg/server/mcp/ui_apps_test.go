package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/abcubed3/okf/pkg/server/mcp/ui"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func newTestSessionForBundle(t *testing.T, bundlePath string, clientOpts *sdk.ClientOptions) (*Server, *sdk.ClientSession) {
	t.Helper()
	srv, err := NewMCPServer(bundlePath)
	if err != nil {
		t.Fatalf("failed to create server for %s: %v", bundlePath, err)
	}

	clientTransport, serverTransport := sdk.NewInMemoryTransports()
	ctx, cancel := context.WithCancel(context.Background())

	go func() { _ = srv.sdkServer.Run(ctx, serverTransport) }()

	client := sdk.NewClient(&sdk.Implementation{Name: "ui-test-client", Version: "1.0.0"}, clientOpts)
	session, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		cancel()
		t.Fatalf("failed to connect client: %v", err)
	}
	t.Cleanup(func() {
		_ = session.Close()
		cancel()
	})
	return srv, session
}

func TestMCPApps_CapabilityNegotiation(t *testing.T) {
	caps := &sdk.ClientCapabilities{}
	caps.AddExtension(uiExtensionID, map[string]any{
		"mimeTypes": []string{uiMIMEType},
	})

	_, session := newTestSessionForBundle(t, "../../../testdata/bundles/sample", &sdk.ClientOptions{
		Capabilities: caps,
	})

	initRes := session.InitializeResult()
	if initRes == nil || initRes.Capabilities == nil || initRes.Capabilities.Extensions == nil {
		t.Fatalf("expected server Extensions capabilities in InitializeResult")
	}
	if initRes.Capabilities.Logging == nil {
		t.Errorf("expected server Logging capability to be preserved")
	}
	rawExt, ok := initRes.Capabilities.Extensions[uiExtensionID].(map[string]any)
	if !ok {
		t.Fatalf("expected %q extension capability, got %#v", uiExtensionID, initRes.Capabilities.Extensions)
	}
	mimes, ok := rawExt["mimeTypes"].([]any)
	if !ok || len(mimes) != 1 || mimes[0] != uiMIMEType {
		t.Fatalf("expected mimeTypes [%s], got %#v", uiMIMEType, rawExt["mimeTypes"])
	}
}

func TestMCPApps_TextOnlyClientFallback(t *testing.T) {
	_, session := newTestSessionForBundle(t, "../../../testdata/bundles/sample", nil)
	ctx := context.Background()

	calls := []sdk.CallToolParams{
		{Name: "list_concepts"},
		{Name: "search_concepts", Arguments: map[string]any{"query": "users"}},
		{Name: "get_concept", Arguments: map[string]any{"id": "tables/users"}},
		{Name: "assemble_context", Arguments: map[string]any{"id": "tables/users"}},
		{Name: "export_agent_skill", Arguments: map[string]any{"name": "fallback-skill"}},
		{Name: "ask_knowledge_base", Arguments: map[string]any{"query": "Where are users stored?"}},
	}

	for _, call := range calls {
		res, err := session.CallTool(ctx, &call)
		if err != nil {
			t.Fatalf("tool %s failed: %v", call.Name, err)
		}
		if res.IsError {
			t.Fatalf("tool %s returned error: %#v", call.Name, res.Content)
		}
		if len(res.Content) == 0 {
			t.Fatalf("tool %s returned empty Content", call.Name)
		}
		txt := res.Content[0].(*sdk.TextContent).Text
		if strings.Contains(strings.ToLower(txt), "<!doctype html") {
			t.Errorf("tool %s leaked HTML into text-only TextContent", call.Name)
		}
		if res.StructuredContent == nil {
			t.Errorf("tool %s returned nil StructuredContent", call.Name)
		}
	}
}

func TestMCPApps_UIResourcesAndCSP(t *testing.T) {
	_, session := newTestSessionForBundle(t, "../../../testdata/bundles/v0_3-example", nil)
	ctx := context.Background()

	resources, err := session.ListResources(ctx, nil)
	if err != nil {
		t.Fatalf("ListResources failed: %v", err)
	}

	expectedUI := map[string]string{
		uiExplorerURI:  "explorer",
		uiAssemblerURI: "assembler",
		uiQAURI:        "qa",
		uiSkillURI:     "skill",
	}

	seen := make(map[string]*sdk.Resource)
	for _, r := range resources.Resources {
		seen[r.URI] = r
	}

	if _, ok := seen[graphJSONURI]; !ok {
		t.Fatalf("expected %s in ListResources", graphJSONURI)
	}

	for uri, view := range expectedUI {
		resMeta, ok := seen[uri]
		if !ok {
			t.Fatalf("expected resource %s in ListResources", uri)
		}
		if resMeta.MIMEType != uiMIMEType {
			t.Errorf("resource %s MIMEType = %q, want %q", uri, resMeta.MIMEType, uiMIMEType)
		}
		assertStrictCSPMeta(t, uri, resMeta.Meta)

		readRes, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: uri})
		if err != nil {
			t.Fatalf("ReadResource(%s) failed: %v", uri, err)
		}
		if len(readRes.Contents) != 1 {
			t.Fatalf("ReadResource(%s) expected 1 content, got %d", uri, len(readRes.Contents))
		}
		contents := readRes.Contents[0]
		if contents.MIMEType != uiMIMEType {
			t.Errorf("ReadResource(%s) MIMEType = %q, want %q", uri, contents.MIMEType, uiMIMEType)
		}
		assertStrictCSPMeta(t, uri, contents.Meta)

		html := contents.Text
		if !strings.Contains(html, `data-initial-view="`+view+`"`) {
			t.Errorf("ReadResource(%s) HTML missing data-initial-view=%q", uri, view)
		}
		lower := strings.ToLower(html)
		cdnPatterns := []*regexp.Regexp{
			regexp.MustCompile(`<script[^>]*\bsrc\s*=`),
			regexp.MustCompile(`<link\b`),
			regexp.MustCompile(`<img[^>]*\bsrc\s*=\s*["']?https?:`),
			regexp.MustCompile(`@import\b`),
			regexp.MustCompile(`\bfetch\s*\(`),
		}
		for _, pat := range cdnPatterns {
			if pat.MatchString(lower) {
				t.Errorf("ReadResource(%s) HTML matched disallowed external/network pattern %q", uri, pat.String())
			}
		}
		if len(html) >= 2*1024*1024 {
			t.Errorf("ReadResource(%s) payload too large: %d bytes", uri, len(html))
		}
	}
}

func assertStrictCSPMeta(t *testing.T, uri string, meta sdk.Meta) {
	t.Helper()
	uiObj, ok := meta["ui"].(map[string]any)
	if !ok {
		t.Fatalf("%s missing _meta.ui", uri)
	}
	if prefersBorder, _ := uiObj["prefersBorder"].(bool); !prefersBorder {
		t.Errorf("%s expected _meta.ui.prefersBorder=true", uri)
	}
	csp, ok := uiObj["csp"].(map[string]any)
	if !ok {
		t.Fatalf("%s missing _meta.ui.csp", uri)
	}
	for _, field := range []string{"resourceDomains", "connectDomains", "frameDomains"} {
		arr, ok := csp[field].([]any)
		if !ok {
			t.Errorf("%s csp.%s missing or non-array: %#v", uri, field, csp[field])
			continue
		}
		if len(arr) != 0 {
			t.Errorf("%s csp.%s expected empty, got %#v", uri, field, arr)
		}
	}
}

func TestMCPApps_GraphResourceAndTool(t *testing.T) {
	_, session := newTestSessionForBundle(t, "../../../testdata/bundles/v0_3-example", nil)
	ctx := context.Background()

	res, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: graphJSONURI})
	if err != nil {
		t.Fatalf("ReadResource(%s) failed: %v", graphJSONURI, err)
	}
	if len(res.Contents) != 1 || res.Contents[0].MIMEType != "application/json" {
		t.Fatalf("unexpected graph.json resource contents: %#v", res.Contents)
	}

	var graphFromResource GetBundleGraphResult
	if err := json.Unmarshal([]byte(res.Contents[0].Text), &graphFromResource); err != nil {
		t.Fatalf("failed to unmarshal graph.json: %v", err)
	}
	if len(graphFromResource.Nodes) < 2 {
		t.Fatalf("expected >= 2 nodes in v0_3-example, got %d", len(graphFromResource.Nodes))
	}
	if len(graphFromResource.Edges) == 0 {
		t.Errorf("expected at least one edge in v0_3-example")
	}

	foundComp := false
	for _, n := range graphFromResource.Nodes {
		if n.ID == "computations/mrr" {
			foundComp = true
			if n.Runtime != "bigquery" {
				t.Errorf("computations/mrr runtime = %q, want bigquery", n.Runtime)
			}
			if n.TrustTier != "human-reviewed" {
				t.Errorf("computations/mrr trust_tier = %q, want human-reviewed", n.TrustTier)
			}
		}
	}
	if !foundComp {
		t.Errorf("expected computations/mrr node in graph")
	}

	toolRes, err := session.CallTool(ctx, &sdk.CallToolParams{
		Name:      "get_bundle_graph",
		Arguments: map[string]any{},
	})
	if err != nil {
		t.Fatalf("get_bundle_graph failed: %v", err)
	}
	rawJSON, err := json.Marshal(toolRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	var graphFromTool GetBundleGraphResult
	if err := json.Unmarshal(rawJSON, &graphFromTool); err != nil {
		t.Fatalf("unmarshal get_bundle_graph result: %v", err)
	}
	if len(graphFromTool.Nodes) != len(graphFromResource.Nodes) || len(graphFromTool.Edges) != len(graphFromResource.Edges) {
		t.Errorf("get_bundle_graph mismatch with okf://graph.json")
	}
}

func TestMCPApps_ValidateBundleTool(t *testing.T) {
	t.Run("sample bundle reports conformance warnings", func(t *testing.T) {
		_, session := newTestSessionForBundle(t, "../../../testdata/bundles/sample", nil)
		res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
			Name:      "validate_bundle",
			Arguments: map[string]any{},
		})
		if err != nil {
			t.Fatalf("validate_bundle failed: %v", err)
		}
		raw, _ := json.Marshal(res.StructuredContent)
		var out ValidateBundleResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal validate_bundle result: %v", err)
		}
		if out.WarningCount == 0 {
			t.Errorf("expected sample bundle to report warnings, got %+v", out)
		}
		if len(out.Issues) == 0 {
			t.Errorf("expected non-empty validation issues slice")
		}
	})

	t.Run("invalid bundle reports conformance errors", func(t *testing.T) {
		dir := t.TempDir()
		goodConcept := "---\ntype: \"Metric\"\ntitle: \"Valid Metric\"\ndescription: \"Valid description\"\n---\nBody\n"
		badLog := "---\ntitle: \"Illegal frontmatter\"\n---\n## 2026-11-30\nUpdate\n"
		if err := os.WriteFile(filepath.Join(dir, "metric.md"), []byte(goodConcept), 0644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "log.md"), []byte(badLog), 0644); err != nil {
			t.Fatal(err)
		}
		_, session := newTestSessionForBundle(t, dir, nil)
		res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
			Name:      "validate_bundle",
			Arguments: map[string]any{},
		})
		if err != nil {
			t.Fatalf("validate_bundle failed: %v", err)
		}
		raw, _ := json.Marshal(res.StructuredContent)
		var out ValidateBundleResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal validate_bundle result: %v", err)
		}
		if out.ErrorCount == 0 || out.Valid {
			t.Errorf("expected invalid bundle to report errors and valid=false, got %+v", out)
		}
	})

	t.Run("v0_3-example validates cleanly", func(t *testing.T) {
		_, session := newTestSessionForBundle(t, "../../../testdata/bundles/v0_3-example", nil)
		res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
			Name:      "validate_bundle",
			Arguments: map[string]any{},
		})
		if err != nil {
			t.Fatalf("validate_bundle failed: %v", err)
		}
		raw, _ := json.Marshal(res.StructuredContent)
		var out ValidateBundleResult
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("unmarshal validate_bundle result: %v", err)
		}
		if out.Issues == nil {
			t.Errorf("expected non-nil issues slice")
		}
	})
}

func TestMCPApps_GetConceptOptionalFields(t *testing.T) {
	_, session := newTestSessionForBundle(t, "../../../testdata/bundles/v0_3-example", nil)
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      "get_concept",
		Arguments: map[string]any{"id": "computations/mrr"},
	})
	if err != nil {
		t.Fatalf("get_concept failed: %v", err)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out GetConceptResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal GetConceptResult: %v", err)
	}
	if out.TrustTier != "human-reviewed" {
		t.Errorf("TrustTier = %q, want human-reviewed", out.TrustTier)
	}
	if !strings.Contains(out.ResolvedQuery, "SELECT") {
		t.Errorf("expected ResolvedQuery to contain SELECT, got %q", out.ResolvedQuery)
	}
}

func TestMCPApps_ConcurrentReload(t *testing.T) {
	srv, session := newTestSessionForBundle(t, "../../../testdata/bundles/v0_3-example", nil)
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				srv.reloadBundle()
			}
			if _, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: uiExplorerURI}); err != nil {
				t.Errorf("concurrent ReadResource(%s) failed: %v", uiExplorerURI, err)
			}
			if _, err := session.ReadResource(ctx, &sdk.ReadResourceParams{URI: graphJSONURI}); err != nil {
				t.Errorf("concurrent ReadResource(%s) failed: %v", graphJSONURI, err)
			}
			if _, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "get_bundle_graph", Arguments: map[string]any{}}); err != nil {
				t.Errorf("concurrent get_bundle_graph failed: %v", err)
			}
			if _, err := session.CallTool(ctx, &sdk.CallToolParams{Name: "validate_bundle", Arguments: map[string]any{}}); err != nil {
				t.Errorf("concurrent validate_bundle failed: %v", err)
			}
		}(i)
	}
	wg.Wait()
}

func TestMCPApps_RemoteBridgeUIResourceRelay(t *testing.T) {
	srv, err := NewMCPServer("../../../testdata/bundles/v0_3-example")
	if err != nil {
		t.Fatalf("NewMCPServer failed: %v", err)
	}
	streamHandler := sdk.NewStreamableHTTPHandler(func(req *http.Request) *sdk.Server {
		return srv.sdkServer
	}, nil)

	httpClient := &http.Client{
		Transport: bridgeRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			streamHandler.ServeHTTP(rec, r)
			return rec.Result(), nil
		}),
	}

	inputLines := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"extensions":{"io.modelcontextprotocol/ui":{"mimeTypes":["text/html;profile=mcp-app"]}}},"clientInfo":{"name":"bridge-test","version":"1.0.0"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"resources/read","params":{"uri":"ui://okf/explorer"}}`,
	}, "\n") + "\n"

	var outBuf, errBuf bytes.Buffer
	err = RunRemoteBridge(context.Background(), RemoteBridgeConfig{
		BundleID:   "org/v03",
		Host:       "https://hub.example.com",
		HTTPClient: httpClient,
		In:         strings.NewReader(inputLines),
		Out:        &outBuf,
		ErrOut:     &errBuf,
	})
	if err != nil {
		t.Fatalf("RunRemoteBridge failed: %v (stderr=%s)", err, errBuf.String())
	}

	out := outBuf.String()
	if !strings.Contains(out, `"io.modelcontextprotocol/ui"`) {
		t.Errorf("expected bridge initialize response to include ui extension, got: %s", out)
	}
	if !strings.Contains(out, `text/html;profile=mcp-app`) || !strings.Contains(out, `data-initial-view=\"explorer\"`) {
		t.Errorf("expected bridge resources/read response to include ui://okf/explorer HTML")
	}
}

func TestRenderViewHTML_InvalidView(t *testing.T) {
	if _, err := ui.RenderViewHTML("unknown"); err == nil {
		t.Fatalf("expected error for unknown UI view")
	}
}

func TestMCPApps_AntigravityEntrypoints(t *testing.T) {
	_, session := newTestSessionForBundle(t, "../../../testdata/bundles/sample", nil)
	tools, err := session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatalf("ListTools failed: %v", err)
	}
	var listTool *sdk.Tool
	for _, tl := range tools.Tools {
		if tl.Name == "list_concepts" {
			listTool = tl
			break
		}
	}
	if listTool == nil {
		t.Fatalf("list_concepts tool not found")
	}
	agUI, ok := listTool.Meta["com.google.antigravity/ui"].(map[string]any)
	if !ok {
		t.Fatalf("expected com.google.antigravity/ui metadata on list_concepts, got %#v", listTool.Meta)
	}
	entrypoints, ok := agUI["entrypoints"].([]any)
	if !ok || len(entrypoints) != 2 {
		t.Fatalf("expected 2 entrypoints, got %#v", agUI["entrypoints"])
	}
	seenTypes := map[string]bool{}
	for _, ep := range entrypoints {
		epMap, _ := ep.(map[string]any)
		epType, _ := epMap["type"].(string)
		epTitle, _ := epMap["title"].(string)
		if epTitle == "" {
			t.Errorf("expected non-empty entrypoint title for %q", epType)
		}
		seenTypes[epType] = true
	}
	if !seenTypes["aux_pane"] || !seenTypes["global"] {
		t.Errorf("expected aux_pane and global entrypoints, got %#v", seenTypes)
	}
}

func TestMCPApps_EmptyConceptSlicesNotNull(t *testing.T) {
	emptyDir := t.TempDir()
	_, session := newTestSessionForBundle(t, emptyDir, nil)
	ctx := context.Background()

	for _, call := range []sdk.CallToolParams{
		{Name: "list_concepts", Arguments: map[string]any{}},
		{Name: "search_concepts", Arguments: map[string]any{"query": "nonexistent"}},
	} {
		res, err := session.CallTool(ctx, &call)
		if err != nil {
			t.Fatalf("%s failed: %v", call.Name, err)
		}
		raw, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatalf("marshal %s structuredContent: %v", call.Name, err)
		}
		if !strings.Contains(string(raw), `"concepts":[]`) {
			t.Errorf("%s expected empty array \"concepts\":[], got %s", call.Name, string(raw))
		}
	}
}

func TestMCPApps_GetConceptNonAttestationIgnoresInlineComputation(t *testing.T) {
	dir := t.TempDir()
	playbook := "---\ntype: Playbook\ntitle: Deploy Guide\ndescription: How to deploy\n---\n# Computation\n```sql\nSELECT 1;\n```\n"
	if err := os.WriteFile(filepath.Join(dir, "deploy.md"), []byte(playbook), 0o644); err != nil {
		t.Fatal(err)
	}
	_, session := newTestSessionForBundle(t, dir, nil)
	res, err := session.CallTool(context.Background(), &sdk.CallToolParams{
		Name:      "get_concept",
		Arguments: map[string]any{"id": "deploy"},
	})
	if err != nil {
		t.Fatalf("get_concept failed: %v", err)
	}
	raw, _ := json.Marshal(res.StructuredContent)
	var out GetConceptResult
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal GetConceptResult: %v", err)
	}
	if out.ResolvedQuery != "" {
		t.Errorf("expected empty ResolvedQuery for Playbook concept, got %q", out.ResolvedQuery)
	}
}

func TestIsAllowedLocalOrigin(t *testing.T) {
	allowed := []string{
		"http://localhost",
		"http://localhost:8080",
		"https://localhost:3000",
		"http://127.0.0.1",
		"http://127.0.0.1:5173",
		"http://[::1]:8080",
		"https://[::1]",
	}
	for _, o := range allowed {
		if !isAllowedLocalOrigin(o) {
			t.Errorf("expected origin %q to be allowed", o)
		}
	}

	rejected := []string{
		"http://localhost.evil.com",
		"http://127.0.0.1.evil.com",
		"https://evil.com",
		"http://user@localhost:8080",
		"http://localhost:8080/path",
		"javascript:alert(1)",
		"null",
	}
	for _, o := range rejected {
		if isAllowedLocalOrigin(o) {
			t.Errorf("expected origin %q to be rejected", o)
		}
	}
}
