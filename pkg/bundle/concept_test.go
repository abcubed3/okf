package bundle_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	"go.yaml.in/yaml/v4"
)

func TestDeriveActorTrustTier(t *testing.T) {
	tests := []struct {
		name     string
		by       string
		expected string
		isHuman  bool
	}{
		{
			name:     "empty by",
			by:       "",
			expected: bundle.TrustTierUnverified,
			isHuman:  false,
		},
		{
			name:     "whitespace only",
			by:       "   ",
			expected: bundle.TrustTierUnverified,
			isHuman:  false,
		},
		{
			name:     "human actor standard",
			by:       "human:ahormati",
			expected: bundle.TrustTierHumanReviewed,
			isHuman:  true,
		},
		{
			name:     "human actor uppercase",
			by:       "HUMAN:alice",
			expected: bundle.TrustTierHumanReviewed,
			isHuman:  true,
		},
		{
			name:     "human actor with spaces",
			by:       "  human:bob@example.com  ",
			expected: bundle.TrustTierHumanReviewed,
			isHuman:  true,
		},
		{
			name:     "process actor",
			by:       "process:finance-nightly",
			expected: bundle.TrustTierMachineConfirmed,
			isHuman:  false,
		},
		{
			name:     "agent tool producer/version",
			by:       "reference_agent/gemini-2.5-pro",
			expected: bundle.TrustTierMachineConfirmed,
			isHuman:  false,
		},
		{
			name:     "okf harvester actor",
			by:       "okf-harvester/v0.2",
			expected: bundle.TrustTierMachineConfirmed,
			isHuman:  false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			actor := bundle.ActorInfo{By: tc.by}
			if got := actor.Tier(); got != tc.expected {
				t.Errorf("actor.Tier() = %q, expected %q", got, tc.expected)
			}
			if got := bundle.DeriveActorTrustTier(tc.by); got != tc.expected {
				t.Errorf("DeriveActorTrustTier(%q) = %q, expected %q", tc.by, got, tc.expected)
			}
			if got := actor.IsHuman(); got != tc.isHuman {
				t.Errorf("actor.IsHuman() = %v, expected %v", got, tc.isHuman)
			}
		})
	}
}

func TestConceptTrustTierPrecedence(t *testing.T) {
	tests := []struct {
		name       string
		verified   bundle.ActorInfoList
		expected   string
		isVerified bool
	}{
		{
			name:       "nil verified",
			verified:   nil,
			expected:   bundle.TrustTierUnverified,
			isVerified: false,
		},
		{
			name:       "empty verified",
			verified:   bundle.ActorInfoList{},
			expected:   bundle.TrustTierUnverified,
			isVerified: false,
		},
		{
			name: "single empty actor in verified",
			verified: bundle.ActorInfoList{
				{By: ""},
			},
			expected:   bundle.TrustTierUnverified,
			isVerified: false,
		},
		{
			name: "single machine-confirmed actor",
			verified: bundle.ActorInfoList{
				{By: "process:finance-nightly", At: "2026-06-25T09:00:00Z"},
			},
			expected:   bundle.TrustTierMachineConfirmed,
			isVerified: true,
		},
		{
			name: "multiple machine-confirmed actors",
			verified: bundle.ActorInfoList{
				{By: "process:finance-nightly"},
				{By: "agent:audit-bot"},
			},
			expected:   bundle.TrustTierMachineConfirmed,
			isVerified: true,
		},
		{
			name: "single human-reviewed actor",
			verified: bundle.ActorInfoList{
				{By: "human:ahormati", At: "2026-06-25T09:00:00Z"},
			},
			expected:   bundle.TrustTierHumanReviewed,
			isVerified: true,
		},
		{
			name: "mixed actors - human review takes highest precedence",
			verified: bundle.ActorInfoList{
				{By: "process:finance-nightly", At: "2026-06-25T09:00:00Z"},
				{By: "human:ahormati", At: "2026-06-26T10:00:00Z"},
				{By: "reference_agent/gemini-2.5-pro", At: "2026-06-27T12:00:00Z"},
			},
			expected:   bundle.TrustTierHumanReviewed,
			isVerified: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &bundle.Concept{
				Frontmatter: bundle.Frontmatter{
					Verified: tc.verified,
				},
			}
			if got := c.TrustTier(); got != tc.expected {
				t.Errorf("c.TrustTier() = %q, expected %q", got, tc.expected)
			}
			if got := c.IsVerified(); got != tc.isVerified {
				t.Errorf("c.IsVerified() = %v, expected %v", got, tc.isVerified)
			}
		})
	}
}

func TestConceptsByTrustTier(t *testing.T) {
	b := bundle.NewBundle("/test")
	b.Concepts["concept-unver"] = &bundle.Concept{
		ID: "concept-unver",
	}
	b.Concepts["concept-machine"] = &bundle.Concept{
		ID: "concept-machine",
		Frontmatter: bundle.Frontmatter{
			Verified: bundle.ActorInfoList{
				{By: "process:validator"},
			},
		},
	}
	b.Concepts["concept-human"] = &bundle.Concept{
		ID: "concept-human",
		Frontmatter: bundle.Frontmatter{
			Verified: bundle.ActorInfoList{
				{By: "human:lead-architect"},
			},
		},
	}

	// Canonical tier tests
	unver := b.ConceptsByTrustTier(bundle.TrustTierUnverified)
	if len(unver) != 1 || unver[0].ID != "concept-unver" {
		t.Errorf("unexpected unverified concepts: %v", unver)
	}

	machine := b.ConceptsByTrustTier(bundle.TrustTierMachineConfirmed)
	if len(machine) != 1 || machine[0].ID != "concept-machine" {
		t.Errorf("unexpected machine-confirmed concepts: %v", machine)
	}

	human := b.ConceptsByTrustTier(bundle.TrustTierHumanReviewed)
	if len(human) != 1 || human[0].ID != "concept-human" {
		t.Errorf("unexpected human-reviewed concepts: %v", human)
	}

	// Backwards compatibility alias tests
	legacyHuman := b.ConceptsByTrustTier("human")
	if len(legacyHuman) != 1 || legacyHuman[0].ID != "concept-human" {
		t.Errorf("legacy 'human' alias failed: %v", legacyHuman)
	}

	legacyAutomated := b.ConceptsByTrustTier("automated")
	if len(legacyAutomated) != 1 || legacyAutomated[0].ID != "concept-machine" {
		t.Errorf("legacy 'automated' alias failed: %v", legacyAutomated)
	}
}

func TestBareMappingVerifiedYAMLUnmarshaling(t *testing.T) {
	yamlInput := `
type: Metric
title: Bare Mapping Verifier
verified: { by: "human:alice", at: "2026-06-25T09:00:00Z" }
`
	var fm bundle.Frontmatter
	err := yaml.Unmarshal([]byte(yamlInput), &fm)
	if err != nil {
		t.Fatalf("failed to unmarshal bare mapping verified: %v", err)
	}

	if len(fm.Verified) != 1 {
		t.Fatalf("expected 1 verified record, got %d", len(fm.Verified))
	}
	if fm.Verified[0].By != "human:alice" {
		t.Errorf("expected by='human:alice', got %q", fm.Verified[0].By)
	}
	if fm.Verified[0].At != "2026-06-25T09:00:00Z" {
		t.Errorf("expected at='2026-06-25T09:00:00Z', got %q", fm.Verified[0].At)
	}

	concept := &bundle.Concept{Frontmatter: fm}
	if concept.TrustTier() != bundle.TrustTierHumanReviewed {
		t.Errorf("expected tier %q, got %q", bundle.TrustTierHumanReviewed, concept.TrustTier())
	}
}

func TestSequenceVerifiedYAMLUnmarshaling(t *testing.T) {
	yamlInput := `
type: Metric
title: Sequence Verifier
verified:
  - by: "process:nightly-cron"
    at: "2026-06-25T00:00:00Z"
  - by: "human:bob"
    at: "2026-06-25T12:00:00Z"
`
	var fm bundle.Frontmatter
	err := yaml.Unmarshal([]byte(yamlInput), &fm)
	if err != nil {
		t.Fatalf("failed to unmarshal sequence verified: %v", err)
	}

	if len(fm.Verified) != 2 {
		t.Fatalf("expected 2 verified records, got %d", len(fm.Verified))
	}
	if fm.Verified[0].By != "process:nightly-cron" {
		t.Errorf("expected by='process:nightly-cron', got %q", fm.Verified[0].By)
	}
	if fm.Verified[1].By != "human:bob" {
		t.Errorf("expected by='human:bob', got %q", fm.Verified[1].By)
	}

	concept := &bundle.Concept{Frontmatter: fm}
	if concept.TrustTier() != bundle.TrustTierHumanReviewed {
		t.Errorf("expected tier %q, got %q", bundle.TrustTierHumanReviewed, concept.TrustTier())
	}
}

func TestConceptIsStale(t *testing.T) {
	past := time.Now().Add(-1 * time.Hour).Format(time.RFC3339)
	future := time.Now().Add(1 * time.Hour).Format(time.RFC3339)

	staleConcept := &bundle.Concept{
		Frontmatter: bundle.Frontmatter{StaleAfter: past},
	}
	if !staleConcept.IsStale(time.Now()) {
		t.Error("expected concept to be stale")
	}

	freshConcept := &bundle.Concept{
		Frontmatter: bundle.Frontmatter{StaleAfter: future},
	}
	if freshConcept.IsStale(time.Now()) {
		t.Error("expected concept to be fresh")
	}

	emptyConcept := &bundle.Concept{}
	if emptyConcept.IsStale(time.Now()) {
		t.Error("expected concept with no stale_after to not be stale")
	}
}

func TestConceptIsDeprecated(t *testing.T) {
	tests := []struct {
		name   string
		status bundle.ConceptLifecycleStatus
		want   bool
	}{
		{name: "deprecated", status: bundle.ConceptLifecycleDeprecated, want: true},
		{name: "case and whitespace insensitive", status: "  DEPRECATED  ", want: true},
		{name: "stable", status: bundle.ConceptLifecycleStable, want: false},
		{name: "empty", status: "", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &bundle.Concept{Frontmatter: bundle.Frontmatter{Status: tt.status}}
			if got := c.IsDeprecated(); got != tt.want {
				t.Errorf("IsDeprecated() = %v, want %v", got, tt.want)
			}
		})
	}

	var nilConcept *bundle.Concept
	if nilConcept.IsDeprecated() {
		t.Error("IsDeprecated() on a nil concept should be false")
	}
}

func TestSourceBackwardCompatibility(t *testing.T) {
	t.Run("YAML with legacy uri field", func(t *testing.T) {
		input := `
sources:
  - uri: "https://stripe.com/docs/billing"
    title: "Stripe Docs"
    author: "Stripe Team"
`
		var fm bundle.Frontmatter
		if err := yaml.Unmarshal([]byte(input), &fm); err != nil {
			t.Fatalf("failed to unmarshal legacy uri: %v", err)
		}
		if len(fm.Sources) != 1 {
			t.Fatalf("expected 1 source, got %d", len(fm.Sources))
		}
		src := fm.Sources[0]
		if src.Resource != "https://stripe.com/docs/billing" {
			t.Errorf("expected Resource to be populated from uri, got %q", src.Resource)
		}
		if src.URI() != "https://stripe.com/docs/billing" {
			t.Errorf("expected URI() to return %q, got %q", "https://stripe.com/docs/billing", src.URI())
		}
		if src.Title != "Stripe Docs" || src.Author != "Stripe Team" {
			t.Errorf("expected title and author to be preserved, got %+v", src)
		}
	})

	t.Run("YAML with spec resource field", func(t *testing.T) {
		input := `
sources:
  - resource: "https://stripe.com/docs/v0_2"
    title: "Stripe Spec Docs"
`
		var fm bundle.Frontmatter
		if err := yaml.Unmarshal([]byte(input), &fm); err != nil {
			t.Fatalf("failed to unmarshal resource: %v", err)
		}
		if len(fm.Sources) != 1 {
			t.Fatalf("expected 1 source, got %d", len(fm.Sources))
		}
		src := fm.Sources[0]
		if src.Resource != "https://stripe.com/docs/v0_2" {
			t.Errorf("expected Resource %q, got %q", "https://stripe.com/docs/v0_2", src.Resource)
		}
		if src.URI() != "https://stripe.com/docs/v0_2" {
			t.Errorf("expected URI() %q, got %q", "https://stripe.com/docs/v0_2", src.URI())
		}
	})

	t.Run("YAML resource takes precedence over uri", func(t *testing.T) {
		input := `
sources:
  - resource: "https://canonical.com/spec"
    uri: "https://legacy.com/old"
`
		var fm bundle.Frontmatter
		if err := yaml.Unmarshal([]byte(input), &fm); err != nil {
			t.Fatalf("failed to unmarshal: %v", err)
		}
		src := fm.Sources[0]
		if src.Resource != "https://canonical.com/spec" {
			t.Errorf("expected Resource %q to take precedence, got %q", "https://canonical.com/spec", src.Resource)
		}
	})

	t.Run("YAML marshal emits resource and not uri", func(t *testing.T) {
		src := bundle.Source{
			Resource: "https://example.com/asset",
			Title:    "Example Asset",
		}
		out, err := yaml.Marshal(src)
		if err != nil {
			t.Fatalf("failed to marshal Source: %v", err)
		}
		strOut := string(out)
		if !strings.Contains(strOut, "resource: https://example.com/asset") {
			t.Errorf("expected marshal output to contain 'resource: ...', got:\n%s", strOut)
		}
		if strings.Contains(strOut, "uri:") {
			t.Errorf("expected marshal output to NOT contain 'uri:', got:\n%s", strOut)
		}
	})

	t.Run("JSON unmarshal supports legacy uri and resource", func(t *testing.T) {
		jsonLegacy := `{"uri":"https://stripe.com/json","title":"Stripe JSON"}`
		var src1 bundle.Source
		if err := json.Unmarshal([]byte(jsonLegacy), &src1); err != nil {
			t.Fatalf("failed to unmarshal JSON with uri: %v", err)
		}
		if src1.Resource != "https://stripe.com/json" || src1.URI() != "https://stripe.com/json" {
			t.Errorf("expected Resource to be populated from JSON uri, got %q", src1.Resource)
		}

		jsonSpec := `{"resource":"https://stripe.com/spec","title":"Stripe Spec"}`
		var src2 bundle.Source
		if err := json.Unmarshal([]byte(jsonSpec), &src2); err != nil {
			t.Fatalf("failed to unmarshal JSON with resource: %v", err)
		}
		if src2.Resource != "https://stripe.com/spec" || src2.URI() != "https://stripe.com/spec" {
			t.Errorf("expected Resource %q, got %q", "https://stripe.com/spec", src2.Resource)
		}
	})

	t.Run("YAML round-trip preserves Source.ID", func(t *testing.T) {
		input := `
sources:
  - id: "rev-policy"
    resource: "https://wiki.acme/finance/revenue-recognition"
    title: "Revenue Recognition Policy"
`
		var fm bundle.Frontmatter
		if err := yaml.Unmarshal([]byte(input), &fm); err != nil {
			t.Fatalf("failed to unmarshal Source with id: %v", err)
		}
		if len(fm.Sources) != 1 || fm.Sources[0].ID != "rev-policy" {
			t.Fatalf("expected Source.ID='rev-policy', got %+v", fm.Sources)
		}
		out, err := yaml.Marshal(fm.Sources[0])
		if err != nil {
			t.Fatalf("failed to marshal Source: %v", err)
		}
		if !strings.Contains(string(out), "id: rev-policy") {
			t.Errorf("expected marshaled YAML to contain 'id: rev-policy', got:\n%s", string(out))
		}
	})
}

func TestConceptSanctionedQuery(t *testing.T) {
	cIndented := &bundle.Concept{
		Frontmatter: bundle.Frontmatter{
			Type:    "Attested Computation",
			Runtime: "bigquery",
		},
		Body: "# Computation\n\n    SELECT SUM(amount) AS revenue\n    FROM finance.recognized_revenue\n    WHERE fiscal_year = @year\n\nThe computation binds only the declared parameters.\n",
	}
	wantIndented := "SELECT SUM(amount) AS revenue\nFROM finance.recognized_revenue\nWHERE fiscal_year = @year"
	if got := cIndented.SanctionedQuery(); got != wantIndented {
		t.Errorf("SanctionedQuery() indented = %q, want %q", got, wantIndented)
	}

	cFenced := &bundle.Concept{
		Frontmatter: bundle.Frontmatter{
			Type:    "Attested Computation",
			Runtime: "bigquery",
		},
		Body: "# Computation\n\n```sql\nSELECT COUNT(*) FROM users;\n```\n",
	}
	if got := cFenced.SanctionedQuery(); got != "SELECT COUNT(*) FROM users;" {
		t.Errorf("SanctionedQuery() fenced = %q, want %q", got, "SELECT COUNT(*) FROM users;")
	}
}

func TestV03CurrentOnlyTrustTiers(t *testing.T) {
	tests := []struct {
		name         string
		generated    *bundle.ActorInfo
		verified     bundle.ActorInfoList
		wantTier     string
		wantOutdated bool
	}{
		{
			name:         "human review at same instant as generated.at is current",
			generated:    &bundle.ActorInfo{By: "reference_agent/gemini", At: "2026-11-18T12:00:00Z"},
			verified:     bundle.ActorInfoList{{By: "human:alice", At: "2026-11-18T12:00:00Z"}},
			wantTier:     bundle.TrustTierHumanReviewed,
			wantOutdated: false,
		},
		{
			name:         "agent edit after human review demotes to unverified while preserving history",
			generated:    &bundle.ActorInfo{By: "reference_agent/gemini", At: "2026-11-19T10:00:00Z"},
			verified:     bundle.ActorInfoList{{By: "human:alice", At: "2026-11-18T12:00:00Z"}},
			wantTier:     bundle.TrustTierUnverified,
			wantOutdated: true,
		},
		{
			name:      "agent edit after human review with newer process check demotes to machine-confirmed",
			generated: &bundle.ActorInfo{By: "reference_agent/gemini", At: "2026-11-19T10:00:00Z"},
			verified: bundle.ActorInfoList{
				{By: "human:alice", At: "2026-11-18T12:00:00Z"},
				{By: "process:ci-check", At: "2026-11-19T10:05:00Z"},
			},
			wantTier:     bundle.TrustTierMachineConfirmed,
			wantOutdated: true,
		},
		{
			name:         "team actor counts as machine-confirmed, not human-reviewed",
			generated:    &bundle.ActorInfo{By: "human:author", At: "2026-11-18T12:00:00Z"},
			verified:     bundle.ActorInfoList{{By: "team:finance", At: "2026-11-18T13:00:00Z"}},
			wantTier:     bundle.TrustTierMachineConfirmed,
			wantOutdated: false,
		},
		{
			name:         "timezone offset equivalence (+02:00 equals earlier Z instant)",
			generated:    &bundle.ActorInfo{By: "reference_agent/gemini", At: "2026-11-18T10:00:00Z"},
			verified:     bundle.ActorInfoList{{By: "human:alice", At: "2026-11-18T12:00:00+02:00"}},
			wantTier:     bundle.TrustTierHumanReviewed,
			wantOutdated: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &bundle.Concept{
				Frontmatter: bundle.Frontmatter{
					Type:      "Metric",
					Generated: tt.generated,
					Verified:  tt.verified,
				},
			}
			if got := c.TrustTier(); got != tt.wantTier {
				t.Errorf("TrustTier() = %q, want %q", got, tt.wantTier)
			}
			if got := c.HasOutdatedVerifications(); got != tt.wantOutdated {
				t.Errorf("HasOutdatedVerifications() = %v, want %v", got, tt.wantOutdated)
			}
		})
	}
}

func TestV03NestedExtensionsAndCoercionRoundTrip(t *testing.T) {
	input := `
okf_version: 0.3
license: CC-BY-4.0
type: Attested Computation
title: 12345
tags: finance
status: deprecated
superseded_by: /metrics/net-revenue.md
x-acme-owner: team:finance
usage_window:
  from: 2026-10-01T00:00:00Z
  to: 2026-11-01T00:00:00Z
  x-acme-window: rolling-30d
sources:
  resource: /references/policy.md
  usage_window:
    from: 2026-09-01T00:00:00Z
    to: 2026-10-01T00:00:00Z
  x-acme-source-tier: gold
generated:
  by: reference_agent/gemini
  at: 2026-11-18T12:00:00Z
  x-acme-trace: trace-99
verified:
  by: human:alice
  at: 2026-11-18T13:00:00Z
  x-acme-ticket: FIN-42
runtime: bigquery
parameters:
  name: year
  type: integer
  required: true
  x-acme-ui-hint: dropdown
executor:
  resource: /references/run.md
  receipt: job_id
  x-acme-timeout: 30s
attester:
  resource: /references/check.py
  x-acme-strict: true
`
	var fm bundle.Frontmatter
	if err := yaml.Unmarshal([]byte(input), &fm); err != nil {
		t.Fatalf("yaml.Unmarshal failed: %v", err)
	}
	if fm.OKFVersion != "0.3" || fm.License != "CC-BY-4.0" || fm.Title != "12345" {
		t.Fatalf("unexpected coerced scalars: okf_version=%q license=%q title=%q", fm.OKFVersion, fm.License, fm.Title)
	}
	if fm.SupersededBy != "/metrics/net-revenue.md" {
		t.Errorf("SupersededBy = %q, want /metrics/net-revenue.md", fm.SupersededBy)
	}
	if len(fm.Tags) != 1 || fm.Tags[0] != "finance" {
		t.Errorf("Tags coercion failed: %v", fm.Tags)
	}
	if len(fm.Sources) != 1 || fm.Sources[0].Extra["x-acme-source-tier"] != "gold" || fm.Sources[0].UsageWindow == nil {
		t.Errorf("Sources coercion/extension failed: %+v", fm.Sources)
	}
	if fm.Executor == nil || len(fm.Executor.Receipt) != 1 || fm.Executor.Receipt[0] != "job_id" || fm.Executor.Extra["x-acme-timeout"] != "30s" {
		t.Errorf("Executor coercion/extension failed: %+v", fm.Executor)
	}
	if fm.Generated == nil || fm.Generated.Extra["x-acme-trace"] != "trace-99" {
		t.Errorf("Generated extension lost: %+v", fm.Generated)
	}
	if len(fm.Verified) != 1 || fm.Verified[0].Extra["x-acme-ticket"] != "FIN-42" {
		t.Errorf("Verified extension lost: %+v", fm.Verified)
	}
	if len(fm.Parameters) != 1 || fm.Parameters[0].Extra["x-acme-ui-hint"] != "dropdown" {
		t.Errorf("Parameters extension lost: %+v", fm.Parameters)
	}
	if fm.Attester == nil || fm.Attester.Extra["x-acme-strict"] != true {
		t.Errorf("Attester extension lost: %+v", fm.Attester)
	}

	// Verify round-trip via FormatConceptMarkdown preserves all nested x-* keys
	c := &bundle.Concept{
		ID:             "computations/rev",
		Path:           "computations/rev.md",
		Frontmatter:    fm,
		HasFrontmatter: true,
		Body:           "# Computation\n\n```sql\nSELECT 1;\n```\n",
	}
	md, err := bundle.FormatConceptMarkdown(c)
	if err != nil {
		t.Fatalf("FormatConceptMarkdown failed: %v", err)
	}
	for _, wantSub := range []string{
		"x-acme-owner: team:finance",
		"x-acme-window: rolling-30d",
		"x-acme-source-tier: gold",
		"x-acme-trace: trace-99",
		"x-acme-ticket: FIN-42",
		"x-acme-ui-hint: dropdown",
		"x-acme-timeout: 30s",
		"x-acme-strict: true",
		"superseded_by: /metrics/net-revenue.md",
		"license: CC-BY-4.0",
	} {
		if !strings.Contains(md, wantSub) {
			t.Errorf("round-tripped markdown missing %q:\n%s", wantSub, md)
		}
	}

	// Exact boundary IsStale (now >= stale_after)
	exactInstant := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	cStaleBoundary := &bundle.Concept{
		Frontmatter: bundle.Frontmatter{StaleAfter: "2026-11-18T00:00:00Z"},
	}
	if !cStaleBoundary.IsStale(exactInstant) {
		t.Errorf("expected IsStale to be true when now == stale_after")
	}
}

func TestReviewRegressions_TrustWriterMergeAndSymlinkContainment(t *testing.T) {
	// 1. Malformed generated.at must fail closed in CurrentVerifications
	cBadGen := &bundle.Concept{
		Frontmatter: bundle.Frontmatter{
			Generated: &bundle.ActorInfo{By: "agent/v1", At: "not-a-timestamp"},
			Verified:  bundle.ActorInfoList{{By: "human:alice", At: "2026-11-18T12:00:00Z"}},
		},
	}
	if cBadGen.TrustTier() != bundle.TrustTierUnverified {
		t.Fatalf("expected malformed generated.at to fail closed to unverified, got %q", cBadGen.TrustTier())
	}
	if cBadGen.HasOutdatedVerifications() {
		t.Fatalf("expected HasOutdatedVerifications=false when generated.at is unparseable")
	}

	// 2. Scalar verified YAML must return an unmarshal error rather than silently dropping to nil
	var badFM bundle.Frontmatter
	if err := yaml.Unmarshal([]byte("type: Metric\nverified: \"human:alice\"\n"), &badFM); err == nil {
		t.Fatalf("expected unmarshal error on scalar verified value, got nil (%+v)", badFM.Verified)
	}

	// 3. FormatConceptMarkdown nil safety and zero-frontmatter handling
	if _, err := bundle.FormatConceptMarkdown(nil); err == nil {
		t.Fatalf("expected error on FormatConceptMarkdown(nil)")
	}
	emptyC := &bundle.Concept{ID: "notes", Path: "notes.md", Body: "# Plain body"}
	formattedEmpty, err := bundle.FormatConceptMarkdown(emptyC)
	if err != nil {
		t.Fatalf("FormatConceptMarkdown failed: %v", err)
	}
	if strings.Contains(formattedEmpty, "{}") {
		t.Fatalf("FormatConceptMarkdown emitted '{}' on zero frontmatter:\n%s", formattedEmpty)
	}

	// 4. MergeUnion recency prefers newer generated.at (including RFC3339Nano) over older verified[].at
	// Put newer as source (c1) and older as target (c2) since equal timestamps favor target (c2).
	newer := bundle.NewBundle("/src")
	newer.Concepts["metrics/mrr"] = &bundle.Concept{
		ID:   "metrics/mrr",
		Path: "metrics/mrr.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "Metric",
			Title:     "New Edited Title",
			Generated: &bundle.ActorInfo{By: "agent/v2", At: "2026-09-15T14:30:00.123456789Z"},
			Verified:  bundle.ActorInfoList{{By: "process:ci", At: "2026-08-01T12:00:00Z"}},
		},
		Body: "new body",
	}
	older := bundle.NewBundle("/dst")
	older.Concepts["metrics/mrr"] = &bundle.Concept{
		ID:   "metrics/mrr",
		Path: "metrics/mrr.md",
		Frontmatter: bundle.Frontmatter{
			Type:      "Metric",
			Title:     "Old Title",
			Generated: &bundle.ActorInfo{By: "agent/v1", At: "2026-08-05T10:00:00Z"},
			Verified:  bundle.ActorInfoList{{By: "process:ci", At: "2026-08-01T12:00:00Z"}},
		},
		Body: "old body",
	}
	merged, err := bundle.Merge(newer, older, bundle.MergeUnion)
	if err != nil {
		t.Fatalf("Merge failed: %v", err)
	}
	if merged.Concepts["metrics/mrr"].Body != "new body" {
		t.Errorf("expected newer generated.at revision to win when both unverified/outdated, got body=%q", merged.Concepts["metrics/mrr"].Body)
	}

	// 5. Symlink write containment in WriteBundle and MigrateBundleToV03
	outsideDir := t.TempDir()
	secretFile := filepath.Join(outsideDir, "secret.md")
	if err := os.WriteFile(secretFile, []byte("DO NOT OVERWRITE"), 0o644); err != nil {
		t.Fatal(err)
	}

	bundleDir := t.TempDir()
	symlinkPath := filepath.Join(bundleDir, "evil.md")
	if err := os.Symlink(secretFile, symlinkPath); err != nil {
		t.Skipf("symlink not supported in test environment: %v", err)
	}

	bSym := bundle.NewBundle(bundleDir)
	bSym.Concepts["evil"] = &bundle.Concept{
		ID:             "evil",
		Path:           "evil.md",
		HasFrontmatter: true,
		Frontmatter:    bundle.Frontmatter{Type: "Metric", Timestamp: "2026-01-01"},
		Body:           "overwritten",
	}
	if err := bundle.WriteBundle(bSym, bundleDir); err == nil {
		t.Fatalf("expected WriteBundle to reject overwriting symlink target")
	}
	if _, err := bundle.MigrateBundleToV03(bSym, false); err == nil {
		t.Fatalf("expected MigrateBundleToV03 to reject overwriting symlink target")
	}
	secretBytes, err := os.ReadFile(secretFile)
	if err != nil {
		t.Fatal(err)
	}
	if string(secretBytes) != "DO NOT OVERWRITE" {
		t.Fatalf("external file was modified via symlink: %q", string(secretBytes))
	}

	// 6. MigrateBundleToV03 handles standalone sources[].uri, single-segment root links, nested index, and skips code spans/fences
	migDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(migDir, "metrics"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(migDir, "glossary.md"), []byte("---\ntype: Glossary\ntitle: Glossary\ndescription: Terms\n---\n# Glossary\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mrrRaw := "---\ntype: Metric\ntitle: MRR\ndescription: Revenue\nsources:\n  - uri: https://stripe.com/docs\n---\nSee [Glossary](glossary.md) and ``code ` [Ignore](glossary.md)``.\n\n~~~\n[FenceIgnore](glossary.md)\n~~~\n"
	if err := os.WriteFile(filepath.Join(migDir, "metrics", "mrr.md"), []byte(mrrRaw), 0o644); err != nil {
		t.Fatal(err)
	}
	nestedIdxRaw := "# Metrics\nSee [Glossary](glossary.md).\n"
	if err := os.WriteFile(filepath.Join(migDir, "metrics", "index.md"), []byte(nestedIdxRaw), 0o644); err != nil {
		t.Fatal(err)
	}

	bMig := bundle.NewBundle(migDir)
	var mrrFM bundle.Frontmatter
	if err := yaml.Unmarshal([]byte("type: Metric\ntitle: MRR\ndescription: Revenue\nsources:\n  - uri: https://stripe.com/docs\n"), &mrrFM); err != nil {
		t.Fatal(err)
	}
	bMig.Concepts["metrics/mrr"] = &bundle.Concept{
		ID:             "metrics/mrr",
		Path:           filepath.FromSlash("metrics/mrr.md"),
		HasFrontmatter: true,
		Frontmatter:    mrrFM,
		Body:           "See [Glossary](glossary.md) and ``code ` [Ignore](glossary.md)``.\n\n~~~\n[FenceIgnore](glossary.md)\n~~~\n",
	}
	bMig.IndexFiles["metrics/index.md"] = &bundle.Concept{
		ID:   "metrics/index",
		Path: filepath.FromSlash("metrics/index.md"),
		Body: nestedIdxRaw,
	}

	rep, err := bundle.MigrateBundleToV03(bMig, false)
	if err != nil {
		t.Fatalf("MigrateBundleToV03 failed: %v", err)
	}
	if rep.Updated != 2 {
		t.Fatalf("expected 2 updated files (metrics/mrr.md and metrics/index.md), got %d: %+v", rep.Updated, rep.Files)
	}
	migratedMRRBytes, err := os.ReadFile(filepath.Join(migDir, "metrics", "mrr.md"))
	if err != nil {
		t.Fatal(err)
	}
	migratedMRR := string(migratedMRRBytes)
	if strings.Contains(migratedMRR, "uri:") || !strings.Contains(migratedMRR, "resource: https://stripe.com/docs") {
		t.Errorf("expected sources[].uri to be rewritten to resource:, got:\n%s", migratedMRR)
	}
	if !strings.Contains(migratedMRR, "See [Glossary](/glossary.md)") {
		t.Errorf("expected single-segment root link to be anchored to /glossary.md, got:\n%s", migratedMRR)
	}
	if !strings.Contains(migratedMRR, "``code ` [Ignore](glossary.md)``") || !strings.Contains(migratedMRR, "[FenceIgnore](glossary.md)") {
		t.Errorf("expected links inside double-backtick code span and tilde fence to remain untouched, got:\n%s", migratedMRR)
	}
	migratedIdxBytes, err := os.ReadFile(filepath.Join(migDir, "metrics", "index.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(migratedIdxBytes), "[Glossary](/glossary.md)") {
		t.Errorf("expected nested index.md root link to be anchored, got:\n%s", string(migratedIdxBytes))
	}
}

func TestConceptResolvedQuery_NonAttestationIgnored(t *testing.T) {
	dir := t.TempDir()
	playbook := &bundle.Concept{
		ID:             "playbooks/deploy",
		Path:           "playbooks/deploy.md",
		HasFrontmatter: true,
		Frontmatter: bundle.Frontmatter{
			Type:  "Playbook",
			Title: "Deploy",
		},
		Body: "# Computation\n```sql\nSELECT 1;\n```\n",
	}
	if q := playbook.ResolvedQuery(dir); q != "" {
		t.Errorf("ResolvedQuery(%q) for Playbook = %q, want empty", dir, q)
	}
	if q := playbook.ResolvedQuery(""); q != "" {
		t.Errorf("ResolvedQuery(\"\") for Playbook = %q, want empty", q)
	}

	att := &bundle.Concept{
		ID:             "computations/mrr",
		Path:           "computations/mrr.md",
		HasFrontmatter: true,
		Frontmatter: bundle.Frontmatter{
			Type:  "Attested Computation",
			Title: "MRR",
		},
		Body: "# Computation\n```sql\nSELECT 42;\n```\n",
	}
	if q := att.ResolvedQuery(dir); q != "SELECT 42;" {
		t.Errorf("ResolvedQuery(%q) for Attested Computation = %q, want %q", dir, q, "SELECT 42;")
	}
}

func TestConceptType(t *testing.T) {
	var nilConcept *bundle.Concept
	if got := nilConcept.Type(); got != "" {
		t.Errorf("nil Concept.Type() = %q, want empty", got)
	}

	empty := &bundle.Concept{}
	if got := empty.Type(); got != "" {
		t.Errorf("empty Concept.Type() = %q, want empty", got)
	}

	programmatic := &bundle.Concept{
		Frontmatter: bundle.Frontmatter{
			Type: bundle.AttestedComputationType,
		},
	}
	if got := programmatic.Type(); got != bundle.AttestedComputationType {
		t.Errorf("programmatic Concept.Type() = %q, want %q", got, bundle.AttestedComputationType)
	}

	parsed := &bundle.Concept{
		HasFrontmatter: true,
		Frontmatter: bundle.Frontmatter{
			Type: "Metric",
		},
	}
	if got := parsed.Type(); got != "Metric" {
		t.Errorf("parsed Concept.Type() = %q, want %q", got, "Metric")
	}
}

func TestResolveComputation_SymlinkContainment(t *testing.T) {
	baseDir := t.TempDir()
	outsideDir := filepath.Join(baseDir, "outside")
	bundleDir := filepath.Join(baseDir, "bundle")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(bundleDir, "queries"), 0o755); err != nil {
		t.Fatal(err)
	}

	outsideSQL := filepath.Join(outsideDir, "secret.sql")
	if err := os.WriteFile(outsideSQL, []byte("SELECT 'SECRET';"), 0o644); err != nil {
		t.Fatal(err)
	}
	insideSQL := filepath.Join(bundleDir, "queries", "real.sql")
	if err := os.WriteFile(insideSQL, []byte("SELECT 42;"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := os.Symlink(outsideSQL, filepath.Join(bundleDir, "queries", "escape.sql")); err != nil {
		t.Skipf("symlinks not supported: %v", err)
	}
	if err := os.Symlink("real.sql", filepath.Join(bundleDir, "queries", "intra.sql")); err != nil {
		t.Fatal(err)
	}

	escaping := &bundle.Concept{
		ID:             "computations/escape",
		Path:           "computations/escape.md",
		HasFrontmatter: true,
		Frontmatter: bundle.Frontmatter{
			Type:        bundle.AttestedComputationType,
			Computation: "/queries/escape.sql",
		},
	}
	if _, err := escaping.ResolveComputation(bundleDir); err == nil {
		t.Fatal("expected ResolveComputation to reject escaping symlink")
	} else if strings.Contains(err.Error(), outsideDir) {
		t.Errorf("ResolveComputation error leaked outside host path: %v", err)
	}

	intra := &bundle.Concept{
		ID:             "computations/intra",
		Path:           "computations/intra.md",
		HasFrontmatter: true,
		Frontmatter: bundle.Frontmatter{
			Type:        bundle.AttestedComputationType,
			Computation: "/queries/intra.sql",
		},
	}
	got, err := intra.ResolveComputation(bundleDir)
	if err != nil {
		t.Fatalf("ResolveComputation failed on intra-bundle symlink: %v", err)
	}
	if got != "SELECT 42;" {
		t.Errorf("ResolveComputation = %q, want %q", got, "SELECT 42;")
	}
}
