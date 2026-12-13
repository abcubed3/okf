package cli

import (
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
)

func buildInspectTestBundle() *bundle.Bundle {
	b := bundle.NewBundle("/tmp/test-bundle")

	// 1. Stable (omitted status), human-reviewed (current), stale_after = asOf + 10d, top-level x-team-owner
	b.Concepts["metrics/revenue"] = &bundle.Concept{
		ID:   "metrics/revenue",
		Path: "metrics/revenue.md",
		Frontmatter: bundle.Frontmatter{
			Type:       "Metric",
			StaleAfter: "2026-12-10T00:00:00Z",
			Generated:  &bundle.ActorInfo{By: "okf-harvester/v0.3", At: "2026-11-01T00:00:00Z"},
			Verified: bundle.ActorInfoList{
				{By: "human:alice", At: "2026-11-02T00:00:00Z"},
			},
			Extra: map[string]any{
				"x-team-owner": "finance",
				"custom_other": "ignored",
			},
		},
	}

	// 2. Draft, unverified (outdated verification < generated.at), stale_after == asOf (both stale and within 30d)
	b.Concepts["metrics/churn"] = &bundle.Concept{
		ID:   "metrics/churn",
		Path: "metrics/churn.md",
		Frontmatter: bundle.Frontmatter{
			Type:       "Metric",
			Status:     bundle.ConceptLifecycleDraft,
			StaleAfter: "2026-11-30T12:00:00Z",
			Generated:  &bundle.ActorInfo{By: "okf-harvester/v0.3", At: "2026-11-15T00:00:00Z"},
			Verified: bundle.ActorInfoList{
				{By: "human:bob", At: "2026-11-01T00:00:00Z"}, // outdated => unverified
			},
			Extra: map[string]any{
				"x-alpha-flag": true,
				"x-team-owner": "growth",
			},
		},
	}

	// 3. Deprecated with superseded_by, machine-confirmed, already stale before asOf
	b.Concepts["tables/legacy_orders"] = &bundle.Concept{
		ID:   "tables/legacy_orders",
		Path: "tables/legacy_orders.md",
		Frontmatter: bundle.Frontmatter{
			Type:         "Table",
			Status:       bundle.ConceptLifecycleDeprecated,
			SupersededBy: "/tables/orders.md",
			StaleAfter:   "2026-11-01T00:00:00Z",
			Verified: bundle.ActorInfoList{
				{By: "process:nightly-check", At: "2026-11-05T00:00:00Z"},
			},
			Sources: []bundle.Source{
				{
					Resource: "https://example.com/spec",
					Extra:    map[string]any{"x-nested-only": "must-not-be-counted"},
				},
			},
		},
	}

	// 4. Stable, unverified, stale_after == asOf + 30d (exact upper endpoint)
	b.Concepts["tables/orders"] = &bundle.Concept{
		ID:   "tables/orders",
		Path: "tables/orders.md",
		Frontmatter: bundle.Frontmatter{
			Type:       "Table",
			Status:     bundle.ConceptLifecycleStable,
			StaleAfter: "2026-12-30T12:00:00Z",
		},
	}

	// 5. Parse error concept — must be excluded from total_concepts, metrics, and filters
	b.Concepts["broken/bad"] = &bundle.Concept{
		ID:         "broken/bad",
		Path:       "broken/bad.md",
		ParseError: "yaml: invalid syntax",
	}

	return b
}

func TestInspectBundle_Summary(t *testing.T) {
	asOf := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	b := buildInspectTestBundle()

	env := inspectBundle(b, inspectOptions{AsOf: asOf})
	if env.Mode != inspectModeSummary {
		t.Fatalf("expected mode %q, got %q", inspectModeSummary, env.Mode)
	}
	if env.AsOf != "2026-11-30T12:00:00Z" {
		t.Fatalf("unexpected as_of: %q", env.AsOf)
	}
	if env.Summary == nil {
		t.Fatal("expected non-nil summary")
	}

	s := env.Summary
	if s.TotalConcepts != 4 {
		t.Errorf("total_concepts = %d, want 4", s.TotalConcepts)
	}
	if s.Types["Metric"] != 2 || s.Types["Table"] != 2 || len(s.Types) != 2 {
		t.Errorf("unexpected types map: %+v", s.Types)
	}
	if s.Draft != 1 {
		t.Errorf("draft = %d, want 1", s.Draft)
	}
	if s.Deprecated != 1 {
		t.Errorf("deprecated = %d, want 1", s.Deprecated)
	}
	if s.Unverified != 2 {
		t.Errorf("unverified = %d, want 2", s.Unverified)
	}
	if s.Superseded != 1 {
		t.Errorf("superseded = %d, want 1", s.Superseded)
	}
	// metrics/churn (== asOf), metrics/revenue (+10d), tables/orders (== asOf+30d)
	if s.StaleWithin30Days != 3 {
		t.Errorf("stale_within_30_days = %d, want 3", s.StaleWithin30Days)
	}
	// metrics/churn (== asOf), tables/legacy_orders (< asOf)
	if s.Stale != 2 {
		t.Errorf("stale = %d, want 2", s.Stale)
	}
	if len(s.ExtensionKeys) != 2 || s.ExtensionKeys[0] != "x-alpha-flag" || s.ExtensionKeys[1] != "x-team-owner" {
		t.Errorf("extension_keys = %v, want [x-alpha-flag x-team-owner]", s.ExtensionKeys)
	}
	if len(s.UnableToParse) != 1 || s.UnableToParse[0].ID != "broken/bad" || s.UnableToParse[0].Path != "broken/bad.md" {
		t.Errorf("unable_to_parse = %+v, want 1 entry for broken/bad", s.UnableToParse)
	}
}

func TestInspectBundle_EmptyBundleJSONDefaults(t *testing.T) {
	asOf := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	b := bundle.NewBundle("/tmp/empty")

	// Summary mode emits {} and [] defaults, not null
	summaryEnv := inspectBundle(b, inspectOptions{AsOf: asOf})
	rawSummary, err := marshalInspectEnvelope(summaryEnv)
	if err != nil {
		t.Fatalf("marshal summary failed: %v", err)
	}
	s := string(rawSummary)
	for _, want := range []string{
		`"types": {}`,
		`"extension_keys": []`,
		`"unable_to_parse": []`,
	} {
		if !strings.Contains(s, want) {
			t.Errorf("expected summary JSON to contain %s, got:\n%s", want, s)
		}
	}
	if strings.Contains(s, `"filters"`) || strings.Contains(s, `"concepts"`) || strings.Contains(s, `"match_count"`) {
		t.Errorf("summary JSON should omit filter fields, got:\n%s", s)
	}

	// Filter mode with 0 matches emits "match_count": 0 and "concepts": []
	f, err := parseFilter("type=Metric")
	if err != nil {
		t.Fatalf("parseFilter failed: %v", err)
	}
	filterEnv := inspectBundle(b, inspectOptions{AsOf: asOf, Filters: []conceptFilter{f}})
	rawFilter, err := marshalInspectEnvelope(filterEnv)
	if err != nil {
		t.Fatalf("marshal filter failed: %v", err)
	}
	fs := string(rawFilter)
	for _, want := range []string{
		`"mode": "filter"`,
		`"match_count": 0`,
		`"concepts": []`,
	} {
		if !strings.Contains(fs, want) {
			t.Errorf("expected filter JSON to contain %s, got:\n%s", want, fs)
		}
	}
	if strings.Contains(fs, `"summary"`) {
		t.Errorf("filter JSON should omit summary field, got:\n%s", fs)
	}
}

func TestInspectBundle_FiltersANDAndSemantics(t *testing.T) {
	asOf := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	b := buildInspectTestBundle()

	tests := []struct {
		name    string
		exprs   []string
		wantIDs []string
	}{
		{
			name:    "type and draft",
			exprs:   []string{"type=Metric", "draft"},
			wantIDs: []string{"metrics/churn"},
		},
		{
			name:    "omitted status treated as stable",
			exprs:   []string{"status=stable"},
			wantIDs: []string{"metrics/revenue", "tables/orders"},
		},
		{
			name:    "unverified and stale_within_30_days",
			exprs:   []string{"unverified", "stale_within_30_days"},
			wantIDs: []string{"metrics/churn", "tables/orders"},
		},
		{
			name:    "superseded and deprecated",
			exprs:   []string{"superseded", "deprecated"},
			wantIDs: []string{"tables/legacy_orders"},
		},
		{
			name:    "extension_key top-level only",
			exprs:   []string{"extension_key=x-nested-only"},
			wantIDs: []string{},
		},
		{
			name:    "extension_key matches top-level",
			exprs:   []string{"extension_key=x-team-owner"},
			wantIDs: []string{"metrics/churn", "metrics/revenue"},
		},
		{
			name:    "trust_tier machine-confirmed",
			exprs:   []string{"trust_tier=machine-confirmed"},
			wantIDs: []string{"tables/legacy_orders"},
		},
		{
			name:    "stale",
			exprs:   []string{"stale"},
			wantIDs: []string{"metrics/churn", "tables/legacy_orders"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var filters []conceptFilter
			for _, expr := range tc.exprs {
				f, err := parseFilter(expr)
				if err != nil {
					t.Fatalf("parseFilter(%q) error = %v", expr, err)
				}
				filters = append(filters, f)
			}

			env := inspectBundle(b, inspectOptions{AsOf: asOf, Filters: filters})
			if env.Mode != inspectModeFilter {
				t.Fatalf("mode = %q, want %q", env.Mode, inspectModeFilter)
			}
			if env.MatchCount == nil || *env.MatchCount != len(tc.wantIDs) {
				t.Fatalf("match_count = %v, want %d", env.MatchCount, len(tc.wantIDs))
			}
			if len(env.Concepts) != len(tc.wantIDs) {
				t.Fatalf("got %d concepts (%+v), want %v", len(env.Concepts), env.Concepts, tc.wantIDs)
			}
			for i, wantID := range tc.wantIDs {
				if env.Concepts[i].ID != wantID {
					t.Errorf("concepts[%d].ID = %q, want %q", i, env.Concepts[i].ID, wantID)
				}
			}
			if len(env.Filters) != len(tc.exprs) {
				t.Fatalf("filters descriptor count = %d, want %d", len(env.Filters), len(tc.exprs))
			}
			for _, fd := range env.Filters {
				if fd.Name == "" || fd.Description == "" {
					t.Errorf("expected non-empty name and description, got %+v", fd)
				}
			}
		})
	}
}

func TestParseFilter_Errors(t *testing.T) {
	tests := []struct {
		raw     string
		wantErr error
	}{
		{"", errInvalidFilterValue},
		{"unknown", errUnknownFilter},
		{"type=", errInvalidFilterValue},
		{"type", errInvalidFilterValue},
		{"status=archived", errInvalidFilterValue},
		{"trust_tier=gold", errInvalidFilterValue},
		{"extension_key=team-owner", errInvalidFilterValue},
		{"extension_key=x-", errInvalidFilterValue},
		{"draft=true", errInvalidFilterValue},
		{"stale=1", errInvalidFilterValue},
	}

	for _, tc := range tests {
		t.Run(tc.raw, func(t *testing.T) {
			_, err := parseFilter(tc.raw)
			if err == nil {
				t.Fatalf("parseFilter(%q) expected error, got nil", tc.raw)
			}
			if !errors.Is(err, tc.wantErr) {
				t.Errorf("parseFilter(%q) error = %v, want %v", tc.raw, err, tc.wantErr)
			}
		})
	}
}

func TestRunInspect_CLI(t *testing.T) {
	tmp := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		full := filepath.Join(tmp, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	write("metrics/mrr.md", `---
type: Metric
status: draft
x-owner: finance
---
# MRR
`)
	write("broken.md", `---
type: Metric
bad: [unclosed
---
# Broken
`)

	// Summary mode via CLI
	summaryOut := captureStdout(func() {
		if err := RunInspect([]string{tmp}); err != nil {
			t.Fatalf("RunInspect summary failed: %v", err)
		}
	})
	var summaryEnv inspectEnvelope
	if err := json.Unmarshal([]byte(summaryOut), &summaryEnv); err != nil {
		t.Fatalf("failed to unmarshal CLI summary JSON: %v\noutput:\n%s", err, summaryOut)
	}
	if summaryEnv.Mode != inspectModeSummary || summaryEnv.Summary == nil {
		t.Fatalf("unexpected summary envelope: %+v", summaryEnv)
	}
	if summaryEnv.Summary.TotalConcepts != 1 || summaryEnv.Summary.Draft != 1 || len(summaryEnv.Summary.UnableToParse) != 1 {
		t.Errorf("unexpected summary metrics: %+v", summaryEnv.Summary)
	}

	// Filter mode via CLI
	filterOut := captureStdout(func() {
		if err := RunInspect([]string{"--filter", "type=Metric", "--filter", "draft", tmp}); err != nil {
			t.Fatalf("RunInspect filter failed: %v", err)
		}
	})
	var filterEnv inspectEnvelope
	if err := json.Unmarshal([]byte(filterOut), &filterEnv); err != nil {
		t.Fatalf("failed to unmarshal CLI filter JSON: %v\noutput:\n%s", err, filterOut)
	}
	if filterEnv.Mode != inspectModeFilter || filterEnv.MatchCount == nil || *filterEnv.MatchCount != 1 {
		t.Fatalf("unexpected filter envelope: %+v", filterEnv)
	}
	if len(filterEnv.Concepts) != 1 || filterEnv.Concepts[0].ID != "metrics/mrr" || filterEnv.Concepts[0].Path != "metrics/mrr.md" {
		t.Errorf("unexpected filter concepts: %+v", filterEnv.Concepts)
	}

	// Flags placed after [path] are still parsed as filter flags
	postPathCases := []struct {
		name string
		args []string
	}{
		{name: "separate flag value after path", args: []string{tmp, "--filter", "type=Metric", "--filter", "draft"}},
		{name: "equals flag after path", args: []string{tmp, "--filter=draft"}},
	}
	for _, tc := range postPathCases {
		t.Run(tc.name, func(t *testing.T) {
			out := captureStdout(func() {
				if err := RunInspect(tc.args); err != nil {
					t.Fatalf("RunInspect(%v) failed: %v", tc.args, err)
				}
			})
			var env inspectEnvelope
			if err := json.Unmarshal([]byte(out), &env); err != nil {
				t.Fatalf("failed to unmarshal CLI filter JSON: %v\noutput:\n%s", err, out)
			}
			if env.Mode != inspectModeFilter || env.MatchCount == nil || *env.MatchCount != 1 {
				t.Fatalf("unexpected filter envelope for %v: %+v", tc.args, env)
			}
		})
	}

	// Extra positional arguments return an error
	if err := RunInspect([]string{tmp, "extra"}); err == nil {
		t.Error("expected error when extra positional arguments are provided, got nil")
	}

	// --help returns nil without error
	if err := RunInspect([]string{"--help"}); err != nil {
		t.Errorf("RunInspect(--help) returned error: %v", err)
	}
}

func TestInspectBundle_ExcludesBareXDashAndEmptyType(t *testing.T) {
	b := bundle.NewBundle("/tmp/edge")
	b.Concepts["metrics/edge"] = &bundle.Concept{
		ID:   "metrics/edge",
		Path: "metrics/edge.md",
		Frontmatter: bundle.Frontmatter{
			Type: "  ",
			Extra: map[string]any{
				"x-":      "bare",
				"x-valid": "ok",
				"non_ext": 1,
			},
		},
	}

	env := inspectBundle(b, inspectOptions{AsOf: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)})
	if env.Summary == nil {
		t.Fatal("expected summary")
	}
	if _, hasEmpty := env.Summary.Types[""]; hasEmpty || len(env.Summary.Types) != 0 {
		t.Errorf("expected empty types map when concept Type is blank, got %+v", env.Summary.Types)
	}
	if len(env.Summary.ExtensionKeys) != 1 || env.Summary.ExtensionKeys[0] != "x-valid" {
		t.Errorf("extension_keys = %v, want [x-valid] (excluding bare x-)", env.Summary.ExtensionKeys)
	}
}
