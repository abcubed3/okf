// Package assembly provides tools to build a relationship graph from OKF concepts and
// assemble context starting from a specific concept, traversing relevant links within budgets.
package assembly

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"

	"github.com/abcubed3/okf/pkg/bundle"
	"go.yaml.in/yaml/v4"
)

// Direction defines the direction of graph traversal.
type Direction string

const (
	// DirectionOutbound follows links directed away from the starting concept.
	DirectionOutbound Direction = "outbound"
	// DirectionInbound follows links directed towards the starting concept.
	DirectionInbound Direction = "inbound"
	// DirectionBidirectional follows both inbound and outbound links.
	DirectionBidirectional Direction = "bidirectional"
)

// AssemblyOptions defines parameters for assembling context.
type AssemblyOptions struct {
	// MaxDepth specifies the maximum link distance to traverse from the start concept.
	MaxDepth int
	// MaxHops specifies the maximum number of superseded_by links to follow.
	MaxHops int
	// MaxTokens is the estimated token budget for the output. If exceeded, traversal stops.
	MaxTokens int
	// MaxCharacters is the character budget for the output. If exceeded, traversal stops.
	MaxCharacters int
	// Direction controls whether to follow outbound, inbound, or bidirectional links.
	Direction Direction
	// Format is the output syntax, either "xml" or "markdown".
	Format string
}

// DefaultOptions returns standard sensible options for context assembly.
func DefaultOptions() AssemblyOptions {
	return AssemblyOptions{
		MaxDepth:      2,
		MaxHops:       8,
		MaxTokens:     4000,
		MaxCharacters: 16000,
		Direction:     DirectionBidirectional,
		Format:        "xml",
	}
}

// NodeStat represents the token and character statistics for a single concept node.
type NodeStat struct {
	ID         string `json:"id"`
	Tokens     int    `json:"tokens"`
	Characters int    `json:"characters"`
}

// AssemblyResult contains the output text and token/character statistics for each node included in the context assembly.
type AssemblyResult struct {
	Context         string     `json:"context"`
	TotalTokens     int        `json:"totalTokens"`
	TotalCharacters int        `json:"totalCharacters"`
	Nodes           []NodeStat `json:"nodes"`
}

// AssembleContext traverses the concept graph from a start ID and builds a formatted context string.
// It uses BFS traversal to follow links up to MaxDepth, checking against MaxCharacters/MaxTokens budgets.
func AssembleContext(g *ConceptGraph, startID string, opts AssemblyOptions) (*AssemblyResult, error) {
	_, exists := g.Nodes[startID]
	if !exists {
		return nil, fmt.Errorf("starting concept %q not found in graph", startID)
	}

	// Queue for BFS: contains concept ID and current depth
	type queueItem struct {
		id    string
		depth int
	}

	var queue []queueItem
	queue = append(queue, queueItem{id: startID, depth: 0})
	head := 0

	visited := make(map[string]bool)
	visited[startID] = true

	var formattedTexts []string
	var nodes []NodeStat
	charCount := 0
	tokenCount := 0
	isMarkdown := strings.ToLower(opts.Format) == "markdown"

	for head < len(queue) {
		item := queue[head]
		head++

		node := g.Nodes[item.id]

		// Format concept content lazily and reuse cached output on repeated calls
		conceptContent := node.formattedContent(isMarkdown)
		conceptLen := len(conceptContent)
		conceptTokens := conceptLen / 4 // Simple heuristic: 1 token ~ 4 characters

		// Check if adding this concept exceeds budgets. If so, terminate early.
		if opts.MaxCharacters > 0 && charCount+conceptLen > opts.MaxCharacters {
			break
		}
		if opts.MaxTokens > 0 && tokenCount+conceptTokens > opts.MaxTokens {
			break
		}

		formattedTexts = append(formattedTexts, conceptContent)
		nodes = append(nodes, NodeStat{
			ID:         item.id,
			Tokens:     conceptTokens,
			Characters: conceptLen,
		})
		charCount += conceptLen
		tokenCount += conceptTokens

		// If we haven't reached max depth, enqueue neighbors
		if item.depth < opts.MaxDepth {
			var neighbors []string
			switch opts.Direction {
			case DirectionOutbound:
				neighbors = node.OutLinks
			case DirectionInbound:
				neighbors = node.InLinks
			case DirectionBidirectional:
				// Combine outbound and inbound links
				neighbors = append(neighbors, node.OutLinks...)
				neighbors = append(neighbors, node.InLinks...)
			default:
				neighbors = node.OutLinks
			}

			for _, neighborID := range neighbors {
				if !visited[neighborID] {
					visited[neighborID] = true
					queue = append(queue, queueItem{id: neighborID, depth: item.depth + 1})
				}
			}
		}
	}

	// Assemble pre-formatted texts
	var buf strings.Builder
	if !isMarkdown {
		buf.Grow(charCount + len("<context>\n</context>\n"))
		buf.WriteString("<context>\n")
	} else {
		buf.Grow(charCount)
	}

	for _, text := range formattedTexts {
		buf.WriteString(text)
	}

	if !isMarkdown {
		buf.WriteString("</context>\n")
	}

	return &AssemblyResult{
		Context:         buf.String(),
		TotalTokens:     tokenCount,
		TotalCharacters: charCount,
		Nodes:           nodes,
	}, nil
}

// frontmatterYAML lazily marshals and caches the concept's YAML frontmatter.
func (n *ConceptNode) frontmatterYAML() string {
	n.yamlOnce.Do(func() {
		fmBytes, err := yaml.Marshal(n.Concept.Frontmatter)
		if err != nil {
			n.yamlFrontmatter = fmt.Sprintf("error marshaling metadata: %v", err)
			return
		}
		n.yamlFrontmatter = string(fmBytes)
	})
	return n.yamlFrontmatter
}

// formattedContent lazily renders and caches the concept in Markdown or XML format.
func (n *ConceptNode) formattedContent(isMarkdown bool) string {
	if isMarkdown {
		n.mdOnce.Do(func() {
			n.mdCached = formatConceptMarkdown(n.Concept, n.frontmatterYAML())
		})
		return n.mdCached
	}
	n.xmlOnce.Do(func() {
		n.xmlCached = formatConceptXML(n.Concept, n.frontmatterYAML())
	})
	return n.xmlCached
}

// formatConceptMarkdown serializes a single Concept into Markdown.
func formatConceptMarkdown(c *bundle.Concept, fmStr string) string {
	var buf strings.Builder
	buf.WriteString("# Concept: ")
	buf.WriteString(c.ID)
	buf.WriteByte('\n')
	if c.Frontmatter.Type != "" {
		buf.WriteString("- **Type:** ")
		buf.WriteString(c.Frontmatter.Type)
		buf.WriteByte('\n')
	}
	if c.Frontmatter.Title != "" {
		buf.WriteString("- **Title:** ")
		buf.WriteString(c.Frontmatter.Title)
		buf.WriteByte('\n')
	}
	if c.Frontmatter.Desc != "" {
		buf.WriteString("- **Description:** ")
		buf.WriteString(c.Frontmatter.Desc)
		buf.WriteByte('\n')
	}
	buf.WriteString("\n## Metadata\n```yaml\n")
	buf.WriteString(fmStr)
	buf.WriteString("```\n\n## Body\n")
	buf.WriteString(c.Body)
	buf.WriteString("\n\n---\n")
	return buf.String()
}

// formatConceptXML serializes a single Concept into XML with direct escaping into one builder.
func formatConceptXML(c *bundle.Concept, fmStr string) string {
	var buf strings.Builder
	buf.WriteString("<concept id=")
	var quoteBuf [64]byte
	buf.Write(strconv.AppendQuote(quoteBuf[:0], c.ID))
	buf.WriteString(">\n")
	if c.Frontmatter.Type != "" {
		buf.WriteString("  <type>")
		_ = xml.EscapeText(&buf, []byte(c.Frontmatter.Type))
		buf.WriteString("</type>\n")
	}
	if c.Frontmatter.Title != "" {
		buf.WriteString("  <title>")
		_ = xml.EscapeText(&buf, []byte(c.Frontmatter.Title))
		buf.WriteString("</title>\n")
	}
	if c.Frontmatter.Desc != "" {
		buf.WriteString("  <description>")
		_ = xml.EscapeText(&buf, []byte(c.Frontmatter.Desc))
		buf.WriteString("</description>\n")
	}
	buf.WriteString("  <metadata>\n")
	// Indent metadata lines without allocating a split slice
	trimmedFM := strings.TrimSpace(fmStr)
	for {
		idx := strings.IndexByte(trimmedFM, '\n')
		buf.WriteString("    ")
		if idx < 0 {
			buf.WriteString(trimmedFM)
			buf.WriteByte('\n')
			break
		}
		buf.WriteString(trimmedFM[:idx])
		buf.WriteByte('\n')
		trimmedFM = trimmedFM[idx+1:]
	}
	buf.WriteString("  </metadata>\n")
	buf.WriteString("  <body>\n")
	_ = xml.EscapeText(&buf, []byte(c.Body))
	buf.WriteString("\n  </body>\n")
	buf.WriteString("</concept>\n")
	return buf.String()
}
