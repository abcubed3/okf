// Package ai provides AI-powered curation, synthesis, and grounded question answering for OKF bundles.
package ai

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/internal/links"
	"google.golang.org/genai"
)

// AskOptions defines settings for answering questions over an OKF bundle.
type AskOptions struct {
	// Model specifies the Gemini model (defaults to GEMINI_MODEL or "gemini-3.5-flash-lite").
	Model string
	// APIKey is the Google Gemini API Key (defaults to GEMINI_API_KEY environment variable).
	APIKey string
	// Depth is the BFS graph traversal depth (defaults to 2).
	Depth int
	// MaxChars is the character budget for assembled context (defaults to 16000 when MaxTokens is not set).
	MaxChars int
	// MaxTokens is the optional token budget for assembled context (disables default character cap when set without MaxChars).
	MaxTokens int
	// TokenEncoding is the optional tokenizer encoding ("o200k_base", "cl100k_base", or "heuristic").
	TokenEncoding string
	// SeedConcept explicitly targets a starting concept ID instead of auto-matching.
	SeedConcept string
	// Graph is an optional pre-built ConceptGraph for the bundle.
	// When nil, AskBundle builds a graph from b via assembly.BuildGraph.
	Graph *assembly.ConceptGraph
}

// AskResult contains the grounded answer and citations.
type AskResult struct {
	// Query is the user's natural language question.
	Query string
	// Answer is the synthesized, grounded answer.
	Answer string
	// SeedConcept is the primary concept node from which context was assembled.
	SeedConcept string
	// ReferencedConcepts lists all concept IDs pulled into the context graph.
	ReferencedConcepts []string
	// Attestations lists any sanctioned computation queries found in the assembled graph.
	Attestations []string
	// AssembledContext is the raw XML/Markdown context passed to the LLM.
	AssembledContext string
	// Offline reports whether the answer was assembled locally without calling Gemini.
	Offline bool
}

// ConceptMatch holds match score for seed concept discovery.
type ConceptMatch struct {
	Concept *bundle.Concept
	Score   int
}

// FindSeedConcepts scores concepts against the search query and follows up to the default superseded_by hop count.
func FindSeedConcepts(b *bundle.Bundle, query string) []*bundle.Concept {
	return findSeedConcepts(b, query, assembly.DefaultOptions().MaxHops)
}

func findSeedConcepts(b *bundle.Bundle, query string, maxHops int) []*bundle.Concept {
	if b == nil || len(b.Concepts) == 0 {
		return nil
	}

	terms := strings.Fields(strings.ToLower(query))
	if len(terms) == 0 {
		return nil
	}

	var matches []ConceptMatch

	for _, c := range b.Concepts {
		if c == nil || c.ParseError != "" {
			continue
		}
		score := 0
		idLower := strings.ToLower(c.ID)
		titleLower := strings.ToLower(c.Frontmatter.Title)
		descLower := strings.ToLower(c.Frontmatter.Desc)
		typeLower := strings.ToLower(c.Frontmatter.Type)
		resourceLower := strings.ToLower(c.Frontmatter.Resource)

		for _, term := range terms {
			// Skip very short stopwords
			if len(term) < 2 {
				continue
			}

			if strings.Contains(idLower, term) {
				score += 15
			}
			if strings.Contains(titleLower, term) {
				score += 12
			}
			for _, tag := range c.Frontmatter.Tags {
				if strings.EqualFold(tag, term) {
					score += 10
				}
			}
			if strings.Contains(descLower, term) {
				score += 6
			}
			if strings.Contains(typeLower, term) {
				score += 4
			}
			if strings.Contains(resourceLower, term) {
				score += 8
			}
		}

		if score > 0 {
			// Deprioritize deprecated concepts in favor of current knowledge (OKF v0.3 §5.4)
			if c.IsDeprecated() {
				score = max(score/4, 1)
			}
			matches = append(matches, ConceptMatch{Concept: c, Score: score})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].Score != matches[j].Score {
			return matches[i].Score > matches[j].Score
		}
		return matches[i].Concept.ID < matches[j].Concept.ID
	})

	seen := make(map[string]bool)
	results := make([]*bundle.Concept, 0, len(matches))
	for _, m := range matches {
		resolved := followSupersededBy(b, m.Concept, maxHops)
		if !seen[resolved.ID] {
			seen[resolved.ID] = true
			results = append(results, resolved)
		}
	}
	return results
}

func followSupersededBy(b *bundle.Bundle, c *bundle.Concept, maxHops int) *bundle.Concept {
	if b == nil || c == nil {
		return c
	}
	visited := map[string]bool{c.ID: true}
	curr := c
	for range maxHops {
		if !curr.IsDeprecated() {
			break
		}
		sup := strings.TrimSpace(curr.Frontmatter.SupersededBy)
		if sup == "" || links.IsSchemeURI(sup) {
			break
		}
		relSlash, escaped := links.ResolveBundlePath(b.Path, curr.Path, sup, b.OKFVersion)
		if escaped || relSlash == "" {
			break
		}
		nextID := strings.TrimSuffix(relSlash, ".md")
		if visited[nextID] {
			break
		}
		nextC, exists := b.GetConcept(nextID)
		if !exists || nextC == nil {
			break
		}
		visited[nextID] = true
		curr = nextC
	}
	return curr
}

// AskBundle executes a grounded question-answering workflow over an OKF bundle.
func AskBundle(ctx context.Context, b *bundle.Bundle, query string, opts AskOptions) (*AskResult, error) {
	if b == nil {
		return nil, fmt.Errorf("bundle cannot be nil")
	}
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, fmt.Errorf("query cannot be empty")
	}
	assemblyOpts := assembly.DefaultOptions()
	maxHops := assemblyOpts.MaxHops
	depth := opts.Depth
	if depth <= 0 {
		depth = assemblyOpts.MaxDepth
	}

	seedID := strings.TrimSpace(opts.SeedConcept)
	if seedID != "" {
		if explicitC, exists := b.GetConcept(seedID); exists && explicitC != nil {
			seedID = followSupersededBy(b, explicitC, maxHops).ID
		}
	} else {
		candidates := findSeedConcepts(b, query, maxHops)
		if len(candidates) == 0 {
			// Deterministic fallback: sort valid concept IDs and follow superseded_by
			var validIDs []string
			for id, c := range b.Concepts {
				if c != nil && c.ParseError == "" {
					validIDs = append(validIDs, id)
				}
			}
			sort.Strings(validIDs)
			if len(validIDs) > 0 {
				seedID = followSupersededBy(b, b.Concepts[validIDs[0]], maxHops).ID
			}
		} else {
			seedID = candidates[0].ID
		}
	}

	if seedID == "" {
		return nil, fmt.Errorf("no concepts found in bundle to answer query")
	}

	assemblyOpts.MaxDepth = depth
	switch {
	case opts.MaxTokens > 0 && opts.MaxChars <= 0:
		assemblyOpts.MaxTokens = opts.MaxTokens
		assemblyOpts.MaxCharacters = 0
	case opts.MaxChars > 0 && opts.MaxTokens <= 0:
		assemblyOpts.MaxCharacters = opts.MaxChars
		assemblyOpts.MaxTokens = 0
	case opts.MaxChars > 0 && opts.MaxTokens > 0:
		assemblyOpts.MaxCharacters = opts.MaxChars
		assemblyOpts.MaxTokens = opts.MaxTokens
	}
	if opts.TokenEncoding != "" {
		assemblyOpts.TokenEncoding = opts.TokenEncoding
	}

	// 1. Graph assembly
	graph := opts.Graph
	if graph == nil {
		graph = assembly.BuildGraph(b)
	}

	res, err := assembly.AssembleContext(graph, seedID, assemblyOpts)
	if err != nil {
		return nil, fmt.Errorf("failed to assemble context for concept %q: %w", seedID, err)
	}

	var referencedIDs []string
	var attestations []string
	for _, node := range res.Nodes {
		referencedIDs = append(referencedIDs, node.ID)
		if c, exists := b.Concepts[node.ID]; exists && c != nil {
			if q := c.ResolvedQuery(b.Path); q != "" {
				attestations = append(attestations, q)
			}
		}
	}

	// 2. Resolve API key & Model
	apiKey := opts.APIKey
	if apiKey == "" {
		apiKey = os.Getenv("GEMINI_API_KEY")
	}

	modelName := opts.Model
	if modelName == "" {
		modelName = os.Getenv("GEMINI_MODEL")
	}
	if modelName == "" {
		modelName = "gemini-3.5-flash-lite"
	}

	// If no API key is provided, return grounded offline assembly result
	if apiKey == "" {
		var offlineAns strings.Builder
		offlineAns.WriteString(fmt.Sprintf("### Grounded Context for: %q\n\n", query))
		offlineAns.WriteString(fmt.Sprintf("*Primary Entry Concept:* `%s`\n", seedID))
		offlineAns.WriteString(fmt.Sprintf("*Referenced Concepts:* `%s`\n", strings.Join(referencedIDs, "`, `")))

		if len(attestations) > 0 {
			offlineAns.WriteString("\n#### 📐 Sanctioned Computation Query (Attested):\n```sql\n")
			offlineAns.WriteString(strings.TrimSpace(attestations[0]))
			offlineAns.WriteString("\n```\n")
		}

		return &AskResult{
			Query:              query,
			Answer:             offlineAns.String(),
			SeedConcept:        seedID,
			ReferencedConcepts: referencedIDs,
			Attestations:       attestations,
			AssembledContext:   res.Context,
			Offline:            true,
		}, nil
	}

	// 3. Generative AI Answer Synthesis via Gemini
	client, err := genai.NewClient(ctx, &genai.ClientConfig{
		APIKey:  apiKey,
		Backend: genai.BackendGeminiAPI,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create Gemini client: %w", err)
	}

	prompt := fmt.Sprintf(`You are an authoritative AI Knowledge Steward answering questions about an organization's data, metrics, database schemas, and playbooks.
You must answer STRICTLY based on the provided Open Knowledge Format (OKF) graph context below.

CRITICAL RULES:
1. ONLY make claims backed by the concepts in the assembled context. Do NOT invent columns, table names, or business logic.
2. If an attested query (SQL computation) exists in the context for this metric or calculation, YOU MUST provide the verbatim query and identify the attester and target engine.
3. Cite the exact concept IDs (e.g. [metrics/mrr]) you relied upon.
4. Mention the trust status and freshness (e.g., whether it is verified by a human or stale).
5. If the context does not contain enough information to answer, state clearly what is missing.

USER QUESTION: %s

ASSEMBLED OKF CONTEXT:
%s
`, query, res.Context)

	resp, err := client.Models.GenerateContent(ctx, modelName, genai.Text(prompt), nil)
	if err != nil {
		return nil, fmt.Errorf("failed to generate answer from Gemini: %w", err)
	}

	if resp == nil || len(resp.Candidates) == 0 || resp.Candidates[0].Content == nil || len(resp.Candidates[0].Content.Parts) == 0 {
		return nil, fmt.Errorf("empty response received from Gemini")
	}

	var answerText strings.Builder
	for _, part := range resp.Candidates[0].Content.Parts {
		if part != nil && !part.Thought && part.Text != "" {
			answerText.WriteString(part.Text)
		}
	}

	return &AskResult{
		Query:              query,
		Answer:             answerText.String(),
		SeedConcept:        seedID,
		ReferencedConcepts: referencedIDs,
		Attestations:       attestations,
		AssembledContext:   res.Context,
	}, nil
}
