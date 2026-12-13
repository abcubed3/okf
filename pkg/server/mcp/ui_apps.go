package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/abcubed3/okf/pkg/server/mcp/ui"
	"github.com/abcubed3/okf/pkg/validator"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	uiExtensionID = "io.modelcontextprotocol/ui"
	uiMIMEType    = "text/html;profile=mcp-app"

	uiExplorerURI  = "ui://okf/explorer"
	uiAssemblerURI = "ui://okf/assembler"
	uiQAURI        = "ui://okf/qa"
	uiSkillURI     = "ui://okf/skill"
	graphJSONURI   = "okf://graph.json"
)

func uiResourceMeta() sdk.Meta {
	return sdk.Meta{
		"ui": map[string]any{
			"prefersBorder": true,
			"csp": map[string]any{
				"resourceDomains": []string{},
				"connectDomains":  []string{},
				"frameDomains":    []string{},
			},
		},
	}
}

func uiToolMeta(resourceURI string, visibility []string) sdk.Meta {
	return sdk.Meta{
		"ui": map[string]any{
			"resourceUri": resourceURI,
			"visibility":  visibility,
		},
	}
}

func uiToolMetaWithEntrypoints(resourceURI string, visibility []string, title string) sdk.Meta {
	meta := uiToolMeta(resourceURI, visibility)
	meta["com.google.antigravity/ui"] = map[string]any{
		"entrypoints": []map[string]any{
			{"type": "aux_pane", "title": title},
			{"type": "global", "title": title},
		},
	}
	return meta
}

func appOnlyToolMeta() sdk.Meta {
	return sdk.Meta{
		"ui": map[string]any{
			"visibility": []string{"app"},
		},
	}
}

// GraphNode represents a concept node in the bundle graph payload served to MCP App views.
type GraphNode struct {
	ID           string   `json:"id"`
	Type         string   `json:"type"`
	Title        string   `json:"title"`
	Description  string   `json:"description"`
	Tags         []string `json:"tags,omitempty"`
	Status       string   `json:"status,omitempty"`
	TrustTier    string   `json:"trust_tier,omitempty"`
	SupersededBy string   `json:"superseded_by,omitempty"`
	Stale        bool     `json:"stale"`
	StaleAfter   string   `json:"stale_after,omitempty"`
	Runtime      string   `json:"runtime,omitempty"`
}

// GraphEdge represents a directed concept-to-concept relationship edge.
type GraphEdge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// GetBundleGraphArgs represents arguments for the app-only get_bundle_graph tool.
type GetBundleGraphArgs struct {
	ExcludeDeprecated *bool `json:"exclude_deprecated,omitempty" jsonschema:"optional flag to omit deprecated concepts and their edges"`
}

// GetBundleGraphResult holds the full graph metadata, nodes, edges, and facets for UI views.
type GetBundleGraphResult struct {
	Title       string      `json:"title"`
	Description string      `json:"description,omitempty"`
	OKFVersion  string      `json:"okf_version,omitempty"`
	License     string      `json:"license,omitempty"`
	Nodes       []GraphNode `json:"nodes"`
	Edges       []GraphEdge `json:"edges"`
	Types       []string    `json:"types"`
	Tags        []string    `json:"tags"`
	LogMarkdown string      `json:"log_markdown,omitempty"`
}

// ValidateBundleArgs represents empty arguments for the app-only validate_bundle tool.
type ValidateBundleArgs struct{}

// ValidationIssue represents a single conformance finding returned by validate_bundle.
type ValidationIssue struct {
	ConceptID string `json:"concept_id"`
	Path      string `json:"path"`
	Severity  string `json:"severity"`
	Message   string `json:"message"`
}

// ValidateBundleResult contains offline bundle validation issues and summary counts.
type ValidateBundleResult struct {
	Issues       []ValidationIssue `json:"issues"`
	ErrorCount   int               `json:"error_count"`
	WarningCount int               `json:"warning_count"`
	Valid        bool              `json:"valid"`
}

type uiViewSpec struct {
	uri         string
	view        string
	name        string
	description string
}

var uiViews = []uiViewSpec{
	{
		uri:         uiExplorerURI,
		view:        "explorer",
		name:        "OKF Knowledge Explorer UI",
		description: "Interactive knowledge graph explorer and concept inspector",
	},
	{
		uri:         uiAssemblerURI,
		view:        "assembler",
		name:        "OKF Context Assembly Playground UI",
		description: "Interactive BFS context assembly and token budget simulator",
	},
	{
		uri:         uiQAURI,
		view:        "qa",
		name:        "OKF Grounded Q&A UI",
		description: "Grounded Q&A and read-only attested computation inspector",
	},
	{
		uri:         uiSkillURI,
		view:        "skill",
		name:        "OKF Agent Skill Workbench UI",
		description: "Interactive SKILL.md filter and export workbench",
	},
}

func (s *Server) registerUIResources() {
	for _, spec := range uiViews {
		viewSpec := spec
		s.sdkServer.AddResource(&sdk.Resource{
			URI:         viewSpec.uri,
			Name:        viewSpec.name,
			MIMEType:    uiMIMEType,
			Description: viewSpec.description,
			Meta:        uiResourceMeta(),
		}, func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
			html, err := ui.RenderViewHTML(viewSpec.view)
			if err != nil {
				return nil, err
			}
			return &sdk.ReadResourceResult{
				Contents: []*sdk.ResourceContents{
					{
						URI:      viewSpec.uri,
						MIMEType: uiMIMEType,
						Text:     html,
						Meta:     uiResourceMeta(),
					},
				},
			}, nil
		})
	}

	s.sdkServer.AddResource(&sdk.Resource{
		URI:         graphJSONURI,
		Name:        "OKF Bundle Graph JSON",
		MIMEType:    "application/json",
		Description: "JSON representation of OKF bundle nodes, edges, facets, and trust signals",
	}, func(ctx context.Context, req *sdk.ReadResourceRequest) (*sdk.ReadResourceResult, error) {
		snap := s.snapshot.Load()
		payload := buildBundleGraphPayload(snap, false)

		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("marshal bundle graph: %w", err)
		}
		return &sdk.ReadResourceResult{
			Contents: []*sdk.ResourceContents{
				{
					URI:      graphJSONURI,
					MIMEType: "application/json",
					Text:     string(raw),
				},
			},
		}, nil
	})
}

func (s *Server) registerAppOnlyTools(commonToolAnnotation *sdk.ToolAnnotations) {
	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "get_bundle_graph",
		Description: "Return OKF bundle metadata, nodes with trust/staleness signals, edges, and facets for interactive UI rendering.",
		Annotations: commonToolAnnotation,
		Meta:        appOnlyToolMeta(),
	}, s.handleGetBundleGraph)

	sdk.AddTool(s.sdkServer, &sdk.Tool{
		Name:        "validate_bundle",
		Description: "Run offline OKF conformance validation against the currently loaded bundle for the Governance UI view.",
		Annotations: commonToolAnnotation,
		Meta:        appOnlyToolMeta(),
	}, s.handleValidateBundle)
}

func buildBundleGraphPayload(snap *bundleSnapshot, excludeDeprecated bool) GetBundleGraphResult {
	if snap == nil {
		return GetBundleGraphResult{
			Nodes: []GraphNode{},
			Edges: []GraphEdge{},
			Types: []string{},
			Tags:  []string{},
		}
	}
	now := time.Now()
	ids := sortedValidConceptIDs(snap.bundle)
	included := make(map[string]bool, len(ids))
	nodes := make([]GraphNode, 0, len(ids))
	typeSet := make(map[string]bool)
	tagSet := make(map[string]bool)

	for _, id := range ids {
		c := snap.bundle.Concepts[id]
		if excludeDeprecated && c.IsDeprecated() {
			continue
		}
		included[id] = true
		runtime := c.Frontmatter.Runtime
		if runtime == "" && c.Frontmatter.Attestation != nil {
			runtime = c.Frontmatter.Attestation.Executor
		}
		nodes = append(nodes, GraphNode{
			ID:           id,
			Type:         c.Frontmatter.Type,
			Title:        c.Frontmatter.Title,
			Description:  c.Frontmatter.Desc,
			Tags:         c.Frontmatter.Tags,
			Status:       string(c.Frontmatter.Status),
			TrustTier:    c.TrustTier(),
			SupersededBy: c.Frontmatter.SupersededBy,
			Stale:        c.IsStale(now),
			StaleAfter:   c.Frontmatter.StaleAfter,
			Runtime:      runtime,
		})
		if c.Frontmatter.Type != "" {
			typeSet[c.Frontmatter.Type] = true
		}
		for _, t := range c.Frontmatter.Tags {
			if t != "" {
				tagSet[t] = true
			}
		}
	}

	edges := make([]GraphEdge, 0)
	if snap.graph != nil {
		for _, id := range ids {
			if !included[id] {
				continue
			}
			node, ok := snap.graph.Nodes[id]
			if !ok || node == nil {
				continue
			}
			outs := append([]string(nil), node.OutLinks...)
			sort.Strings(outs)
			for _, toID := range outs {
				if included[toID] {
					edges = append(edges, GraphEdge{From: id, To: toID})
				}
			}
		}
	}

	types := make([]string, 0, len(typeSet))
	for t := range typeSet {
		types = append(types, t)
	}
	sort.Strings(types)

	tags := make([]string, 0, len(tagSet))
	for t := range tagSet {
		tags = append(tags, t)
	}
	sort.Strings(tags)

	logMarkdown := ""
	if snap.bundle != nil && snap.bundle.LogFiles != nil {
		if logDoc, ok := snap.bundle.LogFiles["log.md"]; ok && logDoc != nil {
			logMarkdown = logDoc.Body
		}
	}

	res := GetBundleGraphResult{
		Nodes:       nodes,
		Edges:       edges,
		Types:       types,
		Tags:        tags,
		LogMarkdown: logMarkdown,
	}
	if snap.bundle != nil {
		res.Title = snap.bundle.Title
		res.Description = snap.bundle.Description
		res.OKFVersion = snap.bundle.OKFVersion
		res.License = snap.bundle.License
	}
	return res
}

func (s *Server) handleGetBundleGraph(ctx context.Context, req *sdk.CallToolRequest, args GetBundleGraphArgs) (*sdk.CallToolResult, GetBundleGraphResult, error) {
	snap := s.snapshot.Load()

	excludeDep := args.ExcludeDeprecated != nil && *args.ExcludeDeprecated
	payload := buildBundleGraphPayload(snap, excludeDep)

	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: fmt.Sprintf("Loaded graph with %d nodes and %d edges.", len(payload.Nodes), len(payload.Edges)),
			},
		},
	}, payload, nil
}

func (s *Server) handleValidateBundle(ctx context.Context, req *sdk.CallToolRequest, args ValidateBundleArgs) (*sdk.CallToolResult, ValidateBundleResult, error) {
	snap := s.snapshot.Load()

	rawIssues := validator.ValidateBundle(snap.bundle, validator.Options{})
	issues := make([]ValidationIssue, 0, len(rawIssues))
	errCount := 0
	warnCount := 0

	for _, iss := range rawIssues {
		sev := string(iss.Severity)
		switch iss.Severity {
		case validator.SeverityError:
			errCount++
		case validator.SeverityWarning:
			warnCount++
		}
		issues = append(issues, ValidationIssue{
			ConceptID: iss.ConceptID,
			Path:      iss.Path,
			Severity:  sev,
			Message:   iss.Message,
		})
	}

	result := ValidateBundleResult{
		Issues:       issues,
		ErrorCount:   errCount,
		WarningCount: warnCount,
		Valid:        errCount == 0,
	}

	return &sdk.CallToolResult{
		Content: []sdk.Content{
			&sdk.TextContent{
				Text: fmt.Sprintf("Validation completed: %d errors, %d warnings.", errCount, warnCount),
			},
		},
	}, result, nil
}
