package sync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/config"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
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
