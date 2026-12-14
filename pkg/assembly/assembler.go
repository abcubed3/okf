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

const (
	xmlOpenWrapper  = "<context>\n"
	xmlCloseWrapper = "</context>\n"
)

// AssemblyOptions defines parameters for assembling context.
type AssemblyOptions struct {
	// MaxDepth specifies the maximum link distance to traverse from the start concept.
	MaxDepth int
	// MaxHops specifies the maximum number of superseded_by links to follow.
	MaxHops int
	// MaxTokens is the token budget for the output. If exceeded, traversal stops.
	MaxTokens int
	// MaxCharacters is the character budget for the output. If exceeded, traversal stops.
	MaxCharacters int
	// Direction controls whether to follow outbound, inbound, or bidirectional links.
	Direction Direction
	// Format is the output syntax, either "xml" or "markdown".
	Format string
	// TokenEncoding selects a built-in tokenizer encoding ("o200k_base", "cl100k_base", or "heuristic").
	// Empty defaults to "o200k_base". Ignored when TokenCounter is non-nil.
	TokenEncoding string
	// TokenCounter optionally injects a custom token counter implementation.
	// When non-nil, it takes precedence over TokenEncoding.
	TokenCounter TokenCounter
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
		TokenEncoding: DefaultTokenEncoding,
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
	Context          string     `json:"context"`
	TotalTokens      int        `json:"totalTokens"`
	TotalCharacters  int        `json:"totalCharacters"`
	Encoding         string     `json:"encoding"`
	Nodes            []NodeStat `json:"nodes"`
	Truncated        bool       `json:"truncated,omitempty"`
	TruncationReason string     `json:"truncationReason,omitempty"`
	OmittedNodes     []string   `json:"omittedNodes,omitempty"`
}

// AssembleContext traverses the concept graph from a start ID and builds a formatted context string.
// It uses BFS traversal to follow links up to MaxDepth, checking against MaxCharacters/MaxTokens budgets.
func AssembleContext(g *ConceptGraph, startID string, opts AssemblyOptions) (*AssemblyResult, error) {
	return AssembleContextMulti(g, []string{startID}, opts)
}

// AssembleContextMulti traverses the concept graph starting from one or more seed concept IDs
// in input order (at depth 0, deduplicated) and builds a formatted context string within budgets.
func AssembleContextMulti(g *ConceptGraph, startIDs []string, opts AssemblyOptions) (*AssemblyResult, error) {
	if len(startIDs) == 0 {
		return nil, fmt.Errorf("at least one starting concept ID is required")
	}
	for _, id := range startIDs {
		if _, exists := g.Nodes[id]; !exists {
			return nil, fmt.Errorf("starting concept %q not found in graph", id)
		}
	}

	var counter TokenCounter
	cacheTokensOnNode := false
	if opts.TokenCounter != nil {
		counter = opts.TokenCounter
	} else {
		var err error
		counter, err = NewTokenCounter(opts.TokenEncoding)
		if err != nil {
			return nil, err
		}
		_, isBPE := counter.(*bpeTokenCounter)
		cacheTokensOnNode = isBPE
	}
	encodingName := counter.Encoding()

	isMarkdown := strings.ToLower(opts.Format) == "markdown"
	wrapperTokens := 0
	if !isMarkdown {
		var err error
		if bpe, ok := counter.(*bpeTokenCounter); ok {
			wrapperTokens, err = bpe.cachedXMLWrapperTokens()
		} else {
			var openToks, closeToks int
			openToks, err = counter.Count(xmlOpenWrapper)
			if err == nil {
				closeToks, err = counter.Count(xmlCloseWrapper)
				wrapperTokens = openToks + closeToks
			}
		}
		if err != nil {
			return nil, fmt.Errorf("failed to count XML wrapper tokens: %w", err)
		}
		if opts.MaxTokens > 0 && wrapperTokens > opts.MaxTokens {
			omitted := make([]string, 0, len(startIDs))
			seen := make(map[string]bool, len(startIDs))
			for _, id := range startIDs {
				if !seen[id] {
					seen[id] = true
					omitted = append(omitted, id)
				}
			}
			return &AssemblyResult{
				Context:          "",
				TotalTokens:      0,
				TotalCharacters:  0,
				Encoding:         encodingName,
				Nodes:            nil,
				Truncated:        true,
				TruncationReason: "max_tokens",
				OmittedNodes:     omitted,
			}, nil
		}
	}

	// Queue for BFS: contains concept ID and current depth
	type queueItem struct {
		id    string
		depth int
	}

	queue := make([]queueItem, 0, len(startIDs))
	visited := make(map[string]bool, len(startIDs))
	for _, id := range startIDs {
		if !visited[id] {
			visited[id] = true
			queue = append(queue, queueItem{id: id, depth: 0})
		}
	}
	head := 0

	var formattedTexts []string
	var nodes []NodeStat
	charCount := 0
	tokenCount := wrapperTokens
	truncated := false
	truncationReason := ""
	var omittedNodes []string

	for head < len(queue) {
		item := queue[head]
		head++

		node := g.Nodes[item.id]

		// Format concept content lazily and reuse cached output on repeated calls
		conceptContent := node.formattedContent(isMarkdown)
		conceptLen := len(conceptContent)
		conceptTokens, err := node.countTokens(isMarkdown, conceptContent, counter, cacheTokensOnNode)
		if err != nil {
			return nil, fmt.Errorf("failed to count tokens for concept %q: %w", item.id, err)
		}

		// Check if adding this concept exceeds budgets. If so, terminate early.
		if opts.MaxCharacters > 0 && charCount+conceptLen > opts.MaxCharacters {
			truncated = true
			truncationReason = "max_chars"
		} else if opts.MaxTokens > 0 && tokenCount+conceptTokens > opts.MaxTokens {
			truncated = true
			truncationReason = "max_tokens"
		}
		if truncated {
			remaining := len(queue) - (head - 1)
			omittedNodes = make([]string, 0, remaining)
			for i := head - 1; i < len(queue); i++ {
				omittedNodes = append(omittedNodes, queue[i].id)
			}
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
		buf.Grow(charCount + len(xmlOpenWrapper) + len(xmlCloseWrapper))
		buf.WriteString(xmlOpenWrapper)
	} else {
		buf.Grow(charCount)
	}

	for _, text := range formattedTexts {
		buf.WriteString(text)
	}

	if !isMarkdown {
		buf.WriteString(xmlCloseWrapper)
	}

	return &AssemblyResult{
		Context:          buf.String(),
		TotalTokens:      tokenCount,
		TotalCharacters:  charCount,
		Encoding:         encodingName,
		Nodes:            nodes,
		Truncated:        truncated,
		TruncationReason: truncationReason,
		OmittedNodes:     omittedNodes,
	}, nil
}

// countTokens returns the token count for formatted concept content, caching results
// on the ConceptNode for built-in BPE encodings so warm graph traversals avoid re-tokenizing.
func (n *ConceptNode) countTokens(isMarkdown bool, content string, counter TokenCounter, useCache bool) (int, error) {
	if !useCache {
		return counter.Count(content)
	}
	enc := counter.Encoding()

	n.tokenCacheMu.RLock()
	var cached int
	var ok bool
	if isMarkdown {
		cached, ok = n.mdTokens[enc]
	} else {
		cached, ok = n.xmlTokens[enc]
	}
	n.tokenCacheMu.RUnlock()
	if ok {
		return cached, nil
	}

	toks, err := counter.Count(content)
	if err != nil {
		return 0, err
	}

	n.tokenCacheMu.Lock()
	if isMarkdown {
		if n.mdTokens == nil {
			n.mdTokens = make(map[string]int, 2)
		}
		n.mdTokens[enc] = toks
	} else {
		if n.xmlTokens == nil {
			n.xmlTokens = make(map[string]int, 2)
		}
		n.xmlTokens[enc] = toks
	}
	n.tokenCacheMu.Unlock()
	return toks, nil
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
