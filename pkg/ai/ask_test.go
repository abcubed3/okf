package ai_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/ai"
	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/bundle"
)

func createSampleBundle() *bundle.Bundle {
	b := bundle.NewBundle("/test")

	b.Concepts["metrics/mrr"] = &bundle.Concept{
		ID:   "metrics/mrr",
		Path: "/test/metrics/mrr.md",
		Frontmatter: bundle.Frontmatter{
			Type:       "Metric",
			Title:      "Monthly Recurring Revenue",
			Desc:       "Normalized monthly revenue from active customer subscriptions.",
			Tags:       []string{"finance", "revenue"},
			Resource:   "analytics.mrr_daily",
			Status:     bundle.ConceptLifecycleStable,
			StaleAfter: "2027-01-01T00:00:00Z",
			Verified: []bundle.ActorInfo{
				{By: "human:alice@company.com", At: "2026-08-01T12:00:00Z"},
			},
		},
		Body: "Related: [Sanctioned MRR Query](../attestations/mrr_query.md)",
	}

	b.Concepts["attestations/mrr_query"] = &bundle.Concept{
		ID:   "attestations/mrr_query",
		Path: "/test/attestations/mrr_query.md",
		Frontmatter: bundle.Frontmatter{
			Type:  "Attestation",
			Title: "Sanctioned MRR Calculation Query",
			Desc:  "Audited query for MRR calculation.",
			Tags:  []string{"finance", "sql"},
			Attestation: &bundle.Attestation{
				Query:    "SELECT SUM(amount) AS total_mrr FROM subscriptions WHERE status = 'active';",
				Executor: "BigQuery",
				Attester: "finance-team@company.com",
			},
			Verified: []bundle.ActorInfo{
				{By: "human:bob@company.com", At: "2026-08-01T12:00:00Z"},
			},
		},
		Body: "Attested computation details.",
	}

	b.Concepts["tables/users"] = &bundle.Concept{
		ID:   "tables/users",
		Path: "/test/tables/users.md",
		Frontmatter: bundle.Frontmatter{
			Type:     "PostgreSQL Table",
			Title:    "Users Table",
			Desc:     "Store user accounts.",
			Tags:     []string{"core", "auth"},
			Resource: "public.users",
		},
		Body: "| id | email |",
	}

	b.Concepts["computations/revenue"] = &bundle.Concept{
		ID:   "computations/revenue",
		Path: "/test/computations/revenue.md",
		Frontmatter: bundle.Frontmatter{
			Type:    "Attested Computation",
			Title:   "Fiscal Year Revenue Computation",
			Desc:    "Recognized revenue for a fiscal year.",
			Tags:    []string{"finance", "fiscal"},
			Runtime: "bigquery",
		},
		Body: "# Computation\n\n    SELECT SUM(amount) AS revenue\n    FROM finance.recognized_revenue\n    WHERE fiscal_year = @year\n",
	}

	return b
}

func TestFindSeedConcepts(t *testing.T) {
	b := createSampleBundle()

	// Query matching finance tag & mrr title
	matches := ai.FindSeedConcepts(b, "How do we calculate monthly recurring revenue MRR?")
	if len(matches) == 0 {
		t.Fatalf("Expected to find matches for MRR query")
	}

	top := matches[0]
	if top.ID != "metrics/mrr" && top.ID != "attestations/mrr_query" {
		t.Errorf("Expected top match to be metrics/mrr or attestations/mrr_query, got: %s", top.ID)
	}

	// Query matching users table
	userMatches := ai.FindSeedConcepts(b, "users email accounts")
	if len(userMatches) == 0 {
		t.Fatalf("Expected to find matches for users query")
	}
	if userMatches[0].ID != "tables/users" {
		t.Errorf("Expected top match to be tables/users, got: %s", userMatches[0].ID)
	}
}

func TestAskBundle_OfflineAssembly(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")
	b := createSampleBundle()

	opts := ai.AskOptions{
		// Leaving APIKey empty to test offline assembly and grounding
		APIKey: "",
		Depth:  2,
	}

	res, err := ai.AskBundle(context.Background(), b, "How is MRR computed?", opts)
	if err != nil {
		t.Fatalf("AskBundle failed: %v", err)
	}

	if !res.Offline {
		t.Errorf("Expected AskResult.Offline = true when APIKey is empty")
	}
	if strings.Contains(res.Answer, "GEMINI_API_KEY") {
		t.Errorf("Expected offline answer not to contain GEMINI_API_KEY hint, got: %s", res.Answer)
	}

	if res.SeedConcept != "metrics/mrr" && res.SeedConcept != "attestations/mrr_query" {
		t.Errorf("Expected SeedConcept to be MRR related, got: %s", res.SeedConcept)
	}

	if len(res.ReferencedConcepts) == 0 {
		t.Errorf("Expected ReferencedConcepts to not be empty")
	}

	if len(res.Attestations) == 0 {
		t.Errorf("Expected attestations to be found in assembled context")
	} else {
		if !strings.Contains(res.Attestations[0], "SELECT SUM(amount) AS total_mrr") {
			t.Errorf("Expected attested SQL in result, got: %s", res.Attestations[0])
		}
	}

	if !strings.Contains(res.Answer, "Sanctioned Computation Query (Attested)") {
		t.Errorf("Expected offline answer to highlight sanctioned computation query")
	}

	resV02, err := ai.AskBundle(context.Background(), b, "How is fiscal year revenue computed?", ai.AskOptions{
		SeedConcept: "computations/revenue",
		Depth:       1,
	})
	if err != nil {
		t.Fatalf("AskBundle for Attested Computation failed: %v", err)
	}
	if !resV02.Offline {
		t.Errorf("Expected resV02.Offline = true when APIKey is empty")
	}
	if strings.Contains(resV02.Answer, "GEMINI_API_KEY") {
		t.Errorf("Expected offline answer not to contain GEMINI_API_KEY hint, got: %s", resV02.Answer)
	}
	if len(resV02.Attestations) == 0 || !strings.Contains(resV02.Attestations[0], "SELECT SUM(amount) AS revenue") {
		t.Errorf("Expected v0.2 Attested Computation query in Attestations, got: %+v", resV02.Attestations)
	}
}

func TestFindSeedConcepts_UsesDefaultSupersededByMaxHops(t *testing.T) {
	tests := []struct {
		name                string
		conceptCount        int
		wantDeprecatedFinal bool
	}{
		{name: "exactly eight edges", conceptCount: 9},
		{name: "nine edges stops after eight", conceptCount: 10, wantDeprecatedFinal: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			candidates := ai.FindSeedConcepts(createSupersededChain(tt.conceptCount), "legacy revenue")
			if len(candidates) != 1 {
				t.Fatalf("FindSeedConcepts() returned %d candidates, want 1", len(candidates))
			}
			if got, want := candidates[0].ID, "metrics/node-08"; got != want {
				t.Errorf("FindSeedConcepts() resolved to %q, want %q", got, want)
			}
			if got := candidates[0].IsDeprecated(); got != tt.wantDeprecatedFinal {
				t.Errorf("final concept deprecated = %v, want %v", got, tt.wantDeprecatedFinal)
			}
		})
	}
}

func TestAskBundle_UsesMaxHopsIndependentlyOfDepth(t *testing.T) {
	tests := []struct {
		name          string
		depth         int
		wantNodeCount int
	}{
		{name: "graph depth one", depth: 1, wantNodeCount: 3},
		{name: "graph depth two", depth: 2, wantNodeCount: 5},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ai.AskBundle(context.Background(), createSupersededChain(11), "legacy revenue", ai.AskOptions{
				SeedConcept: "metrics/node-00",
				Depth:       tt.depth,
			})
			if err != nil {
				t.Fatalf("AskBundle() error = %v", err)
			}
			if result.SeedConcept != "metrics/node-08" {
				t.Errorf("AskBundle() seed = %q, want metrics/node-08 after eight superseded_by hops", result.SeedConcept)
			}
			if got := len(result.ReferencedConcepts); got != tt.wantNodeCount {
				t.Errorf("graph depth %d assembled %d concepts, want %d", tt.depth, got, tt.wantNodeCount)
			}
		})
	}
}

func TestAskBundle_SupersededByCycleStops(t *testing.T) {
	b := bundle.NewBundle("/test")
	b.Concepts["metrics/a"] = &bundle.Concept{
		ID:   "metrics/a",
		Path: "/test/metrics/a.md",
		Frontmatter: bundle.Frontmatter{
			Status:       bundle.ConceptLifecycleDeprecated,
			SupersededBy: "/metrics/b.md",
		},
	}
	b.Concepts["metrics/b"] = &bundle.Concept{
		ID:   "metrics/b",
		Path: "/test/metrics/b.md",
		Frontmatter: bundle.Frontmatter{
			Status:       bundle.ConceptLifecycleDeprecated,
			SupersededBy: "/metrics/a.md",
		},
	}

	result, err := ai.AskBundle(context.Background(), b, "cycle", ai.AskOptions{
		SeedConcept: "metrics/a",
		Depth:       5,
	})
	if err != nil {
		t.Fatalf("AskBundle() error = %v", err)
	}
	if result.SeedConcept != "metrics/b" {
		t.Errorf("AskBundle() seed = %q, want metrics/b before revisiting the cycle", result.SeedConcept)
	}
}

func TestAskBundle_MaxCharsUsesAssemblerDefaultAndOverride(t *testing.T) {
	tests := []struct {
		name        string
		maxChars    int
		wantNodeCnt int
		wantLastID  string
	}{
		{name: "default", maxChars: 0, wantNodeCnt: 2, wantLastID: "budget/b"},
		{name: "negative uses default", maxChars: -1, wantNodeCnt: 2, wantLastID: "budget/b"},
		{name: "custom limit", maxChars: 8000, wantNodeCnt: 1, wantLastID: "budget/a"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result, err := ai.AskBundle(context.Background(), createCharacterBudgetBundle(), "budget", ai.AskOptions{
				SeedConcept: "budget/a",
				Depth:       2,
				MaxChars:    tt.maxChars,
			})
			if err != nil {
				t.Fatalf("AskBundle() error = %v", err)
			}
			if len(result.ReferencedConcepts) != tt.wantNodeCnt {
				t.Fatalf("AskBundle() returned %d concepts, want %d: %v", len(result.ReferencedConcepts), tt.wantNodeCnt, result.ReferencedConcepts)
			}
			if got := result.ReferencedConcepts[len(result.ReferencedConcepts)-1]; got != tt.wantLastID {
				t.Errorf("last assembled concept = %q, want %q", got, tt.wantLastID)
			}
		})
	}
}

func createSupersededChain(conceptCount int) *bundle.Bundle {
	b := bundle.NewBundle("/test")
	b.OKFVersion = "0.3"
	for i := 0; i < conceptCount; i++ {
		id := fmt.Sprintf("metrics/node-%02d", i)
		concept := &bundle.Concept{
			ID:   id,
			Path: "/test/" + id + ".md",
			Frontmatter: bundle.Frontmatter{
				Title:  "Replacement " + id,
				Status: bundle.ConceptLifecycleStable,
			},
		}
		if i == 0 {
			concept.Frontmatter.Title = "Legacy Revenue"
		}
		if i+1 < conceptCount {
			concept.Frontmatter.Status = bundle.ConceptLifecycleDeprecated
			concept.Frontmatter.SupersededBy = fmt.Sprintf("/metrics/node-%02d.md", i+1)
		}
		b.Concepts[id] = concept
	}
	return b
}

func createCharacterBudgetBundle() *bundle.Bundle {
	b := bundle.NewBundle("/test")
	ids := []string{"budget/a", "budget/b", "budget/c"}
	for i, id := range ids {
		body := strings.Repeat("x", 6000)
		if i+1 < len(ids) {
			body += "\n[next](" + ids[i+1][len("budget/"):] + ".md)"
		}
		b.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: id + ".md",
			Frontmatter: bundle.Frontmatter{
				Type:  "Metric",
				Title: id,
			},
			Body: body,
		}
	}
	return b
}

func TestAskBundle_UsesPrebuiltGraph(t *testing.T) {
	t.Setenv("GEMINI_API_KEY", "")

	t.Run("skips rebuild when graph is supplied", func(t *testing.T) {
		b := createSampleBundle()
		// Normalize to bundle-relative paths so markdown links resolve into graph edges.
		for id, c := range b.Concepts {
			c.Path = id + ".md"
		}
		prebuilt := assembly.BuildGraph(b)

		// Mutate the concept body after building the graph so a rebuild would
		// traverse tables/users instead of attestations/mrr_query.
		b.Concepts["metrics/mrr"].Body = "Related: [Users](../tables/users.md)"

		res, err := ai.AskBundle(context.Background(), b, "How is MRR computed?", ai.AskOptions{
			SeedConcept: "metrics/mrr",
			Depth:       1,
			Graph:       prebuilt,
		})
		if err != nil {
			t.Fatalf("AskBundle() error = %v", err)
		}

		if !slices.Contains(res.ReferencedConcepts, "attestations/mrr_query") {
			t.Errorf("expected pre-built graph neighbor attestations/mrr_query in ReferencedConcepts, got %v", res.ReferencedConcepts)
		}
		if slices.Contains(res.ReferencedConcepts, "tables/users") {
			t.Errorf("expected mutated body link tables/users to be ignored when opts.Graph is set, got %v", res.ReferencedConcepts)
		}
		if len(res.Attestations) == 0 {
			t.Errorf("expected attestation from pre-built graph neighbor, got none")
		}
	})

	t.Run("surfaces error for mismatched graph", func(t *testing.T) {
		b := createSampleBundle()
		emptyGraph := &assembly.ConceptGraph{
			Nodes: map[string]*assembly.ConceptNode{},
		}

		_, err := ai.AskBundle(context.Background(), b, "How is MRR computed?", ai.AskOptions{
			SeedConcept: "metrics/mrr",
			Depth:       1,
			Graph:       emptyGraph,
		})
		if err == nil {
			t.Fatal("expected error when non-nil opts.Graph lacks resolved seedID, got nil")
		}
		if !strings.Contains(err.Error(), "not found in graph") {
			t.Errorf("expected 'not found in graph' error, got: %v", err)
		}
	})
}

func createLargeSyntheticBundle(conceptCount int) *bundle.Bundle {
	b := bundle.NewBundle("/bench")
	for i := 0; i < conceptCount; i++ {
		id := fmt.Sprintf("domain/concept-%03d", i)
		next1 := fmt.Sprintf("concept-%03d.md", (i+1)%conceptCount)
		next2 := fmt.Sprintf("concept-%03d.md", (i+7)%conceptCount)
		body := fmt.Sprintf(
			"# Concept %03d\n\nOverview of concept %03d with operational metrics and schema definitions.\n\n"+
				"- Upstream dependency: [Concept Next](%s)\n"+
				"- Related calculation: [Concept Peer](%s)\n\n"+
				"## Notes\n\nDetailed documentation paragraph describing lineage, ownership, and freshness SLAs.\n",
			i, i, next1, next2,
		)
		b.Concepts[id] = &bundle.Concept{
			ID:   id,
			Path: id + ".md",
			Frontmatter: bundle.Frontmatter{
				Type:     "Metric",
				Title:    fmt.Sprintf("Synthetic Metric %03d", i),
				Desc:     fmt.Sprintf("Description for synthetic metric %03d.", i),
				Tags:     []string{"analytics", "benchmark"},
				Resource: fmt.Sprintf("warehouse.metric_%03d", i),
			},
			Body: body,
		}
	}
	return b
}

func BenchmarkAskBundle(b *testing.B) {
	b.Setenv("GEMINI_API_KEY", "")
	bndl := createLargeSyntheticBundle(400)
	prebuilt := assembly.BuildGraph(bndl)
	ctx := context.Background()

	b.Run("RebuildGraph", func(b *testing.B) {
		opts := ai.AskOptions{
			SeedConcept: "domain/concept-000",
			Depth:       2,
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := ai.AskBundle(ctx, bndl, "synthetic metric 000", opts); err != nil {
				b.Fatalf("AskBundle() error = %v", err)
			}
		}
	})

	b.Run("CachedGraph", func(b *testing.B) {
		opts := ai.AskOptions{
			SeedConcept: "domain/concept-000",
			Depth:       2,
			Graph:       prebuilt,
		}
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := ai.AskBundle(ctx, bndl, "synthetic metric 000", opts); err != nil {
				b.Fatalf("AskBundle() error = %v", err)
			}
		}
	})
}
