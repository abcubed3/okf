package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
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
				var body map[string]interface{}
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
	for i := 0; i < 249; i++ {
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

		results := make([]map[string]interface{}, 0, pageSize)
		start := batch * pageSize
		for i := start; i < start+pageSize; i++ {
			pageID := fmt.Sprintf("page-%d", i)
			ver := 1
			storage := unchangedHTML
			props := map[string]interface{}{}

			switch {
			case i < 248:
				// Unchanged tracked page
				props["okf_concept_id"] = map[string]interface{}{
					"value": map[string]interface{}{"concept_id": fmt.Sprintf("concepts/tracked-%d", i)},
				}
			case i == 248:
				// Modified tracked page
				ver = 2
				storage = modifiedHTML
				props["okf_concept_id"] = map[string]interface{}{
					"value": map[string]interface{}{"concept_id": "concepts/tracked-248"},
				}
			case i == 499:
				// Newly adopted untracked page with inline okf_concept_id
				storage = adoptedHTML
				props["okf_concept_id"] = map[string]interface{}{
					"value": map[string]interface{}{"concept_id": "concepts/adopted-499"},
				}
			default:
				// Unrelated page with empty metadata.properties
			}

			results = append(results, map[string]interface{}{
				"id":      pageID,
				"type":    "page",
				"title":   fmt.Sprintf("Page %d", i),
				"version": map[string]interface{}{"number": ver},
				"body": map[string]interface{}{
					"storage": map[string]interface{}{
						"value":          storage,
						"representation": "storage",
					},
				},
				"metadata": map[string]interface{}{
					"properties": props,
				},
			})
		}

		links := map[string]interface{}{}
		if batch+1 < numBatches {
			links["next"] = fmt.Sprintf("/rest/api/content/search?cursor=batch-%d&limit=%d", batch+1, pageSize)
		}
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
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
	for i := 0; i < 249; i++ {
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

		issues := make([]map[string]interface{}, 0, pageSize)
		start := batch * pageSize
		for i := start; i < start+pageSize; i++ {
			issueKey := fmt.Sprintf("ENG-%d", i+1)
			updated := unchangedUpdatedWire
			desc := unchangedADF
			props := map[string]interface{}{}

			switch {
			case i < 248:
				props["okf_concept_id"] = map[string]interface{}{"concept_id": fmt.Sprintf("concepts/tracked-%d", i)}
			case i == 248:
				updated = modifiedUpdatedWire
				desc = modifiedADF
				props["okf_concept_id"] = map[string]interface{}{"concept_id": "concepts/tracked-248"}
			case i == 499:
				desc = adoptedADF
				props["okf_concept_id"] = map[string]interface{}{"concept_id": "concepts/adopted-499"}
			default:
				// Unrelated issue with empty properties
			}

			issues = append(issues, map[string]interface{}{
				"key": issueKey,
				"fields": map[string]interface{}{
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
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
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
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"results": []map[string]interface{}{
					{
						"id":      "page-tracked",
						"type":    "page",
						"version": map[string]interface{}{"number": 1},
						"body":    map[string]interface{}{"storage": map[string]interface{}{"value": adoptedHTML}},
					},
					{
						"id":      "page-fallback",
						"type":    "page",
						"version": map[string]interface{}{"number": 3},
						"body":    map[string]interface{}{"storage": map[string]interface{}{"value": adoptedHTML}},
					},
				},
			})
		case r.URL.Path == "/wiki/rest/api/content/page-fallback/property/okf_concept_id":
			propReqs.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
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
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"issues": []map[string]interface{}{
					{
						"key": "ENG-1",
						"fields": map[string]interface{}{
							"summary":     "Tracked",
							"updated":     revWire,
							"description": adoptedADF,
						},
					},
					{
						"key": "ENG-2",
						"fields": map[string]interface{}{
							"summary":     "Fallback",
							"updated":     revWire,
							"description": adoptedADF,
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/issue/ENG-2/properties/okf_concept_id":
			propReqs.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"key":   "okf_concept_id",
				"value": map[string]interface{}{"concept_id": "concepts/jira-fallback"},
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
		for i := 0; i < totalItems; i++ {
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
			results := make([]map[string]interface{}, 0, pageSize)
			for i := batch * pageSize; i < (batch+1)*pageSize; i++ {
				results = append(results, map[string]interface{}{
					"id":      fmt.Sprintf("p-%d", i),
					"type":    "page",
					"version": map[string]interface{}{"number": 1},
					"metadata": map[string]interface{}{
						"properties": map[string]interface{}{
							"okf_concept_id": map[string]interface{}{"value": fmt.Sprintf("concepts/c-%d", i)},
						},
					},
				})
			}
			links := map[string]interface{}{}
			if batch+1 < numBatches {
				links["next"] = fmt.Sprintf("/rest/api/content/search?cursor=b-%d&limit=%d", batch+1, pageSize)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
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
		for i := 0; i < totalItems; i++ {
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
			issues := make([]map[string]interface{}, 0, pageSize)
			for i := batch * pageSize; i < (batch+1)*pageSize; i++ {
				issues = append(issues, map[string]interface{}{
					"key": fmt.Sprintf("ENG-%d", i+1),
					"fields": map[string]interface{}{
						"summary": fmt.Sprintf("Issue %d", i+1),
						"updated": revWire,
					},
					"properties": map[string]interface{}{
						"okf_concept_id": map[string]interface{}{"concept_id": fmt.Sprintf("concepts/j-%d", i)},
					},
				})
			}
			nextToken := ""
			if batch+1 < numBatches {
				nextToken = fmt.Sprintf("t-%d", batch+1)
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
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
}
