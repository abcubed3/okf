package sync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/jomei/notionapi"
	"google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

type syncRoundTripFunc func(*http.Request) (*http.Response, error)

func (f syncRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestEnvelopeRoundTripAndQuarantine(t *testing.T) {
	c := &bundle.Concept{
		ID:   "tables/users",
		Path: "tables/users.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "PostgreSQL Table",
			Title: "Users",
			Verified: bundle.ActorInfoList{
				{By: "human:alice", At: "2026-11-01T00:00:00Z"},
			},
		},
		Body: "Stores user rows.\n",
	}

	raw, err := SerializeConceptEnvelope(c)
	if err != nil {
		t.Fatalf("SerializeConceptEnvelope failed: %v", err)
	}

	// Simulate Google Docs BOM + smart quotes inside YAML block
	corruptedQuotes := "\uFEFF" + strings.ReplaceAll(raw, "Users", "\u201cUsers\u201d")
	parsed, hasFm, err := ParseConceptEnvelope("tables/users", "tables/users.md", corruptedQuotes)
	if err != nil || !hasFm {
		t.Fatalf("expected clean parse with BOM + smart quotes, got hasFm=%v err=%v", hasFm, err)
	}
	if parsed.Frontmatter.Title != "Users" {
		t.Errorf("expected normalized title 'Users', got %q", parsed.Frontmatter.Title)
	}

	// Legacy doc without okf-frontmatter
	legacy, hasFm, err := ParseConceptEnvelope("tables/users", "tables/users.md", "# Plain Body\nHello")
	if err != nil || hasFm || !strings.Contains(legacy.Body, "Plain Body") {
		t.Fatalf("expected legacy body parse, got hasFm=%v err=%v body=%q", hasFm, err, legacy.Body)
	}

	// Malformed YAML inside okf-frontmatter -> quarantine error
	badYAML := "```yaml okf-frontmatter\nverified: [\n```\nBody\n"
	if _, hasFm, err := ParseConceptEnvelope("tables/users", "tables/users.md", badYAML); err == nil || !hasFm {
		t.Errorf("expected quarantine error for invalid YAML, got hasFm=%v err=%v", hasFm, err)
	}
}

func TestStateScrubsLegacyStubIDs(t *testing.T) {
	dir := t.TempDir()
	sm := NewStateManager(dir)
	sm.SetExternalID("tables/users", "notion", "notion-tables/users")
	sm.SetContentHash("tables/users", "notion", "deadbeef")
	sm.SetExternalID("tables/users", "confluence", "12345")
	sm.SetContentHash("tables/users", "confluence", "cafebabe")
	if err := sm.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	sm2 := NewStateManager(dir)
	if err := sm2.Load(); err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if got := sm2.GetExternalID("tables/users", "notion"); got != "" {
		t.Errorf("expected legacy notion stub ID to be scrubbed, got %q", got)
	}
	if got := sm2.GetContentHash("tables/users", "notion"); got != "" {
		t.Errorf("expected legacy notion hash to be scrubbed, got %q", got)
	}
	if got := sm2.GetExternalID("tables/users", "confluence"); got != "12345" {
		t.Errorf("expected real confluence ID '12345' to be preserved, got %q", got)
	}
}

func TestConfigEnvExpansionAndIncludeFilter(t *testing.T) {
	t.Setenv("OKF_NOTION_TOKEN", "secret-notion-tok")
	t.Setenv("JIRA_API_TOK", "secret-jira-tok")

	cfgPath := filepath.Join(t.TempDir(), "okf.yaml")
	cfgYAML := `
connectors:
  notion:
    parent_id: "parent-1"
    include:
      types: ["Metric"]
      paths: ["metrics/**"]
  jira:
    domain: "acme"
    token: "${JIRA_API_TOK}"
    project_key: "ENG"
`
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if cfg.Connectors.Notion.Token != "secret-notion-tok" {
		t.Errorf("expected OKF_NOTION_TOKEN fallback, got %q", cfg.Connectors.Notion.Token)
	}
	if cfg.Connectors.Jira.Token != "secret-jira-tok" {
		t.Errorf("expected ${JIRA_API_TOK} expansion, got %q", cfg.Connectors.Jira.Token)
	}

	metric := &bundle.Concept{ID: "metrics/arr", Path: "metrics/arr.md", Frontmatter: bundle.Frontmatter{Type: "Metric"}}
	table := &bundle.Concept{ID: "tables/users", Path: "tables/users.md", Frontmatter: bundle.Frontmatter{Type: "Table"}}
	if !cfg.Connectors.Notion.Include.Matches(metric) {
		t.Errorf("expected metric to match include filter")
	}
	if cfg.Connectors.Notion.Include.Matches(table) {
		t.Errorf("expected table not to match include filter")
	}
}

func TestNotionPushAndPull(t *testing.T) {
	dir := t.TempDir()
	sm := NewStateManager(dir)
	nc := NewNotionConnector(sm)
	nc.client = newRateLimitedClient(&http.Client{
		Transport: syncRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v1/pages":
				return jsonResponse(200, `{"object":"page","id":"page-1","last_edited_time":"2026-11-14T10:00:00Z"}`), nil
			case r.Method == http.MethodPost && r.URL.Path == "/v1/search":
				return jsonResponse(200, `{"object":"list","results":[{"object":"page","id":"page-1","last_edited_time":"2026-11-14T11:00:00Z","properties":{"okf_concept_id":{"type":"rich_text","rich_text":[{"plain_text":"metrics/arr"}]}}}],"has_more":false}`), nil
			case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-1/children":
				return jsonResponse(200, `{"object":"list","results":[{"object":"block","id":"b1","type":"code","code":{"rich_text":[{"plain_text":"type: Metric\ntitle: ARR\n"}]}},{"object":"block","id":"b2","type":"paragraph","paragraph":{"rich_text":[{"plain_text":"Updated from Notion"}]}}],"has_more":false}`), nil
			default:
				return jsonResponse(404, `{}`), nil
			}
		}),
	}, 0)

	cfg := &Config{}
	cfg.Connectors.Notion = &NotionConfig{Token: "tok", ParentID: "p1", BaseURL: "https://api.notion.com/v1"}
	if err := nc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	c := &bundle.Concept{ID: "metrics/arr", Path: "metrics/arr.md", Frontmatter: bundle.Frontmatter{Type: "Metric", Title: "ARR"}, Body: "Initial"}
	if err := nc.Push(context.Background(), []*bundle.Concept{c}); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if sm.GetExternalID("metrics/arr", "notion") != "page-1" {
		t.Fatalf("expected external ID page-1")
	}

	pulled, err := nc.Pull(context.Background())
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if len(pulled) != 1 || !strings.Contains(pulled[0].Body, "Updated from Notion") {
		t.Errorf("expected pulled updated concept, got %+v", pulled)
	}
	// Second pull with same last_edited_time should skip
	pulled2, err := nc.Pull(context.Background())
	if err != nil || len(pulled2) != 0 {
		t.Errorf("expected second pull to skip unchanged revision, got %d (%v)", len(pulled2), err)
	}
}

func TestJiraOptInCreateAndSearchJQL(t *testing.T) {
	dir := t.TempDir()
	sm := NewStateManager(dir)
	jc := NewJiraConnector(sm)

	var created int
	var usedSearchJQL bool
	jc.client = newRateLimitedClient(&http.Client{
		Transport: syncRoundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue":
				created++
				return jsonResponse(201, `{"key":"ENG-1"}`), nil
			case r.Method == http.MethodPut && strings.Contains(r.URL.Path, "/properties/okf_concept_id"):
				return jsonResponse(200, `{}`), nil
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/ENG-1"):
				return jsonResponse(200, `{"fields":{"updated":"2026-11-14T10:00:00Z"}}`), nil
			case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/search/jql":
				usedSearchJQL = true
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				return jsonResponse(200, `{"issues":[],"nextPageToken":""}`), nil
			default:
				return jsonResponse(404, `{}`), nil
			}
		}),
	}, 0)

	cfg := &Config{}
	cfg.Connectors.Jira = &JiraConfig{Domain: "acme", Token: "tok", ProjectKey: "ENG", BaseURL: "https://acme.atlassian.net/rest/api/3"}
	if err := jc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	c := &bundle.Concept{ID: "tables/users", Path: "tables/users.md", Frontmatter: bundle.Frontmatter{Type: "Table", Title: "Users"}}
	// With push_new=false and no include filter, new untracked concept must NOT create a Jira issue
	if err := jc.Push(context.Background(), []*bundle.Concept{c}); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if created != 0 {
		t.Errorf("expected 0 Jira issues created when push_new=false and no include filter, got %d", created)
	}

	// With push_new=true, it creates the issue
	cfg.Connectors.Jira.PushNew = true
	if err := jc.Push(context.Background(), []*bundle.Concept{c}); err != nil {
		t.Fatalf("Push failed: %v", err)
	}
	if created != 1 || sm.GetExternalID("tables/users", "jira") != "ENG-1" {
		t.Errorf("expected 1 Jira issue created (ENG-1), got created=%d ext=%q", created, sm.GetExternalID("tables/users", "jira"))
	}

	if _, err := jc.Pull(context.Background()); err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if !usedSearchJQL {
		t.Errorf("expected Jira Pull to use /rest/api/3/search/jql")
	}
}

func testConfluenceStorageHTML(t *testing.T, title, body string) string {
	t.Helper()
	htmlStr, err := buildConfluenceStorage(&bundle.Concept{
		ID: "test/concept",
		Frontmatter: bundle.Frontmatter{
			Type:  "Metric",
			Title: title,
		},
		Body: body,
	})
	if err != nil {
		t.Fatalf("buildConfluenceStorage failed: %v", err)
	}
	return htmlStr
}

func testJiraADF(t *testing.T, title, body string) *models.CommentNodeScheme {
	t.Helper()
	adf, err := buildJiraADF(&bundle.Concept{
		ID: "test/concept",
		Frontmatter: bundle.Frontmatter{
			Type:  "Metric",
			Title: title,
		},
		Body: body,
	})
	if err != nil {
		t.Fatalf("buildJiraADF failed: %v", err)
	}
	return adf
}

func TestConfluencePull500PagesInlinePropsAndShortCircuit(t *testing.T) {
	const (
		totalPages = 500
		pageSize   = 50
		numBatches = totalPages / pageSize
	)

	dir := t.TempDir()
	sm := NewStateManager(dir)

	// Pre-populate 249 tracked pages (indices 0..248):
	// - 0..247 are unchanged (version 1)
	// - 248 is modified remotely (local rev 1, remote version 2)
	// Indices 249..498 are unrelated pages with empty metadata.properties: {}
	// Index 499 is a newly adopted untracked page with inline okf_concept_id
	for i := range 249 {
		conceptID := fmt.Sprintf("concepts/tracked-%d", i)
		pageID := fmt.Sprintf("page-%d", i)
		sm.SetExternalID(conceptID, "confluence", pageID)
		sm.SetRemoteRevision(conceptID, "confluence", "1")
	}

	modifiedHTML := testConfluenceStorageHTML(t, "Modified Tracked", "Updated Confluence body")
	adoptedHTML := testConfluenceStorageHTML(t, "Adopted Concept", "Externally created Confluence page")
	unchangedHTML := testConfluenceStorageHTML(t, "Unchanged", "No changes")

	var searchReqs atomic.Int32
	var propReqs atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/property/okf_concept_id") {
			propReqs.Add(1)
			http.Error(w, "unexpected property GET", http.StatusInternalServerError)
			return
		}
		if r.URL.Path != "/wiki/rest/api/content/search" {
			http.NotFound(w, r)
			return
		}
		searchReqs.Add(1)

		expand := r.URL.Query().Get("expand")
		if !strings.Contains(expand, "metadata.properties.okf_concept_id") {
			t.Errorf("expected expand query to include metadata.properties.okf_concept_id, got %q", expand)
		}

		batch := 0
		if cur := r.URL.Query().Get("cursor"); cur != "" {
			var err error
			batch, err = strconv.Atoi(strings.TrimPrefix(cur, "batch-"))
			if err != nil {
				t.Errorf("unexpected cursor %q: %v", cur, err)
			}
		}

		results := make([]map[string]any, 0, pageSize)
		start := batch * pageSize
		for i := start; i < start+pageSize; i++ {
			pageID := fmt.Sprintf("page-%d", i)
			ver := 1
			storage := unchangedHTML
			props := map[string]any{}

			switch {
			case i < 248:
				// Unchanged tracked page
				props["okf_concept_id"] = map[string]any{
					"value": map[string]any{"concept_id": fmt.Sprintf("concepts/tracked-%d", i)},
				}
			case i == 248:
				// Modified tracked page
				ver = 2
				storage = modifiedHTML
				props["okf_concept_id"] = map[string]any{
					"value": map[string]any{"concept_id": "concepts/tracked-248"},
				}
			case i == 499:
				// Newly adopted untracked page with inline okf_concept_id
				storage = adoptedHTML
				props["okf_concept_id"] = map[string]any{
					"value": map[string]any{"concept_id": "concepts/adopted-499"},
				}
			default:
				// Unrelated page with empty metadata.properties
			}

			results = append(results, map[string]any{
				"id":      pageID,
				"type":    "page",
				"title":   fmt.Sprintf("Page %d", i),
				"version": map[string]any{"number": ver},
				"body": map[string]any{
					"storage": map[string]any{
						"value":          storage,
						"representation": "storage",
					},
				},
				"metadata": map[string]any{
					"properties": props,
				},
			})
		}

		links := map[string]any{}
		if batch+1 < numBatches {
			links["next"] = fmt.Sprintf("/rest/api/content/search?cursor=batch-%d&limit=%d", batch+1, pageSize)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": results,
			"_links":  links,
		})
	}))
	defer server.Close()

	cc := NewConfluenceConnector(sm)
	cc.client = newRateLimitedClient(server.Client(), 0)
	cfg := &Config{}
	cfg.Connectors.Confluence = &ConfluenceConfig{
		BaseURL:  server.URL + "/wiki/rest/api",
		Token:    "tok",
		SpaceKey: "ENG",
	}
	if err := cc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	pulled, err := cc.Pull(context.Background())
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}

	if got := searchReqs.Load(); got != numBatches {
		t.Errorf("expected exactly %d search requests, got %d", numBatches, got)
	}
	if got := propReqs.Load(); got != 0 {
		t.Errorf("expected 0 /property/okf_concept_id requests, got %d", got)
	}
	if len(pulled) != 2 {
		t.Fatalf("expected 2 pulled concepts (1 modified + 1 adopted), got %d", len(pulled))
	}

	pulledByID := make(map[string]*bundle.Concept, len(pulled))
	for _, c := range pulled {
		pulledByID[c.ID] = c
	}
	if c, ok := pulledByID["concepts/tracked-248"]; !ok || !strings.Contains(c.Body, "Updated Confluence body") {
		t.Errorf("expected modified concept concepts/tracked-248 to be pulled, got %+v", pulledByID["concepts/tracked-248"])
	}
	if c, ok := pulledByID["concepts/adopted-499"]; !ok || !strings.Contains(c.Body, "Externally created Confluence page") {
		t.Errorf("expected adopted concept concepts/adopted-499 to be pulled, got %+v", pulledByID["concepts/adopted-499"])
	}
	if rev := sm.GetRemoteRevision("concepts/tracked-248", "confluence"); rev != "2" {
		t.Errorf("expected updated remote revision '2' for concepts/tracked-248, got %q", rev)
	}
	if ext := sm.GetExternalID("concepts/adopted-499", "confluence"); ext != "page-499" {
		t.Errorf("expected adopted external ID 'page-499', got %q", ext)
	}
	if rev := sm.GetRemoteRevision("concepts/adopted-499", "confluence"); rev != "1" {
		t.Errorf("expected adopted remote revision '1', got %q", rev)
	}
}

func TestJiraPull500IssuesInlinePropsAndShortCircuit(t *testing.T) {
	const (
		totalIssues = 500
		pageSize    = 50
		numBatches  = totalIssues / pageSize
	)

	dir := t.TempDir()
	sm := NewStateManager(dir)

	const (
		unchangedUpdatedWire = "2026-11-14T10:00:00.000+0000"
		modifiedUpdatedWire  = "2026-11-14T12:00:00.000+0000"
		unchangedUpdatedRev  = "2026-11-14T10:00:00Z"
		modifiedUpdatedRev   = "2026-11-14T12:00:00Z"
	)

	// Pre-populate 249 tracked issues (indices 0..248):
	// - 0..247 are unchanged
	// - 248 is modified remotely
	// Indices 249..498 are unrelated issues with empty properties: {}
	// Index 499 is a newly adopted untracked issue with inline okf_concept_id
	for i := range 249 {
		conceptID := fmt.Sprintf("concepts/tracked-%d", i)
		issueKey := fmt.Sprintf("ENG-%d", i+1)
		sm.SetExternalID(conceptID, "jira", issueKey)
		sm.SetRemoteRevision(conceptID, "jira", unchangedUpdatedRev)
	}

	modifiedADF := testJiraADF(t, "Modified Jira Concept", "Updated Jira description")
	adoptedADF := testJiraADF(t, "Adopted Jira Concept", "Externally created Jira issue")
	unchangedADF := testJiraADF(t, "Unchanged", "No changes")

	var searchReqs atomic.Int32
	var propReqs atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/properties/okf_concept_id") {
			propReqs.Add(1)
			http.Error(w, "unexpected property GET", http.StatusInternalServerError)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/rest/api/3/search/jql" {
			http.NotFound(w, r)
			return
		}
		searchReqs.Add(1)

		var reqBody struct {
			JQL           string   `json:"jql"`
			MaxResults    int      `json:"maxResults"`
			Fields        []string `json:"fields"`
			Properties    []string `json:"properties"`
			NextPageToken string   `json:"nextPageToken"`
		}
		if err := json.NewDecoder(r.Body).Decode(&reqBody); err != nil {
			t.Errorf("failed to decode SearchJQL request body: %v", err)
		}
		if len(reqBody.Properties) != 1 || reqBody.Properties[0] != "okf_concept_id" {
			t.Errorf("expected properties [\"okf_concept_id\"] in POST /rest/api/3/search/jql body, got %v", reqBody.Properties)
		}

		batch := 0
		if reqBody.NextPageToken != "" {
			var err error
			batch, err = strconv.Atoi(strings.TrimPrefix(reqBody.NextPageToken, "token-"))
			if err != nil {
				t.Errorf("unexpected nextPageToken %q: %v", reqBody.NextPageToken, err)
			}
		}

		issues := make([]map[string]any, 0, pageSize)
		start := batch * pageSize
		for i := start; i < start+pageSize; i++ {
			issueKey := fmt.Sprintf("ENG-%d", i+1)
			updated := unchangedUpdatedWire
			desc := unchangedADF
			props := map[string]any{}

			switch {
			case i < 248:
				props["okf_concept_id"] = map[string]any{"concept_id": fmt.Sprintf("concepts/tracked-%d", i)}
			case i == 248:
				updated = modifiedUpdatedWire
				desc = modifiedADF
				props["okf_concept_id"] = map[string]any{"concept_id": "concepts/tracked-248"}
			case i == 499:
				desc = adoptedADF
				props["okf_concept_id"] = map[string]any{"concept_id": "concepts/adopted-499"}
			default:
				// Unrelated issue with empty properties
			}

			issues = append(issues, map[string]any{
				"key": issueKey,
				"fields": map[string]any{
					"summary":     fmt.Sprintf("Issue %d", i+1),
					"updated":     updated,
					"description": desc,
				},
				"properties": props,
			})
		}

		nextToken := ""
		if batch+1 < numBatches {
			nextToken = fmt.Sprintf("token-%d", batch+1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issues":        issues,
			"nextPageToken": nextToken,
		})
	}))
	defer server.Close()

	jc := NewJiraConnector(sm)
	jc.client = newRateLimitedClient(server.Client(), 0)
	cfg := &Config{}
	cfg.Connectors.Jira = &JiraConfig{
		BaseURL:    server.URL + "/rest/api/3",
		Token:      "tok",
		ProjectKey: "ENG",
	}
	if err := jc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	pulled, err := jc.Pull(context.Background())
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}

	if got := searchReqs.Load(); got != numBatches {
		t.Errorf("expected exactly %d search requests, got %d", numBatches, got)
	}
	if got := propReqs.Load(); got != 0 {
		t.Errorf("expected 0 /properties/okf_concept_id requests, got %d", got)
	}
	if len(pulled) != 2 {
		t.Fatalf("expected 2 pulled concepts (1 modified + 1 adopted), got %d", len(pulled))
	}

	pulledByID := make(map[string]*bundle.Concept, len(pulled))
	for _, c := range pulled {
		pulledByID[c.ID] = c
	}
	if c, ok := pulledByID["concepts/tracked-248"]; !ok || !strings.Contains(c.Body, "Updated Jira description") {
		t.Errorf("expected modified concept concepts/tracked-248 to be pulled, got %+v", pulledByID["concepts/tracked-248"])
	}
	if c, ok := pulledByID["concepts/adopted-499"]; !ok || !strings.Contains(c.Body, "Externally created Jira issue") {
		t.Errorf("expected adopted concept concepts/adopted-499 to be pulled, got %+v", pulledByID["concepts/adopted-499"])
	}
	if rev := sm.GetRemoteRevision("concepts/tracked-248", "jira"); rev != modifiedUpdatedRev {
		t.Errorf("expected updated remote revision %q for concepts/tracked-248, got %q", modifiedUpdatedRev, rev)
	}
	if ext := sm.GetExternalID("concepts/adopted-499", "jira"); ext != "ENG-500" {
		t.Errorf("expected adopted external ID 'ENG-500', got %q", ext)
	}
	if rev := sm.GetRemoteRevision("concepts/adopted-499", "jira"); rev != unchangedUpdatedRev {
		t.Errorf("expected adopted remote revision %q, got %q", unchangedUpdatedRev, rev)
	}
}

func TestConfluencePullFallbackWithoutInlineProps(t *testing.T) {
	dir := t.TempDir()
	sm := NewStateManager(dir)
	sm.SetExternalID("concepts/tracked-1", "confluence", "page-tracked")
	sm.SetRemoteRevision("concepts/tracked-1", "confluence", "1")

	adoptedHTML := testConfluenceStorageHTML(t, "Fallback Adopted", "Loaded via fallback property GET")
	var propReqs atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/wiki/rest/api/content/search":
			// Deliberately omit metadata.properties to simulate older servers or minimal mocks
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{
						"id":      "page-tracked",
						"type":    "page",
						"version": map[string]any{"number": 1},
						"body":    map[string]any{"storage": map[string]any{"value": adoptedHTML}},
					},
					{
						"id":      "page-fallback",
						"type":    "page",
						"version": map[string]any{"number": 3},
						"body":    map[string]any{"storage": map[string]any{"value": adoptedHTML}},
					},
				},
			})
		case r.URL.Path == "/wiki/rest/api/content/page-fallback/property/okf_concept_id":
			propReqs.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"key":   "okf_concept_id",
				"value": "concepts/fallback-adopted",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cc := NewConfluenceConnector(sm)
	cc.client = newRateLimitedClient(server.Client(), 0)
	cfg := &Config{}
	cfg.Connectors.Confluence = &ConfluenceConfig{
		BaseURL:  server.URL + "/wiki/rest/api",
		Token:    "tok",
		SpaceKey: "ENG",
	}
	if err := cc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	pulled, err := cc.Pull(context.Background())
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if got := propReqs.Load(); got != 1 {
		t.Errorf("expected exactly 1 fallback property GET (for untracked page only), got %d", got)
	}
	if len(pulled) != 1 || pulled[0].ID != "concepts/fallback-adopted" {
		t.Fatalf("expected concepts/fallback-adopted to be pulled via fallback, got %+v", pulled)
	}
	if ext := sm.GetExternalID("concepts/fallback-adopted", "confluence"); ext != "page-fallback" {
		t.Errorf("expected external ID 'page-fallback', got %q", ext)
	}
}

func TestJiraPullFallbackWithoutInlineProps(t *testing.T) {
	dir := t.TempDir()
	sm := NewStateManager(dir)
	const (
		revWire = "2026-11-14T10:00:00.000+0000"
		rev     = "2026-11-14T10:00:00Z"
	)
	sm.SetExternalID("concepts/tracked-1", "jira", "ENG-1")
	sm.SetRemoteRevision("concepts/tracked-1", "jira", rev)

	adoptedADF := testJiraADF(t, "Fallback Jira", "Loaded via fallback property GET")
	var propReqs atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/search/jql":
			// Deliberately omit properties field to trigger fallback
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issues": []map[string]any{
					{
						"key": "ENG-1",
						"fields": map[string]any{
							"summary":     "Tracked",
							"updated":     revWire,
							"description": adoptedADF,
						},
					},
					{
						"key": "ENG-2",
						"fields": map[string]any{
							"summary":     "Fallback",
							"updated":     revWire,
							"description": adoptedADF,
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issue/ENG-2/properties/okf_concept_id":
			propReqs.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"key":   "okf_concept_id",
				"value": map[string]any{"concept_id": "concepts/jira-fallback"},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	jc := NewJiraConnector(sm)
	jc.client = newRateLimitedClient(server.Client(), 0)
	cfg := &Config{}
	cfg.Connectors.Jira = &JiraConfig{
		BaseURL:    server.URL + "/rest/api/3",
		Token:      "tok",
		ProjectKey: "ENG",
	}
	if err := jc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	pulled, err := jc.Pull(context.Background())
	if err != nil {
		t.Fatalf("Pull failed: %v", err)
	}
	if got := propReqs.Load(); got != 1 {
		t.Errorf("expected exactly 1 fallback property GET (for untracked issue only), got %d", got)
	}
	if len(pulled) != 1 || pulled[0].ID != "concepts/jira-fallback" {
		t.Fatalf("expected concepts/jira-fallback to be pulled via fallback, got %+v", pulled)
	}
	if ext := sm.GetExternalID("concepts/jira-fallback", "jira"); ext != "ENG-2" {
		t.Errorf("expected external ID 'ENG-2', got %q", ext)
	}
}

func TestPull500UnchangedLatencyAt5ReqPerSec(t *testing.T) {
	const (
		totalItems = 500
		pageSize   = 50
		numBatches = totalItems / pageSize
	)

	t.Run("Confluence", func(t *testing.T) {
		t.Parallel()
		sm := NewStateManager(t.TempDir())
		for i := range totalItems {
			sm.SetExternalID(fmt.Sprintf("concepts/c-%d", i), "confluence", fmt.Sprintf("p-%d", i))
			sm.SetRemoteRevision(fmt.Sprintf("concepts/c-%d", i), "confluence", "1")
		}

		var totalReqs atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			totalReqs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			batch := 0
			if cur := r.URL.Query().Get("cursor"); cur != "" {
				batch, _ = strconv.Atoi(strings.TrimPrefix(cur, "b-"))
			}
			results := make([]map[string]any, 0, pageSize)
			for i := batch * pageSize; i < (batch+1)*pageSize; i++ {
				results = append(results, map[string]any{
					"id":      fmt.Sprintf("p-%d", i),
					"type":    "page",
					"version": map[string]any{"number": 1},
					"metadata": map[string]any{
						"properties": map[string]any{
							"okf_concept_id": map[string]any{"value": fmt.Sprintf("concepts/c-%d", i)},
						},
					},
				})
			}
			links := map[string]any{}
			if batch+1 < numBatches {
				links["next"] = fmt.Sprintf("/rest/api/content/search?cursor=b-%d&limit=%d", batch+1, pageSize)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": results,
				"_links":  links,
			})
		}))
		defer server.Close()

		cc := NewConfluenceConnector(sm)
		cc.client = newRateLimitedClient(server.Client(), 5.0)
		cfg := &Config{}
		cfg.Connectors.Confluence = &ConfluenceConfig{
			BaseURL:  server.URL + "/wiki/rest/api",
			Token:    "tok",
			SpaceKey: "ENG",
		}
		if err := cc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		start := time.Now()
		pulled, err := cc.Pull(context.Background())
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 0 {
			t.Errorf("expected 0 pulled concepts for unchanged pages, got %d", len(pulled))
		}
		if got := totalReqs.Load(); got != numBatches {
			t.Errorf("expected %d HTTP requests, got %d", numBatches, got)
		}
		if elapsed >= 3*time.Second {
			t.Errorf("expected 500-item idle Confluence pull at 5.0 req/s to complete in <3s, took %v", elapsed)
		}
	})

	t.Run("Jira", func(t *testing.T) {
		t.Parallel()
		const (
			revWire = "2026-11-14T10:00:00.000+0000"
			rev     = "2026-11-14T10:00:00Z"
		)
		sm := NewStateManager(t.TempDir())
		for i := range totalItems {
			sm.SetExternalID(fmt.Sprintf("concepts/j-%d", i), "jira", fmt.Sprintf("ENG-%d", i+1))
			sm.SetRemoteRevision(fmt.Sprintf("concepts/j-%d", i), "jira", rev)
		}

		var totalReqs atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			totalReqs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			var reqBody struct {
				NextPageToken string `json:"nextPageToken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			batch := 0
			if reqBody.NextPageToken != "" {
				batch, _ = strconv.Atoi(strings.TrimPrefix(reqBody.NextPageToken, "t-"))
			}
			issues := make([]map[string]any, 0, pageSize)
			for i := batch * pageSize; i < (batch+1)*pageSize; i++ {
				issues = append(issues, map[string]any{
					"key": fmt.Sprintf("ENG-%d", i+1),
					"fields": map[string]any{
						"summary": fmt.Sprintf("Issue %d", i+1),
						"updated": revWire,
					},
					"properties": map[string]any{
						"okf_concept_id": map[string]any{"concept_id": fmt.Sprintf("concepts/j-%d", i)},
					},
				})
			}
			nextToken := ""
			if batch+1 < numBatches {
				nextToken = fmt.Sprintf("t-%d", batch+1)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issues":        issues,
				"nextPageToken": nextToken,
			})
		}))
		defer server.Close()

		jc := NewJiraConnector(sm)
		jc.client = newRateLimitedClient(server.Client(), 5.0)
		cfg := &Config{}
		cfg.Connectors.Jira = &JiraConfig{
			BaseURL:    server.URL + "/rest/api/3",
			Token:      "tok",
			ProjectKey: "ENG",
		}
		if err := jc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		start := time.Now()
		pulled, err := jc.Pull(context.Background())
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 0 {
			t.Errorf("expected 0 pulled concepts for unchanged issues, got %d", len(pulled))
		}
		if got := totalReqs.Load(); got != numBatches {
			t.Errorf("expected %d HTTP requests, got %d", numBatches, got)
		}
		if elapsed >= 3*time.Second {
			t.Errorf("expected 500-item idle Jira pull at 5.0 req/s to complete in <3s, took %v", elapsed)
		}
	})

	t.Run("Notion", func(t *testing.T) {
		t.Parallel()
		const (
			notionPageSize   = 100
			notionNumBatches = totalItems / notionPageSize
			rev              = "2026-11-14T10:00:00Z"
		)
		sm := NewStateManager(t.TempDir())
		for i := range totalItems {
			sm.SetExternalID(fmt.Sprintf("concepts/n-%d", i), "notion", fmt.Sprintf("np-%d", i))
			sm.SetRemoteRevision(fmt.Sprintf("concepts/n-%d", i), "notion", rev)
		}

		var totalReqs atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			totalReqs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			var reqBody struct {
				StartCursor string `json:"start_cursor"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			batch := 0
			if reqBody.StartCursor != "" {
				batch, _ = strconv.Atoi(strings.TrimPrefix(reqBody.StartCursor, "nc-"))
			}
			results := make([]map[string]any, 0, notionPageSize)
			for i := batch * notionPageSize; i < (batch+1)*notionPageSize; i++ {
				results = append(results, map[string]any{
					"object":           "page",
					"id":               fmt.Sprintf("np-%d", i),
					"last_edited_time": rev,
					"parent": map[string]any{
						"type":    "page_id",
						"page_id": "parent-root",
					},
					"properties": map[string]any{
						"okf_concept_id": map[string]any{
							"type":      "rich_text",
							"rich_text": []map[string]any{{"plain_text": fmt.Sprintf("concepts/n-%d", i)}},
						},
					},
				})
			}
			hasMore := batch+1 < notionNumBatches
			nextCursor := ""
			if hasMore {
				nextCursor = fmt.Sprintf("nc-%d", batch+1)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":      "list",
				"results":     results,
				"has_more":    hasMore,
				"next_cursor": nextCursor,
			})
		}))
		defer server.Close()

		nc := NewNotionConnector(sm)
		nc.client = newRateLimitedClient(server.Client(), 3.0)
		cfg := &Config{}
		cfg.Connectors.Notion = &NotionConfig{
			BaseURL:  server.URL + "/v1",
			Token:    "tok",
			ParentID: "parent-root",
		}
		if err := nc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		start := time.Now()
		pulled, err := nc.Pull(context.Background())
		elapsed := time.Since(start)
		t.Logf("Notion baseline (500 unchanged, zero LastSync): reqs=%d elapsed=%v", totalReqs.Load(), elapsed)
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 0 {
			t.Errorf("expected 0 pulled concepts for unchanged Notion pages, got %d", len(pulled))
		}
		if got := totalReqs.Load(); got != notionNumBatches {
			t.Errorf("expected %d HTTP requests, got %d", notionNumBatches, got)
		}
		if elapsed >= 3*time.Second {
			t.Errorf("expected 500-item idle Notion pull at 3.0 req/s to complete in <3s, took %v", elapsed)
		}
	})

	t.Run("ConfluenceIncremental", func(t *testing.T) {
		t.Parallel()
		sm := NewStateManager(t.TempDir())
		for i := range totalItems {
			sm.SetExternalID(fmt.Sprintf("concepts/c-%d", i), "confluence", fmt.Sprintf("p-%d", i))
			sm.SetRemoteRevision(fmt.Sprintf("concepts/c-%d", i), "confluence", "1")
		}
		sm.UpdateLastSync(time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC))

		var totalReqs atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			totalReqs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			cql := r.URL.Query().Get("cql")
			if strings.Contains(cql, `lastModified >= now("-`) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"results": []map[string]any{},
					"_links":  map[string]any{},
				})
				return
			}
			// Fallback if cutoff filter is missing: paginate all 500 unchanged items.
			batch := 0
			if cur := r.URL.Query().Get("cursor"); cur != "" {
				batch, _ = strconv.Atoi(strings.TrimPrefix(cur, "b-"))
			}
			results := make([]map[string]any, 0, pageSize)
			for i := batch * pageSize; i < (batch+1)*pageSize; i++ {
				results = append(results, map[string]any{
					"id":      fmt.Sprintf("p-%d", i),
					"type":    "page",
					"version": map[string]any{"number": 1},
				})
			}
			links := map[string]any{}
			if batch+1 < numBatches {
				links["next"] = fmt.Sprintf("/rest/api/content/search?cursor=b-%d&limit=%d", batch+1, pageSize)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": results,
				"_links":  links,
			})
		}))
		defer server.Close()

		cc := NewConfluenceConnector(sm)
		cc.client = newRateLimitedClient(server.Client(), 5.0)
		cfg := &Config{}
		cfg.Connectors.Confluence = &ConfluenceConfig{
			BaseURL:  server.URL + "/wiki/rest/api",
			Token:    "tok",
			SpaceKey: "ENG",
		}
		if err := cc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		start := time.Now()
		pulled, err := cc.Pull(context.Background())
		elapsed := time.Since(start)
		t.Logf("Confluence incremental (500 unchanged, LastSync set): reqs=%d elapsed=%v", totalReqs.Load(), elapsed)
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 0 {
			t.Errorf("expected 0 pulled concepts for incremental unchanged Confluence pages, got %d", len(pulled))
		}
		if got := totalReqs.Load(); got != 1 {
			t.Errorf("expected 1 HTTP request for incremental Confluence pull, got %d", got)
		}
		if elapsed >= 500*time.Millisecond {
			t.Errorf("expected incremental Confluence pull to complete quickly, took %v", elapsed)
		}
	})

	t.Run("JiraIncremental", func(t *testing.T) {
		t.Parallel()
		const (
			revWire = "2026-11-14T10:00:00.000+0000"
			rev     = "2026-11-14T10:00:00Z"
		)
		sm := NewStateManager(t.TempDir())
		for i := range totalItems {
			sm.SetExternalID(fmt.Sprintf("concepts/j-%d", i), "jira", fmt.Sprintf("ENG-%d", i+1))
			sm.SetRemoteRevision(fmt.Sprintf("concepts/j-%d", i), "jira", rev)
		}
		sm.UpdateLastSync(time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC))

		var totalReqs atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			totalReqs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			var reqBody struct {
				JQL           string `json:"jql"`
				NextPageToken string `json:"nextPageToken"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			if strings.Contains(reqBody.JQL, `updated >= "-`) {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"issues":        []map[string]any{},
					"nextPageToken": "",
				})
				return
			}
			// Fallback if cutoff filter is missing: paginate all 500 unchanged items.
			batch := 0
			if reqBody.NextPageToken != "" {
				batch, _ = strconv.Atoi(strings.TrimPrefix(reqBody.NextPageToken, "t-"))
			}
			issues := make([]map[string]any, 0, pageSize)
			for i := batch * pageSize; i < (batch+1)*pageSize; i++ {
				issues = append(issues, map[string]any{
					"key": fmt.Sprintf("ENG-%d", i+1),
					"fields": map[string]any{
						"summary": fmt.Sprintf("Issue %d", i+1),
						"updated": revWire,
					},
				})
			}
			nextToken := ""
			if batch+1 < numBatches {
				nextToken = fmt.Sprintf("t-%d", batch+1)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issues":        issues,
				"nextPageToken": nextToken,
			})
		}))
		defer server.Close()

		jc := NewJiraConnector(sm)
		jc.client = newRateLimitedClient(server.Client(), 5.0)
		cfg := &Config{}
		cfg.Connectors.Jira = &JiraConfig{
			BaseURL:    server.URL + "/rest/api/3",
			Token:      "tok",
			ProjectKey: "ENG",
		}
		if err := jc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		start := time.Now()
		pulled, err := jc.Pull(context.Background())
		elapsed := time.Since(start)
		t.Logf("Jira incremental (500 unchanged, LastSync set): reqs=%d elapsed=%v", totalReqs.Load(), elapsed)
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 0 {
			t.Errorf("expected 0 pulled concepts for incremental unchanged Jira issues, got %d", len(pulled))
		}
		if got := totalReqs.Load(); got != 1 {
			t.Errorf("expected 1 HTTP request for incremental Jira pull, got %d", got)
		}
		if elapsed >= 500*time.Millisecond {
			t.Errorf("expected incremental Jira pull to complete quickly, took %v", elapsed)
		}
	})

	t.Run("NotionIncremental", func(t *testing.T) {
		t.Parallel()
		const (
			notionPageSize   = 100
			notionNumBatches = totalItems / notionPageSize
			rev              = "2026-11-14T10:00:00Z"
		)
		sm := NewStateManager(t.TempDir())
		for i := range totalItems {
			sm.SetExternalID(fmt.Sprintf("concepts/n-%d", i), "notion", fmt.Sprintf("np-%d", i))
			sm.SetRemoteRevision(fmt.Sprintf("concepts/n-%d", i), "notion", rev)
		}
		sm.UpdateLastSync(time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC))

		var totalReqs atomic.Int32
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			totalReqs.Add(1)
			w.Header().Set("Content-Type", "application/json")
			var reqBody struct {
				StartCursor string `json:"start_cursor"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			batch := 0
			if reqBody.StartCursor != "" {
				batch, _ = strconv.Atoi(strings.TrimPrefix(reqBody.StartCursor, "nc-"))
			}
			results := make([]map[string]any, 0, notionPageSize)
			for i := batch * notionPageSize; i < (batch+1)*notionPageSize; i++ {
				results = append(results, map[string]any{
					"object":           "page",
					"id":               fmt.Sprintf("np-%d", i),
					"last_edited_time": rev,
					"parent": map[string]any{
						"type":    "page_id",
						"page_id": "parent-root",
					},
					"properties": map[string]any{
						"okf_concept_id": map[string]any{
							"type":      "rich_text",
							"rich_text": []map[string]any{{"plain_text": fmt.Sprintf("concepts/n-%d", i)}},
						},
					},
				})
			}
			hasMore := batch+1 < notionNumBatches
			nextCursor := ""
			if hasMore {
				nextCursor = fmt.Sprintf("nc-%d", batch+1)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":      "list",
				"results":     results,
				"has_more":    hasMore,
				"next_cursor": nextCursor,
			})
		}))
		defer server.Close()

		nc := NewNotionConnector(sm)
		nc.client = newRateLimitedClient(server.Client(), 3.0)
		cfg := &Config{}
		cfg.Connectors.Notion = &NotionConfig{
			BaseURL:  server.URL + "/v1",
			Token:    "tok",
			ParentID: "parent-root",
		}
		if err := nc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		start := time.Now()
		pulled, err := nc.Pull(context.Background())
		elapsed := time.Since(start)
		t.Logf("Notion incremental (500 unchanged, LastSync set): reqs=%d elapsed=%v", totalReqs.Load(), elapsed)
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 0 {
			t.Errorf("expected 0 pulled concepts for incremental unchanged Notion pages, got %d", len(pulled))
		}
		if got := totalReqs.Load(); got != 1 {
			t.Errorf("expected 1 HTTP request for incremental Notion pull, got %d", got)
		}
		if elapsed >= 500*time.Millisecond {
			t.Errorf("expected incremental Notion pull to complete quickly, took %v", elapsed)
		}
	})
}

func TestConfluencePullLastSyncCutoff(t *testing.T) {
	t.Run("ZeroLastSyncOmitsLastModified", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		var gotCQL string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCQL = r.URL.Query().Get("cql")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]any{}})
		}))
		defer server.Close()

		cc := NewConfluenceConnector(sm)
		cc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Confluence = &ConfluenceConfig{
			BaseURL:  server.URL + "/wiki/rest/api",
			Token:    "tok",
			SpaceKey: "ENG",
		}
		if err := cc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}
		if _, err := cc.Pull(context.Background()); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		wantCQL := `space = "ENG" AND type = "page"`
		if gotCQL != wantCQL {
			t.Errorf("expected CQL %q, got %q", wantCQL, gotCQL)
		}
		if strings.Contains(gotCQL, "lastModified") {
			t.Errorf("expected zero LastSync to omit lastModified, got %q", gotCQL)
		}
	})

	t.Run("NonZeroLastSyncAppendsRelativeCutoffAndSkipsUnchangedOverlap", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		// 10:00:30 PST (-08:00) == 18:00:30 UTC; now = 18:05:00 UTC -> cutoff = 17:58:30 UTC -> elapsed = 6m30s -> 7m
		fixedNow := time.Date(2026, 11, 14, 18, 5, 0, 0, time.UTC)
		sm.UpdateConnectorLastSync("confluence", time.Date(2026, 11, 14, 10, 0, 30, 0, time.FixedZone("PST", -8*3600)))
		sm.SetExternalID("concepts/overlap", "confluence", "page-overlap")
		sm.SetRemoteRevision("concepts/overlap", "confluence", "1")
		sm.SetExternalID("concepts/updated", "confluence", "page-updated")
		sm.SetRemoteRevision("concepts/updated", "confluence", "1")

		updatedHTML := testConfluenceStorageHTML(t, "Updated", "Fresh body")
		var gotCQL string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCQL = r.URL.Query().Get("cql")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []map[string]any{
					{
						"id":      "page-overlap",
						"type":    "page",
						"version": map[string]any{"number": 1},
						"body":    map[string]any{"storage": map[string]any{"value": "invalid-would-quarantine-if-parsed"}},
					},
					{
						"id":      "page-updated",
						"type":    "page",
						"version": map[string]any{"number": 2},
						"body":    map[string]any{"storage": map[string]any{"value": updatedHTML}},
					},
				},
			})
		}))
		defer server.Close()

		cc := NewConfluenceConnector(sm)
		cc.now = func() time.Time { return fixedNow }
		cc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Confluence = &ConfluenceConfig{
			BaseURL:  server.URL + "/wiki/rest/api",
			Token:    "tok",
			SpaceKey: "ENG",
		}
		if err := cc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}
		pulled, err := cc.Pull(context.Background())
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		wantCQL := `space = "ENG" AND type = "page" AND lastModified >= now("-7m")`
		if gotCQL != wantCQL {
			t.Errorf("expected CQL %q, got %q", wantCQL, gotCQL)
		}
		if len(pulled) != 1 || pulled[0].ID != "concepts/updated" {
			t.Fatalf("expected only concepts/updated to be pulled, got %+v", pulled)
		}
	})
}

func TestJiraBuildPullJQL(t *testing.T) {
	now := time.Date(2026, 11, 14, 10, 5, 0, 0, time.UTC)
	cutoff := time.Date(2026, 11, 14, 9, 58, 0, 0, time.UTC) // 7m before now

	tests := []struct {
		name         string
		projectKey   string
		customJQL    string
		cutoff       time.Time
		wantJQL      string
		wantSortDesc bool
	}{
		{
			name:         "default project zero cutoff",
			projectKey:   "ENG",
			wantJQL:      `project = "ENG" ORDER BY updated DESC`,
			wantSortDesc: true,
		},
		{
			name:         "default project with cutoff",
			projectKey:   "ENG",
			cutoff:       cutoff,
			wantJQL:      `project = "ENG" AND updated >= "-7m" ORDER BY updated DESC`,
			wantSortDesc: true,
		},
		{
			name:         "custom OR without ORDER BY",
			customJQL:    `project = "ENG" OR project = "OPS"`,
			cutoff:       cutoff,
			wantJQL:      `(project = "ENG" OR project = "OPS") AND updated >= "-7m"`,
			wantSortDesc: false,
		},
		{
			name:         "custom OR with ORDER BY priority",
			customJQL:    `project = "ENG" OR project = "OPS" ORDER BY priority ASC`,
			cutoff:       cutoff,
			wantJQL:      `(project = "ENG" OR project = "OPS") AND updated >= "-7m" ORDER BY priority ASC`,
			wantSortDesc: false,
		},
		{
			name:         "custom lowercase order by updated desc",
			customJQL:    `project = "ENG" OR labels = "okf" order by updated desc`,
			cutoff:       cutoff,
			wantJQL:      `(project = "ENG" OR labels = "okf") AND updated >= "-7m" order by updated desc`,
			wantSortDesc: true,
		},
		{
			name:         "custom existing updated filter with multi-key ORDER BY",
			customJQL:    `project = "ENG" AND updated >= -7d ORDER BY updated DESC, key ASC`,
			cutoff:       cutoff,
			wantJQL:      `(project = "ENG" AND updated >= -7d) AND updated >= "-7m" ORDER BY updated DESC, key ASC`,
			wantSortDesc: true,
		},
		{
			name:         "ORDER BY inside quoted string is not split",
			customJQL:    `project = "ENG" AND summary ~ "ORDER BY test"`,
			cutoff:       cutoff,
			wantJQL:      `(project = "ENG" AND summary ~ "ORDER BY test") AND updated >= "-7m"`,
			wantSortDesc: false,
		},
		{
			name:         "ORDER BY only",
			customJQL:    `ORDER BY updated DESC`,
			cutoff:       cutoff,
			wantJQL:      `updated >= "-7m" ORDER BY updated DESC`,
			wantSortDesc: true,
		},
		{
			name:         "fractional minutes round up",
			projectKey:   "ENG",
			cutoff:       now.Add(-6*time.Minute - 1*time.Second),
			wantJQL:      `project = "ENG" AND updated >= "-7m" ORDER BY updated DESC`,
			wantSortDesc: true,
		},
		{
			name:         "short elapsed clamps to incrementalSyncSkewBuffer",
			projectKey:   "ENG",
			cutoff:       now.Add(-30 * time.Second),
			wantJQL:      `project = "ENG" AND updated >= "-2m" ORDER BY updated DESC`,
			wantSortDesc: true,
		},
		{
			name:         "future cutoff omits incremental filter",
			projectKey:   "ENG",
			cutoff:       now.Add(5 * time.Minute),
			wantJQL:      `project = "ENG" ORDER BY updated DESC`,
			wantSortDesc: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotJQL, gotSort := buildJiraPullJQL(tc.projectKey, tc.customJQL, tc.cutoff, now)
			if gotJQL != tc.wantJQL {
				t.Errorf("JQL mismatch:\n got: %q\nwant: %q", gotJQL, tc.wantJQL)
			}
			if gotSort != tc.wantSortDesc {
				t.Errorf("sortedByUpdatedDesc mismatch: got %v, want %v", gotSort, tc.wantSortDesc)
			}
		})
	}
}

func TestJiraPullLastSyncCutoffAndEarlyExit(t *testing.T) {
	t.Run("DefaultJQLInjectsCutoffAndStopsOnOlderIssue", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		fixedNow := time.Date(2026, 11, 14, 10, 5, 0, 0, time.UTC)
		sm.UpdateConnectorLastSync("jira", time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC))
		sm.SetExternalID("concepts/new", "jira", "ENG-1")
		sm.SetRemoteRevision("concepts/new", "jira", "2026-11-14T09:00:00Z")
		sm.SetExternalID("concepts/overlap", "jira", "ENG-2")
		sm.SetRemoteRevision("concepts/overlap", "jira", "2026-11-14T09:59:00Z")
		sm.SetExternalID("concepts/old", "jira", "ENG-3")
		sm.SetRemoteRevision("concepts/old", "jira", "2026-11-14T08:00:00Z")

		newADF := testJiraADF(t, "New", "Fresh Jira update")
		var gotJQL string
		var reqs atomic.Int32

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			reqs.Add(1)
			var reqBody struct {
				JQL string `json:"jql"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			gotJQL = reqBody.JQL
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"issues": []map[string]any{
					{
						"key": "ENG-1",
						"fields": map[string]any{
							"summary":     "New",
							"updated":     "2026-11-14T10:05:00.000+0000",
							"description": newADF,
						},
					},
					{
						"key": "ENG-2",
						"fields": map[string]any{
							"summary": "Overlap unchanged",
							"updated": "2026-11-14T09:59:00.000+0000",
						},
					},
					{
						"key": "ENG-3",
						"fields": map[string]any{
							"summary": "Older than cutoff",
							"updated": "2026-11-14T09:57:59.000+0000",
						},
					},
				},
				"nextPageToken": "should-not-fetch-page-2",
			})
		}))
		defer server.Close()

		jc := NewJiraConnector(sm)
		jc.now = func() time.Time { return fixedNow }
		jc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Jira = &JiraConfig{
			BaseURL:    server.URL + "/rest/api/3",
			Token:      "tok",
			ProjectKey: "ENG",
		}
		if err := jc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		pulled, err := jc.Pull(context.Background())
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		wantJQL := `project = "ENG" AND updated >= "-7m" ORDER BY updated DESC`
		if gotJQL != wantJQL {
			t.Errorf("expected JQL %q, got %q", wantJQL, gotJQL)
		}
		if got := reqs.Load(); got != 1 {
			t.Errorf("expected early pagination exit after 1 request, got %d", got)
		}
		if len(pulled) != 1 || pulled[0].ID != "concepts/new" {
			t.Fatalf("expected only concepts/new to be pulled, got %+v", pulled)
		}
	})

	t.Run("CustomJQLWithORAndOrderBy", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		fixedNow := time.Date(2026, 11, 14, 10, 5, 0, 0, time.UTC)
		sm.UpdateConnectorLastSync("jira", time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC))

		var gotJQL string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var reqBody struct {
				JQL string `json:"jql"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			gotJQL = reqBody.JQL
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": []map[string]any{}})
		}))
		defer server.Close()

		jc := NewJiraConnector(sm)
		jc.now = func() time.Time { return fixedNow }
		jc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Jira = &JiraConfig{
			BaseURL: server.URL + "/rest/api/3",
			Token:   "tok",
			JQL:     `project = "ENG" OR project = "OPS" ORDER BY priority ASC`,
		}
		if err := jc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}
		if _, err := jc.Pull(context.Background()); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		wantJQL := `(project = "ENG" OR project = "OPS") AND updated >= "-7m" ORDER BY priority ASC`
		if gotJQL != wantJQL {
			t.Errorf("expected JQL %q, got %q", wantJQL, gotJQL)
		}
	})
}

func TestNotionPullSortCutoffAndParentID(t *testing.T) {
	t.Run("SortDescendingAndEarlyExitAtLastSyncCutoff", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		sm.UpdateLastSync(time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC))
		sm.SetExternalID("concepts/overlap", "notion", "page-overlap")
		sm.SetRemoteRevision("concepts/overlap", "notion", "2026-11-14T09:59:00Z")

		var searchReqs atomic.Int32
		var blockReqs atomic.Int32
		var gotSortTimestamp, gotSortDirection string

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v1/search":
				searchReqs.Add(1)
				var reqBody struct {
					Sort *struct {
						Timestamp string `json:"timestamp"`
						Direction string `json:"direction"`
					} `json:"sort"`
				}
				_ = json.NewDecoder(r.Body).Decode(&reqBody)
				if reqBody.Sort != nil {
					gotSortTimestamp = reqBody.Sort.Timestamp
					gotSortDirection = reqBody.Sort.Direction
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object": "list",
					"results": []map[string]any{
						{
							"object":           "page",
							"id":               "page-new",
							"last_edited_time": "2026-11-14T10:05:00Z",
							"parent":           map[string]any{"type": "page_id", "page_id": "parent-1"},
							"properties": map[string]any{
								"okf_concept_id": map[string]any{
									"type":      "rich_text",
									"rich_text": []map[string]any{{"plain_text": "concepts/new"}},
								},
							},
						},
						{
							"object":           "page",
							"id":               "page-overlap",
							"last_edited_time": "2026-11-14T09:59:00Z",
							"parent":           map[string]any{"type": "page_id", "page_id": "parent-1"},
							"properties": map[string]any{
								"okf_concept_id": map[string]any{
									"type":      "rich_text",
									"rich_text": []map[string]any{{"plain_text": "concepts/overlap"}},
								},
							},
						},
						{
							"object":           "page",
							"id":               "page-old",
							"last_edited_time": "2026-11-14T09:57:59Z",
							"parent":           map[string]any{"type": "page_id", "page_id": "parent-1"},
							"properties": map[string]any{
								"okf_concept_id": map[string]any{
									"type":      "rich_text",
									"rich_text": []map[string]any{{"plain_text": "concepts/old"}},
								},
							},
						},
					},
					"has_more":    true,
					"next_cursor": "should-not-fetch-page-2",
				})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-new/children":
				blockReqs.Add(1)
				_, _ = w.Write([]byte(`{"object":"list","results":[{"object":"block","id":"b1","type":"code","code":{"rich_text":[{"plain_text":"type: Metric\ntitle: New\n"}]}},{"object":"block","id":"b2","type":"paragraph","paragraph":{"rich_text":[{"plain_text":"Updated body"}]}}],"has_more":false}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		nc := NewNotionConnector(sm)
		nc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Notion = &NotionConfig{
			BaseURL:  server.URL + "/v1",
			Token:    "tok",
			ParentID: "parent-1",
		}
		if err := nc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		pulled, err := nc.Pull(context.Background())
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if gotSortTimestamp != "last_edited_time" || gotSortDirection != "descending" {
			t.Errorf("expected sort last_edited_time descending, got timestamp=%q direction=%q", gotSortTimestamp, gotSortDirection)
		}
		if got := searchReqs.Load(); got != 1 {
			t.Errorf("expected 1 search request due to LastSync cutoff exit, got %d", got)
		}
		if got := blockReqs.Load(); got != 1 {
			t.Errorf("expected 1 block fetch (only page-new), got %d", got)
		}
		if len(pulled) != 1 || pulled[0].ID != "concepts/new" {
			t.Fatalf("expected only concepts/new to be pulled, got %+v", pulled)
		}
	})

	t.Run("ParentIDFiltersUnrelatedPagesUnlessTracked", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		sm.SetExternalID("concepts/tracked-elsewhere", "notion", "page-tracked-other")
		sm.SetRemoteRevision("concepts/tracked-elsewhere", "notion", "2026-11-14T08:00:00Z")

		var unrelatedBlockFetched atomic.Bool
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodPost && r.URL.Path == "/v1/search":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object": "list",
					"results": []map[string]any{
						{
							"object":           "page",
							"id":               "page-child",
							"last_edited_time": "2026-11-14T10:00:00Z",
							"parent":           map[string]any{"type": "page_id", "page_id": "parent-1"},
							"properties": map[string]any{
								"okf_concept_id": map[string]any{
									"type":      "rich_text",
									"rich_text": []map[string]any{{"plain_text": "concepts/child"}},
								},
							},
						},
						{
							"object":           "page",
							"id":               "page-unrelated",
							"last_edited_time": "2026-11-14T10:00:00Z",
							"parent":           map[string]any{"type": "page_id", "page_id": "parent-other"},
							"properties": map[string]any{
								"okf_concept_id": map[string]any{
									"type":      "rich_text",
									"rich_text": []map[string]any{{"plain_text": "concepts/unrelated"}},
								},
							},
						},
						{
							"object":           "page",
							"id":               "page-tracked-other",
							"last_edited_time": "2026-11-14T10:00:00Z",
							"parent":           map[string]any{"type": "page_id", "page_id": "parent-other"},
							"properties":       map[string]any{},
						},
					},
					"has_more": false,
				})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-unrelated/children":
				unrelatedBlockFetched.Store(true)
				http.Error(w, "should not fetch unrelated page blocks", http.StatusInternalServerError)
			case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
				_, _ = w.Write([]byte(`{"object":"list","results":[{"object":"block","id":"b1","type":"code","code":{"rich_text":[{"plain_text":"type: Metric\ntitle: OK\n"}]}},{"object":"block","id":"b2","type":"paragraph","paragraph":{"rich_text":[{"plain_text":"Body"}]}}],"has_more":false}`))
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		nc := NewNotionConnector(sm)
		nc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Notion = &NotionConfig{
			BaseURL:  server.URL + "/v1",
			Token:    "tok",
			ParentID: "parent-1",
		}
		if err := nc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		pulled, err := nc.Pull(context.Background())
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if unrelatedBlockFetched.Load() {
			t.Errorf("expected unrelated page outside ParentID not to be fetched")
		}
		if len(pulled) != 2 {
			t.Fatalf("expected 2 pulled concepts (child + tracked-elsewhere), got %d", len(pulled))
		}
		gotIDs := map[string]bool{}
		for _, c := range pulled {
			gotIDs[c.ID] = true
		}
		if !gotIDs["concepts/child"] || !gotIDs["concepts/tracked-elsewhere"] {
			t.Errorf("unexpected pulled concept IDs: %+v", gotIDs)
		}
	})
}

// initBareGitRepoWithMain creates a local bare git repository with an initial commit on branch "main".
func initBareGitRepoWithMain(t *testing.T) string {
	t.Helper()

	bareDir := filepath.Join(t.TempDir(), "remote.git")
	bareRepo, err := git.PlainInit(bareDir, true)
	if err != nil {
		t.Fatalf("failed to init bare repo: %v", err)
	}
	if err := bareRepo.Storer.SetReference(plumbing.NewSymbolicReference(plumbing.HEAD, plumbing.NewBranchReferenceName("main"))); err != nil {
		t.Fatalf("failed to set bare repo HEAD to main: %v", err)
	}

	seedDir := filepath.Join(t.TempDir(), "seed")
	seedRepo, err := git.PlainInit(seedDir, false)
	if err != nil {
		t.Fatalf("failed to init seed repo: %v", err)
	}
	if _, err := seedRepo.CreateRemote(&config.RemoteConfig{
		Name: "origin",
		URLs: []string{bareDir},
	}); err != nil {
		t.Fatalf("failed to add origin remote: %v", err)
	}

	readmePath := filepath.Join(seedDir, "README.md")
	if err := os.WriteFile(readmePath, []byte("# Test Repo\n"), 0644); err != nil {
		t.Fatalf("failed to write seed README: %v", err)
	}
	w, err := seedRepo.Worktree()
	if err != nil {
		t.Fatalf("failed to get seed worktree: %v", err)
	}
	if _, err := w.Add("README.md"); err != nil {
		t.Fatalf("failed to stage README: %v", err)
	}
	commitHash, err := w.Commit("initial commit", &git.CommitOptions{
		Author: &object.Signature{
			Name:  "Test",
			Email: "test@example.com",
			When:  time.Now(),
		},
	})
	if err != nil {
		t.Fatalf("failed to commit seed: %v", err)
	}

	mainRef := plumbing.NewHashReference(plumbing.NewBranchReferenceName("main"), commitHash)
	if err := seedRepo.Storer.SetReference(mainRef); err != nil {
		t.Fatalf("failed to create main ref: %v", err)
	}
	if err := seedRepo.Push(&git.PushOptions{
		RemoteName: "origin",
		RefSpecs:   []config.RefSpec{"refs/heads/main:refs/heads/main"},
	}); err != nil {
		t.Fatalf("failed to push main to bare repo: %v", err)
	}

	return bareDir
}

func TestGitConnectorIsolatedTempDir(t *testing.T) {
	bareRepo := initBareGitRepoWithMain(t)
	isolatedTmp := t.TempDir()
	t.Setenv("TMPDIR", isolatedTmp)

	// Pre-create the legacy deterministic temp directory with a marker file.
	h := sha256.Sum256([]byte(bareRepo))
	predictableDir := filepath.Join(isolatedTmp, "okf-sync-git-"+hex.EncodeToString(h[:])[:12])
	if err := os.MkdirAll(predictableDir, 0755); err != nil {
		t.Fatalf("failed to create predictable dir: %v", err)
	}
	markerPath := filepath.Join(predictableDir, "marker.txt")
	if err := os.WriteFile(markerPath, []byte("preexisting-marker"), 0644); err != nil {
		t.Fatalf("failed to write marker: %v", err)
	}

	gc := NewGitConnector(NewStateManager(t.TempDir()))
	cfg := &Config{}
	cfg.Connectors.Git = &GitConfig{
		Repo:   bareRepo,
		Branch: "main",
	}

	if err := gc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	cloneDir := gc.clonePath
	if cloneDir == "" || cloneDir == predictableDir {
		t.Fatalf("expected isolated temp dir different from %q, got %q", predictableDir, cloneDir)
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(cloneDir)
		if err != nil {
			t.Fatalf("failed to stat clone dir: %v", err)
		}
		if perm := info.Mode().Perm(); perm != 0700 {
			t.Errorf("expected clone dir permissions 0700, got %o", perm)
		}
	}

	// Legacy deterministic dir and its marker file must be untouched.
	gotMarker, err := os.ReadFile(markerPath)
	if err != nil || string(gotMarker) != "preexisting-marker" {
		t.Fatalf("expected marker.txt to remain intact, got %q (err=%v)", string(gotMarker), err)
	}

	// Close must clean up the temporary clone directory without touching predictableDir.
	if err := gc.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if _, err := os.Stat(cloneDir); !os.IsNotExist(err) {
		t.Errorf("expected clone dir %q to be removed on Close, stat err=%v", cloneDir, err)
	}
	if _, err := os.Stat(markerPath); err != nil {
		t.Errorf("expected marker.txt to still exist after Close, err=%v", err)
	}
}

func TestGitConnectorValidPushAndPull(t *testing.T) {
	for _, subpath := range []string{"", "concepts", "docs/concepts"} {
		t.Run("subpath="+subpath, func(t *testing.T) {
			bareRepo := initBareGitRepoWithMain(t)
			cfg := &Config{}
			cfg.Connectors.Git = &GitConfig{
				Repo:   bareRepo,
				Branch: "main",
				Path:   subpath,
			}

			pusher := NewGitConnector(NewStateManager(t.TempDir()))
			if err := pusher.Initialize(context.Background(), cfg); err != nil {
				t.Fatalf("pusher Initialize failed: %v", err)
			}
			defer func() { _ = pusher.Close() }()

			concept := &bundle.Concept{
				ID:   "tables/users",
				Path: "tables/users.md",
				Frontmatter: bundle.Frontmatter{
					Type:  "Table",
					Title: "Users",
				},
				Body: "Stores user records.\n",
			}
			if err := pusher.Push(context.Background(), []*bundle.Concept{concept}); err != nil {
				t.Fatalf("Push failed: %v", err)
			}

			puller := NewGitConnector(NewStateManager(t.TempDir()))
			if err := puller.Initialize(context.Background(), cfg); err != nil {
				t.Fatalf("puller Initialize failed: %v", err)
			}
			defer func() { _ = puller.Close() }()

			pulled, err := puller.Pull(context.Background())
			if err != nil {
				t.Fatalf("Pull failed: %v", err)
			}
			if len(pulled) != 1 {
				t.Fatalf("expected 1 pulled concept, got %d", len(pulled))
			}
			if pulled[0].Frontmatter.Title != "Users" || !strings.Contains(pulled[0].Body, "Stores user records.") {
				t.Errorf("unexpected pulled concept: %+v", pulled[0])
			}
		})
	}
}

func TestGitConnectorPathTraversalRejected(t *testing.T) {
	bareRepo := initBareGitRepoWithMain(t)
	isolatedTmp := t.TempDir()
	t.Setenv("TMPDIR", isolatedTmp)

	badSubpaths := []string{
		"../okf-escaped-canary",
		"docs/../../escape",
		"/tmp/okf-abs-escape",
		".",
		"./",
		".git",
		".git/hooks",
		"docs/../.git",
	}

	for _, bad := range badSubpaths {
		t.Run("Initialize_bad_subpath="+bad, func(t *testing.T) {
			gc := NewGitConnector(NewStateManager(t.TempDir()))
			cfg := &Config{}
			cfg.Connectors.Git = &GitConfig{
				Repo:   bareRepo,
				Branch: "main",
				Path:   bad,
			}
			if err := gc.Initialize(context.Background(), cfg); err == nil {
				_ = gc.Close()
				t.Fatalf("expected Initialize to reject subpath %q", bad)
			}
		})
	}

	// Initialize validly, then test Push and Pull with mutated unsafe subpaths and unsafe concept paths.
	gc := NewGitConnector(NewStateManager(t.TempDir()))
	cfg := &Config{}
	cfg.Connectors.Git = &GitConfig{
		Repo:   bareRepo,
		Branch: "main",
		Path:   "concepts",
	}
	if err := gc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	defer func() { _ = gc.Close() }()

	gitConfigBefore, err := os.ReadFile(filepath.Join(gc.clonePath, ".git", "config"))
	if err != nil {
		t.Fatalf("failed to read .git/config: %v", err)
	}

	for _, bad := range badSubpaths {
		t.Run("Push_and_Pull_mutated_subpath="+bad, func(t *testing.T) {
			gc.config.Path = bad
			defer func() { gc.config.Path = "concepts" }()

			c := &bundle.Concept{
				ID:          "canary",
				Path:        "canary.md",
				Frontmatter: bundle.Frontmatter{Type: "Table", Title: "Canary"},
				Body:        "escaped",
			}
			if err := gc.Push(context.Background(), []*bundle.Concept{c}); err == nil {
				t.Errorf("expected Push to reject subpath %q", bad)
			}
			if _, err := gc.Pull(context.Background()); err == nil {
				t.Errorf("expected Pull to reject subpath %q", bad)
			}
		})
	}

	badConceptPaths := []string{
		"",
		"   ",
		".",
		"./",
		"../escape.md",
		"../../okf-escaped-canary/canary.md",
		"/tmp/okf-abs-canary.md",
		".git/config",
		"sub/../../.git/config",
	}
	for _, bad := range badConceptPaths {
		t.Run("Push_bad_concept_path="+bad, func(t *testing.T) {
			c := &bundle.Concept{
				ID:          "bad",
				Path:        bad,
				Frontmatter: bundle.Frontmatter{Type: "Table", Title: "Bad"},
				Body:        "malicious",
			}
			if err := gc.Push(context.Background(), []*bundle.Concept{c}); err == nil {
				t.Errorf("expected Push to reject concept path %q", bad)
			}
		})
	}

	if _, err := os.Stat(filepath.Join(isolatedTmp, "okf-escaped-canary")); !os.IsNotExist(err) {
		t.Errorf("expected no escaped directory in isolatedTmp, stat err=%v", err)
	}
	gitConfigAfter, err := os.ReadFile(filepath.Join(gc.clonePath, ".git", "config"))
	if err != nil {
		t.Fatalf("failed to re-read .git/config: %v", err)
	}
	if string(gitConfigBefore) != string(gitConfigAfter) {
		t.Errorf("expected .git/config to remain unmodified")
	}
}

func TestGitConnectorSymlinkEscapeRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation requires elevated privileges on Windows")
	}

	bareRepo := initBareGitRepoWithMain(t)
	outsideDir := t.TempDir()
	outsideConcept := filepath.Join(outsideDir, "secret.md")
	if err := os.WriteFile(outsideConcept, []byte("---\ntype: Table\ntitle: Secret\n---\nTop secret\n"), 0644); err != nil {
		t.Fatalf("failed to write outside concept: %v", err)
	}

	t.Run("Push_and_Pull_symlinked_subpath", func(t *testing.T) {
		gc := NewGitConnector(NewStateManager(t.TempDir()))
		cfg := &Config{}
		cfg.Connectors.Git = &GitConfig{Repo: bareRepo, Branch: "main", Path: "concepts"}
		if err := gc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}
		defer func() { _ = gc.Close() }()

		if err := os.Symlink(outsideDir, filepath.Join(gc.clonePath, "concepts")); err != nil {
			t.Fatalf("failed to create subpath symlink: %v", err)
		}

		c := &bundle.Concept{
			ID:          "canary",
			Path:        "canary.md",
			Frontmatter: bundle.Frontmatter{Type: "Table", Title: "Canary"},
			Body:        "should not escape",
		}
		if err := gc.Push(context.Background(), []*bundle.Concept{c}); err == nil {
			t.Errorf("expected Push to reject symlinked subpath")
		}
		if _, err := os.Stat(filepath.Join(outsideDir, "canary.md")); !os.IsNotExist(err) {
			t.Errorf("expected canary.md not to be written outside clonePath")
		}

		if _, err := gc.Pull(context.Background()); err == nil {
			t.Errorf("expected Pull to reject symlinked subpath")
		}
	})

	t.Run("Push_symlinked_subdir_and_file", func(t *testing.T) {
		gc := NewGitConnector(NewStateManager(t.TempDir()))
		cfg := &Config{}
		cfg.Connectors.Git = &GitConfig{Repo: bareRepo, Branch: "main", Path: "concepts"}
		if err := gc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}
		defer func() { _ = gc.Close() }()

		conceptsDir := filepath.Join(gc.clonePath, "concepts")
		if err := os.MkdirAll(conceptsDir, 0755); err != nil {
			t.Fatalf("failed to create concepts dir: %v", err)
		}
		// Symlinked intermediate directory pointing outside
		if err := os.Symlink(outsideDir, filepath.Join(conceptsDir, "escape_dir")); err != nil {
			t.Fatalf("failed to create subdir symlink: %v", err)
		}
		// Symlinked intermediate directory pointing to .git
		if err := os.Symlink(filepath.Join(gc.clonePath, ".git"), filepath.Join(conceptsDir, "git_dir")); err != nil {
			t.Fatalf("failed to create .git symlink: %v", err)
		}
		// Symlinked target file pointing outside
		outsideTarget := filepath.Join(outsideDir, "overwritten.md")
		if err := os.Symlink(outsideTarget, filepath.Join(conceptsDir, "sym.md")); err != nil {
			t.Fatalf("failed to create file symlink: %v", err)
		}

		for _, rel := range []string{"escape_dir/canary.md", "git_dir/config", "sym.md"} {
			c := &bundle.Concept{
				ID:          "sym",
				Path:        rel,
				Frontmatter: bundle.Frontmatter{Type: "Table", Title: "Sym"},
				Body:        "should not write",
			}
			if err := gc.Push(context.Background(), []*bundle.Concept{c}); err == nil {
				t.Errorf("expected Push to reject symlink path %q", rel)
			}
		}

		if _, err := os.Stat(filepath.Join(outsideDir, "canary.md")); !os.IsNotExist(err) {
			t.Errorf("expected canary.md not to be written through symlink subdir")
		}
		if _, err := os.Stat(outsideTarget); !os.IsNotExist(err) {
			t.Errorf("expected overwritten.md not to be created through symlink file")
		}
	})

	t.Run("Pull_symlinked_ancestor_dir", func(t *testing.T) {
		gc := NewGitConnector(NewStateManager(t.TempDir()))
		cfg := &Config{}
		cfg.Connectors.Git = &GitConfig{Repo: bareRepo, Branch: "main", Path: "docs/concepts"}
		if err := gc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}
		defer func() { _ = gc.Close() }()

		if err := os.Symlink(outsideDir, filepath.Join(gc.clonePath, "docs")); err != nil {
			t.Fatalf("failed to create ancestor symlink: %v", err)
		}
		if _, err := gc.Pull(context.Background()); err == nil {
			t.Errorf("expected Pull to reject symlinked ancestor directory")
		}
	})
}

func make20BlockNotionConcept(modifiedIdx int, modifiedText string) *bundle.Concept {
	// buildNotionBlocks creates 1 CodeBlock (frontmatter) + 1 ParagraphBlock per 2000-rune chunk.
	// 19 chunks of 2000 runes = 19 ParagraphBlocks + 1 CodeBlock = 20 blocks total.
	var sb strings.Builder
	for i := range 19 {
		var chunk string
		if i == modifiedIdx {
			chunk = modifiedText + strings.Repeat("m", notionMaxRichText-len(modifiedText))
		} else {
			prefix := fmt.Sprintf("para-%02d-", i)
			chunk = prefix + strings.Repeat("a", notionMaxRichText-len(prefix))
		}
		sb.WriteString(chunk)
	}
	return &bundle.Concept{
		ID:   "metrics/large-doc",
		Path: "metrics/large-doc.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Metric",
			Title: "Large Doc",
		},
		Body: sb.String(),
	}
}

func notionBlocksToChildrenJSON(t testing.TB, concept *bundle.Concept) []map[string]any {
	t.Helper()
	blocks, err := buildNotionBlocks(concept)
	if err != nil {
		t.Fatalf("buildNotionBlocks failed: %v", err)
	}
	out := make([]map[string]any, 0, len(blocks))
	for i, blk := range blocks {
		id := fmt.Sprintf("blk-%02d", i)
		switch b := blk.(type) {
		case notionapi.CodeBlock:
			rts := make([]map[string]any, 0, len(b.Code.RichText))
			for _, rt := range b.Code.RichText {
				content := ""
				if rt.Text != nil {
					content = rt.Text.Content
				}
				rts = append(rts, map[string]any{
					"type":       "text",
					"plain_text": content,
					"text":       map[string]any{"content": content},
				})
			}
			out = append(out, map[string]any{
				"object":           "block",
				"id":               id,
				"type":             "code",
				"last_edited_time": "2026-11-14T10:00:00Z",
				"code": map[string]any{
					"language":  b.Code.Language,
					"rich_text": rts,
				},
			})
		case notionapi.ParagraphBlock:
			rts := make([]map[string]any, 0, len(b.Paragraph.RichText))
			for _, rt := range b.Paragraph.RichText {
				content := ""
				if rt.Text != nil {
					content = rt.Text.Content
				}
				rts = append(rts, map[string]any{
					"type":       "text",
					"plain_text": content,
					"text":       map[string]any{"content": content},
				})
			}
			out = append(out, map[string]any{
				"object":           "block",
				"id":               id,
				"type":             "paragraph",
				"last_edited_time": "2026-11-14T10:00:00Z",
				"paragraph": map[string]any{
					"rich_text": rts,
				},
			})
		default:
			t.Fatalf("unexpected block type %T", blk)
		}
	}
	return out
}

func BenchmarkNotionUpdatePage20Blocks(b *testing.B) {
	const simulatedLatency = 20 * time.Millisecond

	initialConcept := make20BlockNotionConcept(-1, "")
	updatedConcept := make20BlockNotionConcept(5, "updated-paragraph-5-")
	existingChildren := notionBlocksToChildrenJSON(b, initialConcept)
	if len(existingChildren) != 20 {
		b.Fatalf("expected 20 blocks, got %d", len(existingChildren))
	}

	desiredBlocks, err := buildNotionBlocks(updatedConcept)
	if err != nil {
		b.Fatalf("buildNotionBlocks failed: %v", err)
	}

	var totalReqs atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		totalReqs.Add(1)
		time.Sleep(simulatedLatency)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-20/children":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":   "list",
				"results":  existingChildren,
				"has_more": false,
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/blocks/page-20/children":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"results": []map[string]any{
					{
						"object":           "block",
						"id":               "blk-new",
						"type":             "paragraph",
						"last_edited_time": "2026-11-14T12:00:00Z",
						"paragraph":        map[string]any{"rich_text": []any{}},
					},
				},
			})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/blocks/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":           "block",
				"id":               id,
				"type":             "paragraph",
				"last_edited_time": "2026-11-14T12:00:00Z",
				"paragraph":        map[string]any{"rich_text": []any{}},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/blocks/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":           "block",
				"id":               id,
				"type":             "paragraph",
				"archived":         true,
				"last_edited_time": "2026-11-14T12:00:00Z",
				"paragraph":        map[string]any{"rich_text": []any{}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/pages/page-20":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":           "page",
				"id":               "page-20",
				"last_edited_time": "2026-11-14T12:00:00Z",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	sm := NewStateManager(b.TempDir())
	nc := NewNotionConnector(sm)
	nc.client = newRateLimitedClient(server.Client(), 3.0)
	cfg := &Config{}
	cfg.Connectors.Notion = &NotionConfig{
		Token:    "tok",
		ParentID: "parent-1",
		BaseURL:  server.URL + "/v1",
	}
	if err := nc.Initialize(context.Background(), cfg); err != nil {
		b.Fatalf("Initialize failed: %v", err)
	}

	b.ResetTimer()
	for b.Loop() {
		if _, err := nc.updatePage(context.Background(), "page-20", desiredBlocks); err != nil {
			b.Fatalf("updatePage failed: %v", err)
		}
	}
	b.StopTimer()
	b.ReportMetric(float64(totalReqs.Load())/float64(b.N), "reqs/op")
}

func TestNotionUpdatePageInPlaceDiff(t *testing.T) {
	initialConcept := make20BlockNotionConcept(-1, "")
	updatedConcept := make20BlockNotionConcept(5, "updated-paragraph-5-")
	existingChildren := notionBlocksToChildrenJSON(t, initialConcept)
	if len(existingChildren) != 20 {
		t.Fatalf("expected 20 blocks, got %d", len(existingChildren))
	}

	var (
		listReqs    atomic.Int32
		updateReqs  atomic.Int32
		appendReqs  atomic.Int32
		deleteReqs  atomic.Int32
		pageGetReqs atomic.Int32
		updatedMu   sync.Mutex
		updatedIDs  []string
	)

	const updatedRev = "2026-11-14T12:34:56Z"

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-20/children":
			listReqs.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":   "list",
				"results":  existingChildren,
				"has_more": false,
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/blocks/page-20/children":
			appendReqs.Add(1)
			http.Error(w, "unexpected append", http.StatusInternalServerError)
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
			updateReqs.Add(1)
			id := strings.TrimPrefix(r.URL.Path, "/v1/blocks/")
			updatedMu.Lock()
			updatedIDs = append(updatedIDs, id)
			updatedMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":           "block",
				"id":               id,
				"type":             "paragraph",
				"last_edited_time": updatedRev,
				"paragraph":        map[string]any{"rich_text": []any{}},
			})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
			deleteReqs.Add(1)
			http.Error(w, "unexpected delete", http.StatusInternalServerError)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/pages/page-20":
			pageGetReqs.Add(1)
			http.Error(w, "unexpected page get", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	sm := NewStateManager(t.TempDir())
	sm.SetExternalID(updatedConcept.ID, "notion", "page-20")
	nc := NewNotionConnector(sm)
	nc.client = newRateLimitedClient(server.Client(), 0)
	cfg := &Config{}
	cfg.Connectors.Notion = &NotionConfig{
		Token:    "tok",
		ParentID: "parent-1",
		BaseURL:  server.URL + "/v1",
	}
	if err := nc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	if err := nc.Push(context.Background(), []*bundle.Concept{updatedConcept}); err != nil {
		t.Fatalf("Push failed: %v", err)
	}

	if got := listReqs.Load(); got != 1 {
		t.Errorf("expected 1 GetChildren request, got %d", got)
	}
	if got := updateReqs.Load(); got > 1 || got != 1 {
		t.Errorf("expected exactly 1 Block.Update request, got %d", got)
	}
	if got := appendReqs.Load(); got != 0 {
		t.Errorf("expected 0 Block.AppendChildren requests, got %d", got)
	}
	if got := deleteReqs.Load(); got != 0 {
		t.Errorf("expected 0 Block.Delete requests, got %d", got)
	}
	if got := pageGetReqs.Load(); got != 0 {
		t.Errorf("expected 0 Page.Get requests, got %d", got)
	}
	if len(updatedIDs) != 1 || updatedIDs[0] != "blk-06" {
		t.Errorf("expected only blk-06 to be updated, got %v", updatedIDs)
	}
	if rev := sm.GetRemoteRevision(updatedConcept.ID, "notion"); rev != updatedRev {
		t.Errorf("expected remote revision %q, got %q", updatedRev, rev)
	}
	wantHash, _ := HashConcept(updatedConcept)
	if gotHash := sm.GetContentHash(updatedConcept.ID, "notion"); gotHash != wantHash {
		t.Errorf("expected content hash %q, got %q", wantHash, gotHash)
	}
}

func TestNotionUpdatePageTypeMismatchFallback(t *testing.T) {
	desiredConcept := &bundle.Concept{
		ID:          "metrics/fallback",
		Path:        "metrics/fallback.md",
		Frontmatter: bundle.Frontmatter{Type: "Metric", Title: "Fallback"},
		Body:        "Paragraph body",
	}
	desiredBlocks, err := buildNotionBlocks(desiredConcept)
	if err != nil {
		t.Fatalf("buildNotionBlocks failed: %v", err)
	}

	// Build 8 existing blocks with a mismatched heading_1 block at index 1.
	existingChildren := make([]map[string]any, 0, 8)
	existingChildren = append(existingChildren, map[string]any{
		"object":           "block",
		"id":               "old-0",
		"type":             "code",
		"last_edited_time": "2026-11-14T10:00:00Z",
		"code":             map[string]any{"language": "yaml", "rich_text": []any{}},
	})
	existingChildren = append(existingChildren, map[string]any{
		"object":           "block",
		"id":               "old-1",
		"type":             "heading_1",
		"last_edited_time": "2026-11-14T10:00:00Z",
		"heading_1":        map[string]any{"rich_text": []map[string]any{{"type": "text", "plain_text": "Manual Heading"}}},
	})
	for i := 2; i < 8; i++ {
		existingChildren = append(existingChildren, map[string]any{
			"object":           "block",
			"id":               fmt.Sprintf("old-%d", i),
			"type":             "paragraph",
			"last_edited_time": "2026-11-14T10:00:00Z",
			"paragraph":        map[string]any{"rich_text": []map[string]any{{"type": "text", "plain_text": fmt.Sprintf("old %d", i)}}},
		})
	}

	var (
		appendCompleted atomic.Bool
		deleteBeforeApp atomic.Bool
		updateReqs      atomic.Int32
		appendReqs      atomic.Int32
		deleteReqs      atomic.Int32
		pageGetReqs     atomic.Int32
		inFlightDeletes atomic.Int32
		maxDeletes      atomic.Int32
	)

	const (
		appendRev = "2026-11-14T12:00:00Z"
		deleteRev = "2026-11-14T12:00:05Z"
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-mm/children":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":   "list",
				"results":  existingChildren,
				"has_more": false,
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/blocks/page-mm/children":
			appendReqs.Add(1)
			appendCompleted.Store(true)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"results": []map[string]any{
					{
						"object":           "block",
						"id":               "new-0",
						"type":             "code",
						"last_edited_time": appendRev,
						"code":             map[string]any{"language": "yaml", "rich_text": []any{}},
					},
				},
			})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
			updateReqs.Add(1)
			http.Error(w, "unexpected block update during fallback", http.StatusInternalServerError)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
			if !appendCompleted.Load() {
				deleteBeforeApp.Store(true)
			}
			cur := inFlightDeletes.Add(1)
			for {
				prev := maxDeletes.Load()
				if cur <= prev || maxDeletes.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(25 * time.Millisecond)
			inFlightDeletes.Add(-1)
			deleteReqs.Add(1)
			id := strings.TrimPrefix(r.URL.Path, "/v1/blocks/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object":           "block",
				"id":               id,
				"type":             "paragraph",
				"archived":         true,
				"last_edited_time": deleteRev,
				"paragraph":        map[string]any{"rich_text": []any{}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/pages/page-mm":
			pageGetReqs.Add(1)
			http.Error(w, "unexpected page get", http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	nc := NewNotionConnector(NewStateManager(t.TempDir()))
	nc.client = newRateLimitedClient(server.Client(), 0)
	cfg := &Config{}
	cfg.Connectors.Notion = &NotionConfig{
		Token:    "tok",
		ParentID: "parent-1",
		BaseURL:  server.URL + "/v1",
	}
	if err := nc.Initialize(context.Background(), cfg); err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}

	rev, err := nc.updatePage(context.Background(), "page-mm", desiredBlocks)
	if err != nil {
		t.Fatalf("updatePage failed: %v", err)
	}

	if deleteBeforeApp.Load() {
		t.Errorf("expected all new blocks to be appended before any old block is deleted")
	}
	if got := updateReqs.Load(); got != 0 {
		t.Errorf("expected 0 Block.Update requests on fallback, got %d", got)
	}
	if got := appendReqs.Load(); got != 1 {
		t.Errorf("expected 1 Block.AppendChildren request on fallback, got %d", got)
	}
	if got := deleteReqs.Load(); got != 8 {
		t.Errorf("expected 8 Block.Delete requests on fallback, got %d", got)
	}
	if got := pageGetReqs.Load(); got != 0 {
		t.Errorf("expected 0 Page.Get requests when mutation responses include timestamps, got %d", got)
	}
	if peak := maxDeletes.Load(); peak < 2 || peak > notionMaxConcurrentOps {
		t.Errorf("expected concurrent delete peak between 2 and %d, got %d", notionMaxConcurrentOps, peak)
	}
	if rev != deleteRev {
		t.Errorf("expected latest mutation revision %q, got %q", deleteRev, rev)
	}
}

func TestNotionUpdatePageEdgeCases(t *testing.T) {
	t.Run("surplus_delete_error_warns_without_failing", func(t *testing.T) {
		desiredConcept := &bundle.Concept{
			ID:          "metrics/shrink",
			Path:        "metrics/shrink.md",
			Frontmatter: bundle.Frontmatter{Type: "Metric", Title: "Shrink"},
			Body:        "Short body",
		}
		existingChildren := notionBlocksToChildrenJSON(t, desiredConcept)
		for i := range 4 {
			existingChildren = append(existingChildren, map[string]any{
				"object":           "block",
				"id":               fmt.Sprintf("surplus-%d", i),
				"type":             "paragraph",
				"last_edited_time": "2026-11-14T10:00:00Z",
				"paragraph":        map[string]any{"rich_text": []map[string]any{{"type": "text", "plain_text": "extra"}}},
			})
		}
		desiredBlocks, err := buildNotionBlocks(desiredConcept)
		if err != nil {
			t.Fatalf("buildNotionBlocks failed: %v", err)
		}

		var deleteReqs atomic.Int32
		const deleteRev = "2026-11-14T13:00:00Z"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-shrink/children":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object":   "list",
					"results":  existingChildren,
					"has_more": false,
				})
			case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
				deleteReqs.Add(1)
				id := strings.TrimPrefix(r.URL.Path, "/v1/blocks/")
				if id == "surplus-1" {
					w.WriteHeader(http.StatusInternalServerError)
					_ = json.NewEncoder(w).Encode(map[string]any{"object": "error", "status": 500, "message": "boom"})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object":           "block",
					"id":               id,
					"type":             "paragraph",
					"archived":         true,
					"last_edited_time": deleteRev,
					"paragraph":        map[string]any{"rich_text": []any{}},
				})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		nc := NewNotionConnector(NewStateManager(t.TempDir()))
		nc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Notion = &NotionConfig{Token: "tok", ParentID: "p1", BaseURL: server.URL + "/v1"}
		if err := nc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		rev, err := nc.updatePage(context.Background(), "page-shrink", desiredBlocks)
		if err != nil {
			t.Fatalf("expected updatePage to succeed despite individual delete error, got %v", err)
		}
		if got := deleteReqs.Load(); got != 4 {
			t.Errorf("expected 4 surplus delete attempts, got %d", got)
		}
		if rev != deleteRev {
			t.Errorf("expected revision %q, got %q", deleteRev, rev)
		}
	})

	t.Run("update_error_aborts_and_preserves_content_hash", func(t *testing.T) {
		initialConcept := make20BlockNotionConcept(-1, "")
		existingChildren := notionBlocksToChildrenJSON(t, initialConcept)
		// Modify multiple paragraphs by changing all text.
		var sb strings.Builder
		for i := range 19 {
			prefix := fmt.Sprintf("changed-%02d-", i)
			sb.WriteString(prefix + strings.Repeat("z", notionMaxRichText-len(prefix)))
		}
		updatedConcept := &bundle.Concept{
			ID:          initialConcept.ID,
			Path:        initialConcept.Path,
			Frontmatter: initialConcept.Frontmatter,
			Body:        sb.String(),
		}

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-err/children":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object":   "list",
					"results":  existingChildren,
					"has_more": false,
				})
			case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/blocks/"):
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{"object": "error", "status": 500, "message": "update failed"})
			default:
				http.NotFound(w, r)
			}
		}))
		defer server.Close()

		sm := NewStateManager(t.TempDir())
		sm.SetExternalID(updatedConcept.ID, "notion", "page-err")
		sm.SetContentHash(updatedConcept.ID, "notion", "old-hash")
		nc := NewNotionConnector(sm)
		nc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Notion = &NotionConfig{Token: "tok", ParentID: "p1", BaseURL: server.URL + "/v1"}
		if err := nc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		if err := nc.Push(context.Background(), []*bundle.Concept{updatedConcept}); err != nil {
			t.Fatalf("Push returned unexpected error: %v", err)
		}
		if got := sm.GetContentHash(updatedConcept.ID, "notion"); got != "old-hash" {
			t.Errorf("expected content hash to remain 'old-hash' on Block.Update failure, got %q", got)
		}
	})

	t.Run("noop_update_falls_back_to_page_get", func(t *testing.T) {
		concept := &bundle.Concept{
			ID:          "metrics/noop",
			Path:        "metrics/noop.md",
			Frontmatter: bundle.Frontmatter{Type: "Metric", Title: "Noop"},
			Body:        "Unchanged body",
		}
		existingChildren := notionBlocksToChildrenJSON(t, concept)
		desiredBlocks, err := buildNotionBlocks(concept)
		if err != nil {
			t.Fatalf("buildNotionBlocks failed: %v", err)
		}

		var pageGetReqs atomic.Int32
		const pageRev = "2026-11-14T14:00:00Z"
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-noop/children":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object":   "list",
					"results":  existingChildren,
					"has_more": false,
				})
			case r.Method == http.MethodGet && r.URL.Path == "/v1/pages/page-noop":
				pageGetReqs.Add(1)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"object":           "page",
					"id":               "page-noop",
					"last_edited_time": pageRev,
				})
			default:
				http.Error(w, "unexpected request: "+r.Method+" "+r.URL.Path, http.StatusInternalServerError)
			}
		}))
		defer server.Close()

		nc := NewNotionConnector(NewStateManager(t.TempDir()))
		nc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Notion = &NotionConfig{Token: "tok", ParentID: "p1", BaseURL: server.URL + "/v1"}
		if err := nc.Initialize(context.Background(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		rev, err := nc.updatePage(context.Background(), "page-noop", desiredBlocks)
		if err != nil {
			t.Fatalf("updatePage failed: %v", err)
		}
		if got := pageGetReqs.Load(); got != 1 {
			t.Errorf("expected 1 Page.Get fallback request when no mutations occurred, got %d", got)
		}
		if rev != pageRev {
			t.Errorf("expected revision %q from Page.Get fallback, got %q", pageRev, rev)
		}
	})
}

func newTestGoogleDriveConnector(t *testing.T, sm *StateManager, server *httptest.Server, folderID string) *GoogleDriveConnector {
	t.Helper()
	srv, err := drive.NewService(t.Context(), option.WithHTTPClient(server.Client()), option.WithEndpoint(server.URL))
	if err != nil {
		t.Fatalf("drive.NewService failed: %v", err)
	}
	return &GoogleDriveConnector{
		state:  sm,
		config: &GoogleDriveConfig{FolderID: folderID},
		srv:    srv,
	}
}

func TestAtlassianPullPSTProfileTimezoneSimulation(t *testing.T) {
	pst := time.FixedZone("America/Los_Angeles", -8*3600)
	// Server time: 18:05:00 UTC (10:05:00 PST). LastSync: 18:00:00 UTC (10:00:00 PST).
	// Item edited at 18:03:00 UTC (10:03:00 PST).
	// An unzoned UTC literal "2026-11-14 17:58" evaluated in PST would mean 2026-11-15T01:58:00Z,
	// dropping the 18:03:00Z edit. Relative durations evaluate against server UTC time and return it.
	serverNow := time.Date(2026, 11, 14, 18, 5, 0, 0, time.UTC)
	lastSync := time.Date(2026, 11, 14, 18, 0, 0, 0, time.UTC)
	editedAt := time.Date(2026, 11, 14, 18, 3, 0, 0, time.UTC)

	reJiraRel := regexp.MustCompile(`updated >= "-(\d+)m"`)
	reJiraAbs := regexp.MustCompile(`updated >= "(\d{4}-\d{2}-\d{2} \d{2}:\d{2})"`)
	reConfRel := regexp.MustCompile(`lastModified >= now\("-(\d+)m"\)`)
	reConfAbs := regexp.MustCompile(`lastModified >= "(\d{4}-\d{2}-\d{2} \d{2}:\d{2})"`)

	t.Run("JiraPullUnderPSTProfile", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		sm.UpdateConnectorLastSync("jira", lastSync)
		sm.SetExternalID("concepts/pst-jira", "jira", "ENG-99")
		sm.SetRemoteRevision("concepts/pst-jira", "jira", "2026-11-14T17:00:00Z")

		adf := testJiraADF(t, "PST Jira", "Edited in PST")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var reqBody struct {
				JQL string `json:"jql"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)

			var serverCutoff time.Time
			if m := reJiraRel.FindStringSubmatch(reqBody.JQL); m != nil {
				mins, _ := strconv.Atoi(m[1])
				serverCutoff = serverNow.Add(-time.Duration(mins) * time.Minute)
			} else if m := reJiraAbs.FindStringSubmatch(reqBody.JQL); m != nil {
				parsed, _ := time.ParseInLocation("2006-01-02 15:04", m[1], pst)
				serverCutoff = parsed.UTC()
			}

			var issues []map[string]any
			if serverCutoff.IsZero() || !editedAt.Before(serverCutoff) {
				issues = append(issues, map[string]any{
					"key": "ENG-99",
					"fields": map[string]any{
						"summary":     "PST Jira",
						"updated":     editedAt.Format("2006-01-02T15:04:05.000+0000"),
						"description": adf,
					},
				})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": issues})
		}))
		defer server.Close()

		jc := NewJiraConnector(sm)
		jc.now = func() time.Time { return serverNow }
		jc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Jira = &JiraConfig{BaseURL: server.URL + "/rest/api/3", Token: "tok", ProjectKey: "ENG"}
		if err := jc.Initialize(t.Context(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		pulled, err := jc.Pull(t.Context())
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 1 || pulled[0].ID != "concepts/pst-jira" {
			t.Fatalf("expected concepts/pst-jira under PST profile, got %+v", pulled)
		}
	})

	t.Run("ConfluencePullUnderPSTProfile", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		sm.UpdateConnectorLastSync("confluence", lastSync)
		sm.SetExternalID("concepts/pst-conf", "confluence", "page-99")
		sm.SetRemoteRevision("concepts/pst-conf", "confluence", "1")

		html := testConfluenceStorageHTML(t, "PST Conf", "Edited in PST")
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cql := r.URL.Query().Get("cql")

			var serverCutoff time.Time
			if m := reConfRel.FindStringSubmatch(cql); m != nil {
				mins, _ := strconv.Atoi(m[1])
				serverCutoff = serverNow.Add(-time.Duration(mins) * time.Minute)
			} else if m := reConfAbs.FindStringSubmatch(cql); m != nil {
				parsed, _ := time.ParseInLocation("2006-01-02 15:04", m[1], pst)
				serverCutoff = parsed.UTC()
			}

			var results []map[string]any
			if serverCutoff.IsZero() || !editedAt.Before(serverCutoff) {
				results = append(results, map[string]any{
					"id":      "page-99",
					"type":    "page",
					"version": map[string]any{"number": 2},
					"body":    map[string]any{"storage": map[string]any{"value": html}},
				})
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"results": results})
		}))
		defer server.Close()

		cc := NewConfluenceConnector(sm)
		cc.now = func() time.Time { return serverNow }
		cc.client = newRateLimitedClient(server.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Confluence = &ConfluenceConfig{BaseURL: server.URL + "/wiki/rest/api", Token: "tok", SpaceKey: "ENG"}
		if err := cc.Initialize(t.Context(), cfg); err != nil {
			t.Fatalf("Initialize failed: %v", err)
		}

		pulled, err := cc.Pull(t.Context())
		if err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		if len(pulled) != 1 || pulled[0].ID != "concepts/pst-conf" {
			t.Fatalf("expected concepts/pst-conf under PST profile, got %+v", pulled)
		}
	})
}

func TestNewConnectorBackfillAfterNotionSync(t *testing.T) {
	dir := t.TempDir()
	sm := NewStateManager(dir)

	// Step 1: Complete a Notion sync first so global LastSync and ConnectorLastSync["notion"] are populated.
	notionSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"object":   "list",
			"results":  []any{},
			"has_more": false,
		})
	}))
	defer notionSrv.Close()

	nc := NewNotionConnector(sm)
	nc.client = newRateLimitedClient(notionSrv.Client(), 0)
	ncCfg := &Config{}
	ncCfg.Connectors.Notion = &NotionConfig{BaseURL: notionSrv.URL + "/v1", Token: "tok", ParentID: "parent-1"}
	if err := nc.Initialize(t.Context(), ncCfg); err != nil {
		t.Fatalf("Notion Initialize failed: %v", err)
	}

	eng1 := &Engine{
		bundlePath: dir,
		config:     ncCfg,
		state:      sm,
		connectors: []Connector{nc},
	}
	if err := eng1.syncOnce(t.Context()); err != nil {
		t.Fatalf("first syncOnce (Notion) failed: %v", err)
	}
	if sm.GetConnectorLastSync("notion").IsZero() || sm.GetLastSync().IsZero() {
		t.Fatalf("expected Notion watermark and global LastSync to be set after first sync")
	}

	// Step 2: Enable Confluence and Google Drive on the same synced bundle.
	var gotConfCQL string
	confHTML := testConfluenceStorageHTML(t, "Legacy Conf Page", "Pre-existing Confluence body")
	confSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotConfCQL = r.URL.Query().Get("cql")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"results": []map[string]any{
				{
					"id":      "conf-old-1",
					"type":    "page",
					"version": map[string]any{"number": 1},
					"metadata": map[string]any{
						"properties": map[string]any{
							"okf_concept_id": map[string]any{"value": "concepts/preexisting-conf"},
						},
					},
					"body": map[string]any{"storage": map[string]any{"value": confHTML}},
				},
			},
		})
	}))
	defer confSrv.Close()

	var gotGDriveQuery string
	gdriveConcept := &bundle.Concept{
		ID:          "concepts/preexisting-gdrive",
		Frontmatter: bundle.Frontmatter{Type: "Metric", Title: "Legacy Drive Doc"},
		Body:        "Pre-existing Drive body",
	}
	gdriveEnvelope, err := SerializeConceptEnvelope(gdriveConcept)
	if err != nil {
		t.Fatalf("SerializeConceptEnvelope failed: %v", err)
	}
	gdriveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/files":
			gotGDriveQuery = r.URL.Query().Get("q")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{
					{
						"id":           "gd-old-1",
						"name":         "Legacy Drive Doc",
						"modifiedTime": "2025-01-10T00:00:00Z",
						"appProperties": map[string]string{
							"okf_concept_id": "concepts/preexisting-gdrive",
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/files/gd-old-1/export":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte(gdriveEnvelope))
		default:
			http.NotFound(w, r)
		}
	}))
	defer gdriveSrv.Close()

	cc := NewConfluenceConnector(sm)
	cc.client = newRateLimitedClient(confSrv.Client(), 0)
	multiCfg := &Config{}
	multiCfg.Connectors.Notion = ncCfg.Connectors.Notion
	multiCfg.Connectors.Confluence = &ConfluenceConfig{BaseURL: confSrv.URL + "/wiki/rest/api", Token: "tok", SpaceKey: "ENG"}
	if err := cc.Initialize(t.Context(), multiCfg); err != nil {
		t.Fatalf("Confluence Initialize failed: %v", err)
	}
	gd := newTestGoogleDriveConnector(t, sm, gdriveSrv, "folder-123")

	eng2 := &Engine{
		bundlePath: dir,
		config:     multiCfg,
		state:      sm,
		connectors: []Connector{nc, cc, gd},
	}
	if err := eng2.syncOnce(t.Context()); err != nil {
		t.Fatalf("second syncOnce failed: %v", err)
	}

	if strings.Contains(gotConfCQL, "lastModified") {
		t.Errorf("expected newly enabled Confluence to omit lastModified filter, got %q", gotConfCQL)
	}
	if strings.Contains(gotGDriveQuery, "modifiedTime") {
		t.Errorf("expected newly enabled Google Drive to omit modifiedTime filter, got %q", gotGDriveQuery)
	}
	if _, err := os.Stat(filepath.Join(dir, "concepts", "preexisting-conf.md")); err != nil {
		t.Errorf("expected pre-existing Confluence concept to be written locally: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "concepts", "preexisting-gdrive.md")); err != nil {
		t.Errorf("expected pre-existing Google Drive concept to be written locally: %v", err)
	}
	if sm.GetConnectorLastSync("confluence").IsZero() {
		t.Errorf("expected Confluence watermark to be set after successful backfill")
	}
	if sm.GetConnectorLastSync("google_drive").IsZero() {
		t.Errorf("expected Google Drive watermark to be set after successful backfill")
	}
}

func TestHTTP503RecoveryPreservesWatermark(t *testing.T) {
	dir := t.TempDir()
	sm := NewStateManager(dir)
	initialTS := time.Now().UTC().Add(-10 * time.Minute)
	sm.UpdateConnectorLastSync("notion", initialTS)
	sm.UpdateConnectorLastSync("healthy", initialTS)

	var failBlocks atomic.Bool
	failBlocks.Store(true)
	editedTS := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)

	notionSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/search":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"object": "list",
				"results": []map[string]any{
					{
						"object":           "page",
						"id":               "page-503",
						"last_edited_time": editedTS,
						"parent":           map[string]any{"type": "page_id", "page_id": "parent-1"},
						"properties": map[string]any{
							"okf_concept_id": map[string]any{
								"type":      "rich_text",
								"rich_text": []map[string]any{{"plain_text": "concepts/recovered"}},
							},
						},
					},
				},
				"has_more": false,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/blocks/page-503/children":
			if failBlocks.Load() {
				w.Header().Set("Retry-After", "0")
				http.Error(w, "service unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"object":"list","results":[{"object":"block","id":"b1","type":"code","code":{"rich_text":[{"plain_text":"type: Metric\ntitle: Recovered\n"}]}},{"object":"block","id":"b2","type":"paragraph","paragraph":{"rich_text":[{"plain_text":"Recovered body"}]}}],"has_more":false}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer notionSrv.Close()

	nc := NewNotionConnector(sm)
	nc.client = newRateLimitedClient(notionSrv.Client(), 0)
	cfg := &Config{}
	cfg.Connectors.Notion = &NotionConfig{BaseURL: notionSrv.URL + "/v1", Token: "tok", ParentID: "parent-1"}
	if err := nc.Initialize(t.Context(), cfg); err != nil {
		t.Fatalf("Notion Initialize failed: %v", err)
	}

	healthy := &mockConnector{name: "healthy"}
	eng := &Engine{
		bundlePath: dir,
		config:     cfg,
		state:      sm,
		connectors: []Connector{nc, healthy},
	}

	// Cycle 1: Notion block fetch returns 503; Notion watermark must stay at initialTS while healthy advances.
	if err := eng.syncOnce(t.Context()); err != nil {
		t.Fatalf("cycle 1 syncOnce failed: %v", err)
	}
	if got := sm.GetConnectorLastSync("notion"); !got.Equal(initialTS) {
		t.Errorf("Notion watermark advanced after 503: got %v, want %v", got, initialTS)
	}
	if got := sm.GetConnectorLastSync("healthy"); !got.After(initialTS) {
		t.Errorf("healthy connector watermark did not advance: got %v, initial %v", got, initialTS)
	}
	if _, err := os.Stat(filepath.Join(dir, "concepts", "recovered.md")); !os.IsNotExist(err) {
		t.Errorf("expected recovered.md not to exist after failed cycle 1")
	}

	// Cycle 2: Notion recovers; missed edit is pulled and Notion watermark advances.
	failBlocks.Store(false)
	if err := eng.syncOnce(t.Context()); err != nil {
		t.Fatalf("cycle 2 syncOnce failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "concepts", "recovered.md")); err != nil {
		t.Errorf("expected recovered.md to be written after recovery cycle: %v", err)
	}
	if got := sm.GetConnectorLastSync("notion"); !got.After(initialTS) {
		t.Errorf("expected Notion watermark to advance after recovery, got %v", got)
	}
}

func TestGoogleDrivePullSkewBufferAndDownloadError(t *testing.T) {
	t.Run("AppliesSkewBufferAndUTCRFC3339", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		// 10:00:00 PST (-08:00) == 18:00:00 UTC -> minus 2m == 17:58:00 UTC
		fixedNow := time.Date(2026, 11, 14, 18, 5, 0, 0, time.UTC)
		sm.UpdateConnectorLastSync("google_drive", time.Date(2026, 11, 14, 10, 0, 0, 0, time.FixedZone("PST", -8*3600)))

		var gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query().Get("q")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
		}))
		defer srv.Close()

		gd := newTestGoogleDriveConnector(t, sm, srv, "folder-xyz")
		gd.now = func() time.Time { return fixedNow }
		if _, err := gd.Pull(t.Context()); err != nil {
			t.Fatalf("Pull failed: %v", err)
		}
		wantQuery := "'folder-xyz' in parents and modifiedTime > '2026-11-14T17:58:00Z' and trashed = false"
		if gotQuery != wantQuery {
			t.Errorf("Google Drive query mismatch:\n got: %q\nwant: %q", gotQuery, wantQuery)
		}
	})

	t.Run("ReturnsErrorOnExportFailure", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == http.MethodGet && r.URL.Path == "/files":
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"files": []map[string]any{
						{"id": "file-503", "name": "Broken", "modifiedTime": "2026-11-14T18:03:00Z"},
					},
				})
			case r.Method == http.MethodGet && r.URL.Path == "/files/file-503/export":
				http.Error(w, "service unavailable", http.StatusServiceUnavailable)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		gd := newTestGoogleDriveConnector(t, sm, srv, "folder-xyz")
		if _, err := gd.Pull(t.Context()); err == nil {
			t.Fatalf("expected GoogleDriveConnector.Pull to return an error on export failure")
		}
	})
}

func TestFutureClockSkewOmitsIncrementalFilter(t *testing.T) {
	fixedNow := time.Date(2026, 11, 14, 10, 0, 0, 0, time.UTC)
	futureLastSync := fixedNow.Add(30 * time.Minute)

	t.Run("Jira", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		sm.UpdateConnectorLastSync("jira", futureLastSync)
		var gotJQL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var reqBody struct {
				JQL string `json:"jql"`
			}
			_ = json.NewDecoder(r.Body).Decode(&reqBody)
			gotJQL = reqBody.JQL
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"issues": []any{}})
		}))
		defer srv.Close()

		jc := NewJiraConnector(sm)
		jc.now = func() time.Time { return fixedNow }
		jc.client = newRateLimitedClient(srv.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Jira = &JiraConfig{BaseURL: srv.URL + "/rest/api/3", Token: "tok", ProjectKey: "ENG"}
		if err := jc.Initialize(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := jc.Pull(t.Context()); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(gotJQL, "updated >=") {
			t.Errorf("expected future clock skew to omit updated filter, got %q", gotJQL)
		}
	})

	t.Run("Confluence", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		sm.UpdateConnectorLastSync("confluence", futureLastSync)
		var gotCQL string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotCQL = r.URL.Query().Get("cql")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{}})
		}))
		defer srv.Close()

		cc := NewConfluenceConnector(sm)
		cc.now = func() time.Time { return fixedNow }
		cc.client = newRateLimitedClient(srv.Client(), 0)
		cfg := &Config{}
		cfg.Connectors.Confluence = &ConfluenceConfig{BaseURL: srv.URL + "/wiki/rest/api", Token: "tok", SpaceKey: "ENG"}
		if err := cc.Initialize(t.Context(), cfg); err != nil {
			t.Fatal(err)
		}
		if _, err := cc.Pull(t.Context()); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(gotCQL, "lastModified") {
			t.Errorf("expected future clock skew to omit lastModified filter, got %q", gotCQL)
		}
	})

	t.Run("GoogleDrive", func(t *testing.T) {
		sm := NewStateManager(t.TempDir())
		sm.UpdateConnectorLastSync("google_drive", futureLastSync)
		var gotQuery string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotQuery = r.URL.Query().Get("q")
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
		}))
		defer srv.Close()

		gd := newTestGoogleDriveConnector(t, sm, srv, "folder-skew")
		gd.now = func() time.Time { return fixedNow }
		if _, err := gd.Pull(t.Context()); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(gotQuery, "modifiedTime") {
			t.Errorf("expected future clock skew to omit modifiedTime filter, got %q", gotQuery)
		}
	})
}
