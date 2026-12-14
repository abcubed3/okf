package export

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
)

func TestExportBundleToJSONLD(t *testing.T) {
	b := bundle.NewBundle("/test")
	b.Concepts["tables/users"] = &bundle.Concept{
		ID:   "tables/users",
		Path: "tables/users.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "PostgreSQL Table",
			Title:     "Users Table",
			Desc:      "Stores user accounts",
			Resource:  "users",
			Tags:      []string{"db", "user"},
			Timestamp: "2026-07-15T00:00:00Z",
		},
		Body: `
# Users Table
Stores user accounts.

## Schema
| Column | Type | Nullable | Default | Description |
| ------ | ---- | -------- | ------- | ----------- |
| id | integer | NO | nextval('users_id_seq') | Unique ID |
| email | character varying | NO | | User email |
`,
	}

	b.Concepts["endpoints/create-user"] = &bundle.Concept{
		ID:   "endpoints/create-user",
		Path: "endpoints/create-user.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "API Endpoint",
			Title:     "POST /users",
			Desc:      "Creates a new user",
			Resource:  "/users",
			Tags:      []string{"api"},
			Timestamp: "2026-07-15T00:00:00Z",
		},
		Body: `# POST /users`,
	}

	b.Concepts["playbooks/deploy"] = &bundle.Concept{
		ID:   "playbooks/deploy",
		Path: "playbooks/deploy.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "Playbook",
			Title:     "Deployment Playbook",
			Desc:      "How to deploy the service",
			Tags:      []string{"ops"},
			Timestamp: "2026-07-15T00:00:00Z",
		},
		Body: `# Deploying`,
	}

	bytes, err := ExportBundleToJSONLD(b)
	if err != nil {
		t.Fatalf("failed to export bundle: %v", err)
	}

	var graph Graph
	if err := json.Unmarshal(bytes, &graph); err != nil {
		t.Fatalf("failed to unmarshal JSON-LD output: %v", err)
	}

	if graph.Context != "https://schema.org" {
		t.Errorf("expected context 'https://schema.org', got %q", graph.Context)
	}

	if len(graph.Graph) != 3 {
		t.Fatalf("expected 3 items in graph, got %d", len(graph.Graph))
	}

	var verifiedDataset, verifiedWebAPI, verifiedArticle bool

	for _, item := range graph.Graph {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("expected graph item to be a map")
		}

		itemType, _ := m["@type"].(string)
		switch itemType {
		case "Dataset":
			verifiedDataset = true
			if m["name"] != "Users Table" {
				t.Errorf("expected Dataset name 'Users Table', got %v", m["name"])
			}
			vars, ok := m["variableMeasured"].([]any)
			if !ok || len(vars) != 2 {
				t.Errorf("expected 2 columns in variableMeasured, got %v", m["variableMeasured"])
			} else {
				col1 := vars[0].(map[string]any)
				if col1["name"] != "id" || col1["valueReference"] != "integer" || col1["description"] != "Unique ID" {
					t.Errorf("unexpected column 1 values: %v", col1)
				}
			}
		case "WebAPI":
			verifiedWebAPI = true
			if m["name"] != "POST /users" {
				t.Errorf("expected WebAPI name 'POST /users', got %v", m["name"])
			}
		case "TechArticle":
			verifiedArticle = true
			if m["name"] != "Deployment Playbook" {
				t.Errorf("expected TechArticle name 'Deployment Playbook', got %v", m["name"])
			}
		default:
			t.Errorf("unexpected item type in graph: %s", itemType)
		}
	}

	if !verifiedDataset {
		t.Error("Dataset mapping was not verified")
	}
	if !verifiedWebAPI {
		t.Error("WebAPI mapping was not verified")
	}
	if !verifiedArticle {
		t.Error("TechArticle mapping was not verified")
	}
}

func TestParseColumnsFromMarkdown(t *testing.T) {
	body := `
| Column | Type | Nullable | Default | Description |
|---|---|---|---|---|
| id | int | NO | NULL | user ID |
| name | varchar(255) | YES | NULL | user name |
`
	cols := parseColumnsFromMarkdown(body)
	if len(cols) != 2 {
		t.Fatalf("expected 2 columns, got %d", len(cols))
	}

	if cols[0].Name != "id" || cols[0].ValueReference != "int" || cols[0].Description != "user ID" {
		t.Errorf("unexpected column 0: %+v", cols[0])
	}
	if cols[1].Name != "name" || cols[1].ValueReference != "varchar(255)" || cols[1].Description != "user name" {
		t.Errorf("unexpected column 1: %+v", cols[1])
	}
}

func makeLargeExportBundle() *bundle.Bundle {
	b := bundle.NewBundle("/test-export")
	for i := range 50 {
		switch i % 3 {
		case 0:
			id := fmt.Sprintf("tables/users-%d", i)
			b.Concepts[id] = &bundle.Concept{
				ID:   id,
				Path: id + ".md",
				Frontmatter: bundle.Frontmatter{
					Type:      "PostgreSQL Table",
					Title:     fmt.Sprintf("Users Table %d", i),
					Desc:      "Stores user accounts",
					Resource:  "users",
					Tags:      []string{"db", "user"},
					Timestamp: "2026-07-15T00:00:00Z",
				},
				Body: `
# Users Table
Stores user accounts.

## Schema
| Column | Type | Nullable | Default | Description |
| ------ | ---- | -------- | ------- | ----------- |
| id | integer | NO | nextval('users_id_seq') | Unique ID |
| email | character varying | NO | | User email |
`,
			}
		case 1:
			id := fmt.Sprintf("endpoints/create-user-%d", i)
			b.Concepts[id] = &bundle.Concept{
				ID:   id,
				Path: id + ".md",
				Frontmatter: bundle.Frontmatter{
					Type:      "API Endpoint",
					Title:     fmt.Sprintf("POST /users/%d", i),
					Desc:      "Creates a new user",
					Resource:  "/users",
					Tags:      []string{"api"},
					Timestamp: "2026-07-15T00:00:00Z",
				},
				Body: `# POST /users`,
			}
		default:
			id := fmt.Sprintf("playbooks/deploy-%d", i)
			b.Concepts[id] = &bundle.Concept{
				ID:   id,
				Path: id + ".md",
				Frontmatter: bundle.Frontmatter{
					Type:      "Playbook",
					Title:     fmt.Sprintf("Deployment Playbook %d", i),
					Desc:      "How to deploy the service",
					Tags:      []string{"ops"},
					Timestamp: "2026-07-15T00:00:00Z",
				},
				Body: `# Deploying`,
			}
		}
	}
	return b
}

func BenchmarkExportBundleToJSONLD(b *testing.B) {
	testBundle := makeLargeExportBundle()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ExportBundleToJSONLD(testBundle)
	}
}

func BenchmarkExportBundleToJSONLDCompactMetadata(b *testing.B) {
	testBundle := makeLargeExportBundle()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = ExportBundleToJSONLDWithOptions(testBundle, JSONLDOptions{
			IncludeArticleBody: false,
			Compact:            true,
		})
	}
}

func TestExportBundleToJSONLDWithOptionsAndCompactMetadata(t *testing.T) {
	b := bundle.NewBundle("/test")
	b.License = "Apache-2.0"
	b.Concepts["tables/users"] = &bundle.Concept{
		ID:   "tables/users",
		Path: "tables/users.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "PostgreSQL Table",
			Title:     "Users Table",
			Desc:      "Stores user accounts",
			Resource:  "users",
			Tags:      []string{"db", "user"},
			Timestamp: "2026-07-15T00:00:00Z",
		},
		Body: `
# Users Table
Stores user accounts.

## Schema
| Column | Type | Nullable | Default | Description |
| ------ | ---- | -------- | ------- | ----------- |
| id | integer | NO | nextval('users_id_seq') | Unique ID |
| email | character varying | NO | | User email |
`,
	}

	b.Concepts["endpoints/create-user"] = &bundle.Concept{
		ID:   "endpoints/create-user",
		Path: "endpoints/create-user.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "API Endpoint",
			Title:     "POST /users",
			Desc:      "Creates a new user",
			Resource:  "/users",
			Tags:      []string{"api"},
			Timestamp: "2026-07-15T00:00:00Z",
		},
		Body: `# POST /users`,
	}

	const sentinelBody = "# Deploying\n\nLONG_ARTICLE_BODY_SENTINEL_VALUE"
	b.Concepts["playbooks/deploy"] = &bundle.Concept{
		ID:   "playbooks/deploy",
		Path: "playbooks/deploy.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "Playbook",
			Title:     "Deployment Playbook </script>",
			Desc:      "How to deploy the service",
			Tags:      []string{"ops"},
			Timestamp: "2026-07-15T00:00:00Z",
		},
		Body: sentinelBody,
	}

	// 1. Default ExportBundleToJSONLD remains indented and includes articleBody.
	fullBytes, err := ExportBundleToJSONLD(b)
	if err != nil {
		t.Fatalf("ExportBundleToJSONLD failed: %v", err)
	}
	fullStr := string(fullBytes)
	if !strings.Contains(fullStr, "\n  \"@graph\": [") {
		t.Errorf("expected ExportBundleToJSONLD output to be 2-space indented, got:\n%s", fullStr)
	}
	if !strings.Contains(fullStr, "LONG_ARTICLE_BODY_SENTINEL_VALUE") {
		t.Errorf("expected ExportBundleToJSONLD output to include articleBody sentinel")
	}

	// 2. Compact metadata mode omits articleBody, removes indentation, escapes </script>, and keeps metadata.
	compactStr, err := GetCompactMetadataJSONLD(b)
	if err != nil {
		t.Fatalf("GetCompactMetadataJSONLD failed: %v", err)
	}
	if strings.Contains(compactStr, "\n") {
		t.Errorf("expected compact JSON-LD to have no newlines, got:\n%s", compactStr)
	}
	if strings.Contains(compactStr, "LONG_ARTICLE_BODY_SENTINEL_VALUE") {
		t.Errorf("expected compact JSON-LD to omit articleBody sentinel")
	}
	if strings.Contains(compactStr, `"articleBody"`) {
		t.Errorf("expected compact JSON-LD to omit articleBody key, got: %s", compactStr)
	}
	if strings.Contains(compactStr, "</script>") {
		t.Errorf("expected compact JSON-LD to HTML-escape </script>, got: %s", compactStr)
	}
	if !strings.Contains(compactStr, `\u003c/script\u003e`) {
		t.Errorf("expected compact JSON-LD to contain escaped closing script tag, got: %s", compactStr)
	}

	var graph Graph
	if err := json.Unmarshal([]byte(compactStr), &graph); err != nil {
		t.Fatalf("failed to unmarshal compact JSON-LD: %v", err)
	}
	if graph.Context != "https://schema.org" {
		t.Errorf("expected @context 'https://schema.org', got %q", graph.Context)
	}
	if len(graph.Graph) != 3 {
		t.Fatalf("expected 3 graph items, got %d", len(graph.Graph))
	}

	var seenDataset, seenWebAPI, seenArticle bool
	for _, item := range graph.Graph {
		m, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("expected graph item to be map[string]any")
		}
		switch m["@type"] {
		case "Dataset":
			seenDataset = true
			if m["@id"] != "okf://tables/users" || m["name"] != "Users Table" || m["identifier"] != "users" || m["license"] != "Apache-2.0" {
				t.Errorf("unexpected Dataset metadata: %v", m)
			}
			vars, ok := m["variableMeasured"].([]any)
			if !ok || len(vars) != 2 {
				t.Errorf("expected 2 columns in Dataset variableMeasured, got %v", m["variableMeasured"])
			}
		case "WebAPI":
			seenWebAPI = true
			if m["@id"] != "okf://endpoints/create-user" || m["name"] != "POST /users" || m["documentation"] != "/users" {
				t.Errorf("unexpected WebAPI metadata: %v", m)
			}
		case "TechArticle":
			seenArticle = true
			if m["@id"] != "okf://playbooks/deploy" || m["name"] != "Deployment Playbook </script>" || m["description"] != "How to deploy the service" || m["dateModified"] != "2026-07-15T00:00:00Z" {
				t.Errorf("unexpected TechArticle metadata: %v", m)
			}
			if _, hasBody := m["articleBody"]; hasBody {
				t.Errorf("expected TechArticle to omit articleBody, got %v", m["articleBody"])
			}
		default:
			t.Errorf("unexpected @type: %v", m["@type"])
		}
	}
	if !seenDataset || !seenWebAPI || !seenArticle {
		t.Errorf("missing expected types: dataset=%v webapi=%v article=%v", seenDataset, seenWebAPI, seenArticle)
	}

	// 3. Explicit option combination: IncludeArticleBody=false, Compact=false (indented without body).
	indentedNoBody, err := ExportBundleToJSONLDWithOptions(b, JSONLDOptions{
		IncludeArticleBody: false,
		Compact:            false,
	})
	if err != nil {
		t.Fatalf("ExportBundleToJSONLDWithOptions(indented, no body) failed: %v", err)
	}
	if !strings.Contains(string(indentedNoBody), "\n  \"@graph\": [") {
		t.Errorf("expected indented output when Compact=false")
	}
	if strings.Contains(string(indentedNoBody), `"articleBody"`) {
		t.Errorf("expected articleBody omitted when IncludeArticleBody=false")
	}
}

func TestExportBundleToJSONLDWithOptions_EmptyAndParseErrorBundles(t *testing.T) {
	tests := []struct {
		name   string
		bundle *bundle.Bundle
	}{
		{
			name:   "empty bundle",
			bundle: bundle.NewBundle("/empty"),
		},
		{
			name: "all concepts have parse errors",
			bundle: func() *bundle.Bundle {
				b := bundle.NewBundle("/errors")
				b.Concepts["broken"] = &bundle.Concept{
					ID:         "broken",
					Path:       "broken.md",
					ParseError: "invalid yaml",
				}
				return b
			}(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := GetCompactMetadataJSONLD(tt.bundle)
			if err != nil {
				t.Fatalf("GetCompactMetadataJSONLD failed: %v", err)
			}
			want := `{"@context":"https://schema.org","@graph":[]}`
			if out != want {
				t.Errorf("got %q, want %q", out, want)
			}
		})
	}
}
