package validator

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/yuin/goldmark/text"
)

func TestValidateBundle(t *testing.T) {
	b := bundle.NewBundle("/fake/path")

	// 1. A perfectly valid concept
	b.Concepts["valid"] = &bundle.Concept{
		ID:   "valid",
		Path: "valid.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Metric",
			Title: "Active Users",
			Desc:  "Number of unique active users.",
		},
		Body: "Looks good.",
	}

	// 2. Concept with missing type
	b.Concepts["missing-type"] = &bundle.Concept{
		ID:   "missing-type",
		Path: "missing-type.md",
		Frontmatter: bundle.Frontmatter{
			Title: "No Type Table",
			Desc:  "This has no type.",
		},
		Body: "Body text.",
	}

	// 3. Concept with missing recommended fields (warnings)
	b.Concepts["missing-desc"] = &bundle.Concept{
		ID:   "missing-desc",
		Path: "missing-desc.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "BigQuery Table",
			Title: "Titled Table",
		},
		Body: "Body text.",
	}

	// 4. Concept with broken and valid links
	b.Concepts["links-test"] = &bundle.Concept{
		ID:   "links-test",
		Path: "links-test.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Playbook",
			Title: "Test Links",
			Desc:  "Checking link verification.",
		},
		Body: `This is a link to [Valid Concept](valid.md) and a [Broken Link](non-existent.md).
Check out this [External Link](https://google.com) which should be ignored.`,
	}

	// 5. Concept with absolute links (valid and broken)
	b.Concepts["abs-links-test"] = &bundle.Concept{
		ID:   "abs-links-test",
		Path: "sub/folder/abs-links-test.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Playbook",
			Title: "Test Absolute Links",
			Desc:  "Checking absolute link verification.",
		},
		Body: `A [Valid Absolute](/valid.md) and a [Broken Absolute](/non-existent-abs.md).`,
	}

	// 6. Concept with citations (valid and broken)
	b.Concepts["citations-test"] = &bundle.Concept{
		ID:   "citations-test",
		Path: "citations-test.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Playbook",
			Title: "Test Citations",
			Desc:  "Checking citation validation.",
		},
		Citations: []bundle.Citation{
			{Number: 1, Title: "Valid Link", URI: "valid.md"},
			{Number: 2, Title: "Broken Link", URI: "non-existent-cite.md"},
			{Number: 3, Title: "External Link", URI: "https://example.com"},
		},
		Body: "Testing citations.",
	}

	issues := ValidateBundle(b, Options{})

	// We expect:
	// 1. Error on "missing-type" (missing type field)
	// 2. Warning on "missing-desc" (missing description field)
	// 3. Warning on "links-test" (broken link to non-existent.md)
	// 4. Warning on "abs-links-test" (broken absolute link)
	// 5. Warning on "citations-test" (broken citation link)
	expectedErrors := map[string]string{
		"missing-type": "missing or empty 'type' field in frontmatter",
	}
	expectedWarnings := map[string]string{
		"missing-desc":   "missing recommended 'description' field",
		"links-test":     "broken link: target concept 'non-existent' (resolved from 'non-existent.md') does not exist",
		"abs-links-test": "broken link: target concept 'non-existent-abs' (resolved from '/non-existent-abs.md') does not exist",
		"citations-test": "broken citation link: target concept 'non-existent-cite' (resolved from 'non-existent-cite.md') does not exist",
	}

	for _, issue := range issues {
		switch issue.Severity {
		case SeverityError:
			expectedMsg, exists := expectedErrors[issue.ConceptID]
			if !exists {
				t.Errorf("unexpected error on concept %q: %s", issue.ConceptID, issue.Message)
			} else if issue.Message != expectedMsg {
				t.Errorf("expected error message %q, got %q", expectedMsg, issue.Message)
			}
			delete(expectedErrors, issue.ConceptID)
		case SeverityWarning:
			expectedMsg, exists := expectedWarnings[issue.ConceptID]
			if !exists {
				t.Errorf("unexpected warning on concept %q: %s", issue.ConceptID, issue.Message)
			} else if issue.Message != expectedMsg {
				t.Errorf("expected warning message %q, got %q", expectedMsg, issue.Message)
			}
			delete(expectedWarnings, issue.ConceptID)
		}
	}

	for id := range expectedErrors {
		t.Errorf("missing expected error on concept %q", id)
	}
	for id := range expectedWarnings {
		t.Errorf("missing expected warning on concept %q", id)
	}
}

func TestValidateBundle_SubdirectoryIndexLinks(t *testing.T) {
	root := t.TempDir()
	writeFile := func(relPath, content string) {
		t.Helper()
		fullPath := filepath.Join(root, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir %q: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write %q: %v", relPath, err)
		}
	}

	writeFile("index.md", "---\nokf_version: \"0.2\"\n---\n# Bundle Index\n- [APIs](apis/index.md)\n- [Playbooks](playbooks/database_cleanup.md)\n")
	writeFile("log.md", "# Change Log\n")
	writeFile("apis/index.md", "# APIs\n- [Create User](create_user.md)\n")
	writeFile("apis/create_user.md", "---\ntype: API\ntitle: Create User\ndescription: Creates a user.\n---\n# Create User\n")
	writeFile("playbooks/database_cleanup.md", `---
type: Playbook
title: Database Cleanup Playbook
description: Cleans up database records.
---

# Database Cleanup Playbook

Refers to [apis](/apis/index.md), [apis relative](../apis/index.md), [apis dir](/apis/), [root index](/index.md), and [changelog](/log.md).
Also refers to [missing index](/missing/index.md).
`)

	b, err := parser.ParseBundle(context.Background(), root)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}

	issues := ValidateBundle(b, Options{})
	if len(issues) != 1 {
		t.Fatalf("expected 1 warning (for /missing/index.md), got %d: %+v", len(issues), issues)
	}
	if issues[0].ConceptID != "playbooks/database_cleanup" || !strings.Contains(issues[0].Message, "/missing/index.md") {
		t.Errorf("unexpected issue: %+v", issues[0])
	}
}

func TestValidateBundle_IndexFileOutboundLinks(t *testing.T) {
	root := t.TempDir()
	writeFile := func(relPath, content string) {
		t.Helper()
		fullPath := filepath.Join(root, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir %q: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write %q: %v", relPath, err)
		}
	}

	writeFile("apis/index.md", "# APIs\n- [Create User](create_user.md)\n- [Deleted API](deleted_api.md)\n")
	writeFile("apis/create_user.md", "---\ntype: API\ntitle: Create User\ndescription: Creates a user.\n---\n# Create User\n")

	b, err := parser.ParseBundle(context.Background(), root)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}

	issues := ValidateBundle(b, Options{})
	if len(issues) != 1 {
		t.Fatalf("expected 1 broken link warning from apis/index.md, got %d: %+v", len(issues), issues)
	}
	if filepath.ToSlash(issues[0].Path) != "apis/index.md" || !strings.Contains(issues[0].Message, "deleted_api.md") {
		t.Errorf("unexpected issue: %+v", issues[0])
	}
}

func TestExtractLinksFromAST_LightweightParsing(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "body without brackets skips parsing",
			body: "# Overview\n\nContact data-team@example.com or visit https://example.com/docs.\n\n| Col A | Col B |\n| --- | --- |\n| val1 | val2 |\n",
			want: nil,
		},
		{
			name: "gfm pipe table links extracted under plain commonmark",
			body: "| Related | Link |\n| --- | --- |\n| Computation | [Comp](../computations/rev.md) |\n| Metric | [MRR](mrr.md) |\n",
			want: []string{"../computations/rev.md", "mrr.md"},
		},
		{
			name: "task list and strikethrough links extracted",
			body: "- [x] Updated [Users](tables/users.md)\n- ~~Old [Legacy](tables/legacy.md)~~\n",
			want: []string{"tables/users.md", "tables/legacy.md"},
		},
		{
			name: "footnote definitions not treated as link references",
			body: "Defined by policy.[^rev-policy]\n\nSee [Metric](metrics/rev.md).\n\n[^rev-policy]: Policy\n",
			want: []string{"metrics/rev.md"},
		},
		{
			name: "links inside code fences and inline code ignored",
			body: "Inline `[ignored](inline.md)` and real [Valid](valid.md).\n\n```markdown\n[Fenced](fenced.md)\n```\n\n~~~md\n[Tilde](tilde.md)\n~~~\n",
			want: []string{"valid.md"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := extractLinksFromAST(tc.body)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("extractLinksFromAST() = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestValidateLogFile_SinglePassHeadingsAndLinks(t *testing.T) {
	b := bundle.NewBundle("/fake/path")
	b.Concepts["valid"] = &bundle.Concept{
		ID:   "valid",
		Path: "valid.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Metric",
			Title: "Valid",
			Desc:  "Valid concept.",
		},
		Body: "Valid concept body.",
	}

	lg := &bundle.Concept{
		ID:   "log",
		Path: "log.md",
		Body: strings.Join([]string{
			"# Change Log",
			"",
			"## 2026-11-20",
			"",
			"- Updated [Valid](valid.md) and [Broken Body](missing-body.md).[^log-src]",
			"",
			"```markdown",
			"[Ignored Code Link](ignored.md)",
			"```",
			"",
			"## 2026-11-19 [Release](missing-heading.md)",
			"",
			"- Link inside heading should still be validated.",
			"",
			"## 2026-11-25",
			"",
			"- Out-of-order heading.",
			"",
			"[^log-src]: Changelog Source",
		}, "\n"),
	}
	b.LogFiles["log.md"] = lg

	issues := ValidateBundle(b, Options{})

	expectedSubstrings := []string{
		"log.md date heading '## 2026-11-19 [Release](missing-heading.md)' should use ISO 8601 YYYY-MM-DD format",
		"log.md date heading '## 2026-11-25' should be in reverse chronological order (appears after '## 2026-11-20')",
		"broken link: target concept 'missing-body' (resolved from 'missing-body.md') does not exist",
		"broken link: target concept 'missing-heading' (resolved from 'missing-heading.md') does not exist",
	}

	if len(issues) != len(expectedSubstrings) {
		t.Fatalf("expected %d issues, got %d: %+v", len(expectedSubstrings), len(issues), issues)
	}
	for _, want := range expectedSubstrings {
		found := false
		for _, iss := range issues {
			if iss.Path == "log.md" && iss.Severity == SeverityWarning && iss.Message == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing expected warning %q in %+v", want, issues)
		}
	}
}

func TestExtractLinksFromAST_ZeroAllocsFastPath(t *testing.T) {
	body := "# Monthly Active Users\n\nContact analytics@example.com or visit https://example.com/metrics.\n\n| Segment | Definition |\n| --- | --- |\n| Core | Active within 30 days |\n"
	allocs := testing.AllocsPerRun(100, func() {
		if targets := extractLinksFromAST(body); targets != nil {
			t.Fatalf("expected nil targets for link-free body, got %v", targets)
		}
	})
	if allocs != 0 {
		t.Errorf("expected 0 allocations for link-free body fast path, got %.2f allocs/run", allocs)
	}
}

func TestValidateLogFile_SinglePassAllocRegression(t *testing.T) {
	b := bundle.NewBundle("/fake/path")
	var logLines []string
	logLines = append(logLines, "# Change Log", "")
	for i := 20; i >= 1; i-- {
		id := fmt.Sprintf("concept-%d", i)
		b.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: fmt.Sprintf("%s.md", id),
			Frontmatter: bundle.Frontmatter{
				Type:  "Metric",
				Title: id,
				Desc:  id,
			},
			Body: "Plain body without links.",
		}
		logLines = append(logLines,
			fmt.Sprintf("## 2026-11-%02d", i),
			"",
			fmt.Sprintf("- Updated [%s](%s.md).", id, id),
			"",
		)
	}
	body := strings.Join(logLines, "\n")
	lg := &bundle.Concept{
		ID:   "log",
		Path: "log.md",
		Body: body,
	}
	b.LogFiles["log.md"] = lg
	roots := resolveBundleRoots(b)
	rcache := make(remoteCache)

	singleParseAllocs := testing.AllocsPerRun(50, func() {
		src := []byte(body)
		_ = markdownForBody(body).Parser().Parse(text.NewReader(src))
	})
	validateAllocs := testing.AllocsPerRun(50, func() {
		issues := validateLogFileWithRoots("log.md", lg, b, Options{}, rcache, roots)
		if len(issues) != 0 {
			t.Fatalf("expected 0 issues, got %+v", issues)
		}
	})

	// Single-pass validation should stay well below the 2x allocation cost of double-parsing log.md.
	if validateAllocs >= singleParseAllocs*1.6 {
		t.Errorf("validateLogFileWithRoots allocated %.1f allocs/run vs %.1f for a single parse (expected single-pass < %.1f)",
			validateAllocs, singleParseAllocs, singleParseAllocs*1.6)
	}
}

func BenchmarkValidateBundle(b *testing.B) {
	bundleObj := bundle.NewBundle("/fake/path")
	for i := range 100 {
		id := fmt.Sprintf("concept-%d", i)
		bundleObj.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: fmt.Sprintf("concept-%d.md", i),
			Frontmatter: bundle.Frontmatter{
				Type:  "Metric",
				Title: fmt.Sprintf("Metric %d", i),
				Desc:  fmt.Sprintf("Metric description %d", i),
			},
			Body: fmt.Sprintf("This is body %d linking to [concept-%d](concept-%d.md)", i, (i+1)%100, (i+1)%100),
		}
	}

	for b.Loop() {
		_ = ValidateBundle(bundleObj, Options{})
	}
}

func BenchmarkValidateBundle_LinkFree(b *testing.B) {
	bundleObj := bundle.NewBundle("/fake/path")
	for i := range 100 {
		id := fmt.Sprintf("concept-%d", i)
		bundleObj.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: fmt.Sprintf("concept-%d.md", i),
			Frontmatter: bundle.Frontmatter{
				Type:  "Metric",
				Title: fmt.Sprintf("Metric %d", i),
				Desc:  fmt.Sprintf("Metric description %d", i),
			},
			Body: fmt.Sprintf("# Metric %d\n\nOwned by owner-%d@example.com. See https://example.com/metrics/%d for details.\n\n| Column | Type |\n| --- | --- |\n| id | STRING |\n", i, i, i),
		}
	}

	for b.Loop() {
		_ = ValidateBundle(bundleObj, Options{})
	}
}

func BenchmarkValidateBundle_LogFiles(b *testing.B) {
	bundleObj := bundle.NewBundle("/fake/path")
	var logLines []string
	logLines = append(logLines, "# Change Log", "")
	for i := range 25 {
		id := fmt.Sprintf("concept-%d", i)
		bundleObj.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: fmt.Sprintf("concept-%d.md", i),
			Frontmatter: bundle.Frontmatter{
				Type:  "Metric",
				Title: fmt.Sprintf("Metric %d", i),
				Desc:  fmt.Sprintf("Metric description %d", i),
			},
			Body: fmt.Sprintf("Plain metric description %d without markdown links.", i),
		}
		logLines = append(logLines,
			fmt.Sprintf("## 2026-11-%02d", 25-i),
			"",
			fmt.Sprintf("- Updated [Metric %d](concept-%d.md).", i, i),
			"",
		)
	}
	bundleObj.LogFiles["log.md"] = &bundle.Concept{
		ID:   "log",
		Path: "log.md",
		Body: strings.Join(logLines, "\n"),
	}

	for b.Loop() {
		_ = ValidateBundle(bundleObj, Options{})
	}
}

func TestValidateBundle_RuleIDsLineNumbersAndJSON(t *testing.T) {
	root := t.TempDir()
	writeFile := func(relPath, content string) {
		t.Helper()
		fullPath := filepath.Join(root, filepath.FromSlash(relPath))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatalf("mkdir %q: %v", relPath, err)
		}
		if err := os.WriteFile(fullPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write %q: %v", relPath, err)
		}
	}

	// Concept with frontmatter warning (missing description -> line 1),
	// broken frontmatter path (line 1), broken body link (line 10),
	// unmatched footnote (line 12), and broken citation (line 16).
	writeFile("metrics/mrr.md", strings.Join([]string{
		"---",                     // 1
		"type: Metric",            // 2
		"title: MRR",              // 3
		"resource: ./missing.sql", // 4
		"---",                     // 5
		"",                        // 6
		"# MRR",                   // 7
		"",                        // 8
		"Intro paragraph.",        // 9
		"See [Missing](../tables/nonexistent.md)", // 10
		"",                                       // 11
		"Derived from billing.[^unknown-source]", // 12
		"",                                       // 13
		"# Citations",                            // 14
		"",                                       // 15
		"[1] [Missing Cite](../tables/gone.md)",  // 16
	}, "\n")+"\n")

	// log.md with bad date heading on line 3 and out-of-order heading on line 7
	writeFile("log.md", strings.Join([]string{
		"# Change Log",  // 1
		"",              // 2
		"## 2026/01/01", // 3
		"",              // 4
		"## 2026-01-02", // 5
		"",              // 6
		"## 2026-02-01", // 7
	}, "\n")+"\n")

	b, err := parser.ParseBundle(context.Background(), root)
	if err != nil {
		t.Fatalf("ParseBundle failed: %v", err)
	}

	issues := ValidateBundle(b, Options{})

	type key struct {
		path   string
		ruleID string
		line   int
	}
	found := make(map[key]Issue)
	for _, iss := range issues {
		if iss.RuleID == "" {
			t.Errorf("issue missing RuleID: %+v", iss)
		}
		if iss.Line < 1 {
			t.Errorf("issue has non-positive Line: %+v", iss)
		}
		found[key{path: filepath.ToSlash(iss.Path), ruleID: iss.RuleID, line: iss.Line}] = iss
	}

	expected := []key{
		{path: "metrics/mrr.md", ruleID: RuleMissingDescription, line: 1},
		{path: "metrics/mrr.md", ruleID: RuleBrokenFrontmatterPath, line: 1},
		{path: "metrics/mrr.md", ruleID: RuleBrokenLink, line: 10},
		{path: "metrics/mrr.md", ruleID: RuleUnmatchedFootnoteSource, line: 12},
		{path: "metrics/mrr.md", ruleID: RuleBrokenCitationLink, line: 16},
		{path: "log.md", ruleID: RuleLogDateHeadingFormat, line: 3},
		{path: "log.md", ruleID: RuleLogDateHeadingOrder, line: 7},
	}

	for _, want := range expected {
		if _, ok := found[want]; !ok {
			t.Errorf("expected issue %+v not found; got issues: %+v", want, issues)
		}
	}

	// Verify JSON struct tags on Issue
	raw, err := json.Marshal(issues[0])
	if err != nil {
		t.Fatalf("json.Marshal(Issue) failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	for _, field := range []string{"concept_id", "path", "line", "rule_id", "severity", "message"} {
		if _, ok := m[field]; !ok {
			t.Errorf("expected JSON key %q in marshaled Issue, got %s", field, string(raw))
		}
	}
}
