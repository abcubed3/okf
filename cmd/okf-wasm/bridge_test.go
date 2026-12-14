package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
)

const sampleMRRConcept = `---
type: "Metric"
title: "Monthly Recurring Revenue (MRR)"
description: "Normalized monthly subscription revenue from active accounts."
resource: "analytics.mrr_daily"
tags: [finance, revenue, kpi]
status: "stable"
stale_after: "2027-01-01T00:00:00Z"

sources:
  - id: "stripe-docs"
    resource: "https://stripe.com/docs/billing/subscriptions"
    title: "Stripe Subscription Lifecycle Specs"

generated:
  by: "okf-harvester/v0.3"
  at: "2026-08-01T12:00:00Z"

verified:
  - by: "human:lead-data-architect@company.com"
    at: "2026-08-01T12:15:00Z"
---

# Monthly Recurring Revenue (MRR)

MRR measures predictable subscription revenue.[^stripe-docs]
Calculated via [MRR Query](/attestations/mrr_query.md) from [Subscriptions](/tables/subscriptions.md).

` + "```markdown\n[ignored](/tables/ignored.md)\n```" + `

[^stripe-docs]: Stripe Subscription Lifecycle Specs
`

func TestProcessRequestCLIParity(t *testing.T) {
	encodings := []string{
		assembly.EncodingO200kBase,
		assembly.EncodingCl100kBase,
		assembly.EncodingHeuristic,
	}

	for _, enc := range encodings {
		t.Run(enc, func(t *testing.T) {
			resp := ProcessRequest(ParseRequest{
				Content:  sampleMRRConcept,
				Encoding: enc,
			})
			if !resp.OK {
				t.Fatalf("expected OK=true, got diagnostics: %+v", resp.Diagnostics)
			}
			if resp.Encoding != enc {
				t.Fatalf("expected encoding %q, got %q", enc, resp.Encoding)
			}
			if resp.ConceptID != "metrics/monthly_recurring_revenue_mrr" {
				t.Fatalf("unexpected conceptId: %q", resp.ConceptID)
			}
			if resp.TrustTier != bundle.TrustTierHumanReviewed {
				t.Fatalf("expected trustTier %q, got %q", bundle.TrustTierHumanReviewed, resp.TrustTier)
			}

			// Verify 100% parity with pkg/parser + pkg/assembly.AssembleContext.
			concept, err := parser.ParseConceptReader(strings.NewReader(sampleMRRConcept), resp.ConceptID+".md", resp.ConceptID)
			if err != nil {
				t.Fatalf("ParseConceptReader failed: %v", err)
			}
			b := &bundle.Bundle{
				OKFVersion: "0.3",
				Concepts:   map[string]*bundle.Concept{resp.ConceptID: concept},
			}
			g := assembly.BuildGraph(b)

			for _, format := range []string{"xml", "markdown"} {
				res, err := assembly.AssembleContext(g, resp.ConceptID, assembly.AssemblyOptions{
					MaxDepth:      0,
					MaxTokens:     0,
					MaxCharacters: 0,
					Direction:     assembly.DirectionOutbound,
					Format:        format,
					TokenEncoding: enc,
				})
				if err != nil {
					t.Fatalf("AssembleContext(%s, %s) failed: %v", format, enc, err)
				}
				if format == "xml" {
					if resp.Formats.XML != res.Context {
						t.Fatalf("XML output drifted from CLI AssembleContext")
					}
					if resp.Tokens.XMLTotal != res.TotalTokens {
						t.Fatalf("XML tokens drifted: got %d, want %d", resp.Tokens.XMLTotal, res.TotalTokens)
					}
				} else {
					if resp.Formats.Markdown != res.Context {
						t.Fatalf("Markdown output drifted from CLI AssembleContext")
					}
					if resp.Tokens.MarkdownTotal != res.TotalTokens {
						t.Fatalf("Markdown tokens drifted: got %d, want %d", resp.Tokens.MarkdownTotal, res.TotalTokens)
					}
				}
			}

			// Verify links ignore fenced code blocks.
			if len(resp.GraphLinks) != 2 {
				t.Fatalf("expected 2 graph links (ignoring fenced code block), got %v", resp.GraphLinks)
			}
		})
	}
}

func TestProcessRequestDiagnosticsAndLineNumbers(t *testing.T) {
	t.Run("yaml syntax error line number adjusted for fence", func(t *testing.T) {
		badYAML := "---\ntype: \"Metric\"\ntitle: \"MRR\"\n  bad_indent: true\n---\nBody\n"
		resp := ProcessRequest(ParseRequest{Content: badYAML, Encoding: assembly.EncodingHeuristic})
		if resp.OK {
			t.Fatalf("expected OK=false for invalid YAML")
		}
		if len(resp.Diagnostics) == 0 {
			t.Fatalf("expected diagnostic for invalid YAML")
		}
		d := resp.Diagnostics[0]
		if d.Severity != "error" {
			t.Fatalf("expected severity error, got %q", d.Severity)
		}
		if d.Line != 4 {
			t.Fatalf("expected line 4 (adjusted for opening ---), got %d (msg=%q)", d.Line, d.Message)
		}
		if d.Hint == "" {
			t.Fatalf("expected non-empty remediation hint")
		}
	})

	t.Run("missing type field", func(t *testing.T) {
		noType := "---\ntitle: \"Missing Type\"\ndescription: \"Desc\"\n---\nBody\n"
		resp := ProcessRequest(ParseRequest{Content: noType, Encoding: assembly.EncodingHeuristic})
		if resp.OK {
			t.Fatalf("expected OK=false when type is missing")
		}
		found := false
		for _, d := range resp.Diagnostics {
			if d.Field == "type" && d.Severity == "error" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected error diagnostic for missing type, got %+v", resp.Diagnostics)
		}
	})

	t.Run("invalid RFC3339 timestamp", func(t *testing.T) {
		badTS := "---\ntype: \"Metric\"\ntitle: \"MRR\"\ndescription: \"Desc\"\nstale_after: \"not-a-timestamp\"\n---\nBody\n"
		resp := ProcessRequest(ParseRequest{Content: badTS, Encoding: assembly.EncodingHeuristic})
		if resp.OK {
			t.Fatalf("expected OK=false for invalid timestamp")
		}
		found := false
		for _, d := range resp.Diagnostics {
			if d.Field == "stale_after" && d.Line == 5 && d.Severity == "error" {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected error diagnostic on line 5 for stale_after, got %+v", resp.Diagnostics)
		}
	})

	t.Run("input size limit enforced", func(t *testing.T) {
		huge := strings.Repeat("a", MaxInputBytes+1)
		resp := ProcessRequest(ParseRequest{Content: huge, Encoding: assembly.EncodingHeuristic})
		if resp.OK {
			t.Fatalf("expected OK=false for oversized input")
		}
		if len(resp.Diagnostics) == 0 || !strings.Contains(resp.Diagnostics[0].Message, "256 KB") {
			t.Fatalf("expected 256 KB limit diagnostic, got %+v", resp.Diagnostics)
		}
	})

	t.Run("ProcessRequestJSON roundtrip", func(t *testing.T) {
		reqBytes, _ := json.Marshal(ParseRequest{Content: sampleMRRConcept, Encoding: assembly.EncodingO200kBase})
		out := ProcessRequestJSON(string(reqBytes))
		var parsed ParseResponse
		if err := json.Unmarshal([]byte(out), &parsed); err != nil {
			t.Fatalf("invalid JSON response: %v", err)
		}
		if !parsed.OK || parsed.Tokens.Frontmatter <= 0 || parsed.Tokens.Body <= 0 {
			t.Fatalf("unexpected response: %+v", parsed)
		}
	})
}
