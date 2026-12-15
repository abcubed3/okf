package main

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/assembly"
	"github.com/abcubed3/okf/pkg/bundle"
	"github.com/abcubed3/okf/pkg/parser"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
)

const (
	// MaxInputBytes caps playground editor input at 256 KB to prevent browser memory spikes.
	MaxInputBytes = 256 * 1024
	// DefaultMaxTokens matches okf assemble default token budget.
	DefaultMaxTokens = 4000
	// BridgeVersion identifies the WASM bridge contract version.
	BridgeVersion = "0.3.0"
)

var (
	yamlRangeLineRe   = regexp.MustCompile(`L\d+\.C\d+-L(\d+)\.C\d+`)
	yamlSingleLineRe  = regexp.MustCompile(`\bL(\d+)\.C\d+`)
	yamlLineRe        = regexp.MustCompile(`line\s+(\d+)`)
	nonAlnumRe        = regexp.MustCompile(`[^a-z0-9]+`)
	goldmarkExtractor = goldmark.New(goldmark.WithExtensions(extension.GFM, extension.Footnote))
)

// ParseRequest is the JSON payload sent from the browser playground worker.
type ParseRequest struct {
	Content   string `json:"content"`
	Encoding  string `json:"encoding"`
	ConceptID string `json:"conceptId,omitempty"`
	MaxTokens int    `json:"maxTokens,omitempty"`
}

// Diagnostic represents a structured parse or OKF v0.3 schema diagnostic with an exact line number.
type Diagnostic struct {
	Severity string `json:"severity"` // "error" or "warning"
	Line     int    `json:"line,omitempty"`
	Field    string `json:"field,omitempty"`
	Message  string `json:"message"`
	Hint     string `json:"hint,omitempty"`
}

// TokenStats reports exact token counts for raw sections and assembled formats.
type TokenStats struct {
	Frontmatter   int    `json:"frontmatter"`
	Body          int    `json:"body"`
	RawTotal      int    `json:"rawTotal"`
	XMLTotal      int    `json:"xmlTotal"`
	MarkdownTotal int    `json:"markdownTotal"`
	MaxTokens     int    `json:"maxTokens"`
	Encoding      string `json:"encoding"`
}

// AssembledFormats contains the exact CLI-parity assembled XML and Markdown outputs.
type AssembledFormats struct {
	XML      string `json:"xml"`
	Markdown string `json:"markdown"`
}

// ParseResponse is the JSON result returned to the browser playground worker.
type ParseResponse struct {
	OK                      bool             `json:"ok"`
	Engine                  string           `json:"engine"`
	Encoding                string           `json:"encoding"`
	ConceptID               string           `json:"conceptId"`
	Version                 string           `json:"version"`
	Type                    string           `json:"type"`
	Title                   string           `json:"title"`
	Description             string           `json:"description"`
	Status                  string           `json:"status"`
	SupersededBy            string           `json:"supersededBy,omitempty"`
	StaleAfter              string           `json:"staleAfter,omitempty"`
	IsStale                 bool             `json:"isStale"`
	TrustTier               string           `json:"trustTier"`
	PrimaryVerifier         string           `json:"primaryVerifier,omitempty"`
	CurrentVerifiers        []string         `json:"currentVerifiers,omitempty"`
	HasOutdatedVerification bool             `json:"hasOutdatedVerification"`
	Resource                string           `json:"resource,omitempty"`
	Runtime                 string           `json:"runtime,omitempty"`
	Tags                    []string         `json:"tags"`
	Sources                 []string         `json:"sources"`
	GraphLinks              []string         `json:"graphLinks"`
	Body                    string           `json:"body"`
	HasFrontmatter          bool             `json:"hasFrontmatter"`
	Tokens                  TokenStats       `json:"tokens"`
	Formats                 AssembledFormats `json:"formats"`
	Diagnostics             []Diagnostic     `json:"diagnostics"`
}

// ProcessRequestJSON parses a JSON-encoded ParseRequest and returns a JSON-encoded ParseResponse.
func ProcessRequestJSON(reqJSON string) string {
	var req ParseRequest
	if err := json.Unmarshal([]byte(reqJSON), &req); err != nil {
		resp := ParseResponse{
			OK:     false,
			Engine: "wasm",
			Diagnostics: []Diagnostic{{
				Severity: "error",
				Line:     1,
				Message:  fmt.Sprintf("invalid bridge request JSON: %v", err),
				Hint:     "Check that the playground worker sends a valid JSON ParseRequest payload.",
			}},
		}
		return marshalResponse(resp)
	}
	return marshalResponse(ProcessRequest(req))
}

func marshalResponse(resp ParseResponse) string {
	b, err := json.Marshal(resp)
	if err != nil {
		return fmt.Sprintf(`{"ok":false,"engine":"wasm","diagnostics":[{"severity":"error","message":%q}]}`, err.Error())
	}
	return string(b)
}

// ProcessRequest runs ParseConceptReader, NewTokenCounter, OKF v0.3 diagnostics, and single-concept XML/Markdown assembly.
func ProcessRequest(req ParseRequest) ParseResponse {
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultMaxTokens
	}

	encoding := strings.TrimSpace(req.Encoding)
	if encoding == "" {
		encoding = assembly.DefaultTokenEncoding
	}

	resp := ParseResponse{
		Engine:      "wasm",
		Encoding:    encoding,
		Tags:        []string{},
		Sources:     []string{},
		GraphLinks:  []string{},
		Diagnostics: []Diagnostic{},
		Tokens: TokenStats{
			MaxTokens: maxTokens,
			Encoding:  encoding,
		},
	}

	if len(req.Content) > MaxInputBytes {
		resp.Diagnostics = append(resp.Diagnostics, Diagnostic{
			Severity: "error",
			Line:     1,
			Message:  fmt.Sprintf("input size %d bytes exceeds the %d-byte (256 KB) playground limit", len(req.Content), MaxInputBytes),
			Hint:     "Trim the document below 256 KB or inspect large bundles locally with the okf CLI.",
		})
		return resp
	}

	counter, err := assembly.NewTokenCounter(encoding)
	if err != nil {
		resp.Diagnostics = append(resp.Diagnostics, Diagnostic{
			Severity: "error",
			Line:     1,
			Field:    "encoding",
			Message:  err.Error(),
			Hint:     "Choose o200k_base, cl100k_base, or heuristic.",
		})
		return resp
	}
	resp.Encoding = counter.Encoding()
	resp.Tokens.Encoding = counter.Encoding()

	// Extract raw frontmatter and body slices for per-section token counting and line lookup.
	fmRaw, bodyRaw, fmCloseLine := splitFrontmatterRaw(req.Content)
	if fmRaw != "" {
		if n, cErr := counter.Count(fmRaw); cErr == nil {
			resp.Tokens.Frontmatter = n
		}
	}
	if bodyRaw != "" {
		if n, cErr := counter.Count(bodyRaw); cErr == nil {
			resp.Tokens.Body = n
		}
	}
	if n, cErr := counter.Count(req.Content); cErr == nil {
		resp.Tokens.RawTotal = n
	}

	concept, parseErr := parser.ParseConceptReader(strings.NewReader(req.Content), "playground.md", "concepts/playground")
	if parseErr != nil {
		line, hint := classifyParseError(parseErr, req.Content)
		resp.Diagnostics = append(resp.Diagnostics, Diagnostic{
			Severity: "error",
			Line:     line,
			Message:  parseErr.Error(),
			Hint:     hint,
		})
		if concept != nil {
			resp.HasFrontmatter = concept.HasFrontmatter
			resp.Body = strings.TrimLeft(concept.Body, "\r\n")
		}
		return resp
	}

	if concept == nil || !concept.HasFrontmatter {
		resp.Diagnostics = append(resp.Diagnostics, Diagnostic{
			Severity: "error",
			Line:     1,
			Message:  "missing YAML frontmatter block enclosed in '---' fences",
			Hint:     "Start line 1 with '---', add frontmatter fields including 'type', and close with '---'.",
		})
		if concept != nil {
			resp.Body = strings.TrimLeft(concept.Body, "\r\n")
		}
		return resp
	}

	resp.HasFrontmatter = true
	resp.Body = strings.TrimLeft(concept.Body, "\r\n")

	fm := concept.Frontmatter
	conceptID := strings.TrimSpace(req.ConceptID)
	if conceptID == "" {
		conceptID = inferConceptID(fm.Type, fm.Title)
	}
	concept.ID = conceptID
	concept.Path = conceptID + ".md"
	resp.ConceptID = conceptID

	// Validate OKF v0.3 schema, trust, and freshness signals with exact line numbers.
	diags := validateSingleConcept(concept, fmRaw, fmCloseLine)
	resp.Diagnostics = append(resp.Diagnostics, diags...)

	hasHardError := false
	for _, d := range resp.Diagnostics {
		if d.Severity == "error" {
			hasHardError = true
			break
		}
	}

	// Populate summary metadata fields.
	rawVer := strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(fm.OKFVersion), "v"), "V")
	if rawVer == "" {
		rawVer = "0.3"
	}
	resp.Version = "v" + rawVer
	resp.Type = fm.Type
	resp.Title = fm.Title
	resp.Description = fm.Desc
	if fm.Status != "" {
		resp.Status = string(fm.Status)
	} else {
		resp.Status = string(bundle.ConceptLifecycleStable)
	}
	resp.SupersededBy = fm.SupersededBy
	resp.StaleAfter = fm.StaleAfter
	resp.IsStale = concept.IsStale(time.Now())
	resp.TrustTier = concept.TrustTier()
	resp.PrimaryVerifier = concept.PrimaryVerifier()
	resp.HasOutdatedVerification = concept.HasOutdatedVerifications()
	for _, v := range concept.CurrentVerifications() {
		if by := strings.TrimSpace(v.By); by != "" {
			resp.CurrentVerifiers = append(resp.CurrentVerifiers, by)
		}
	}
	resp.Resource = fm.Resource
	resp.Runtime = fm.Runtime

	if len(fm.Tags) > 0 {
		resp.Tags = append(resp.Tags, fm.Tags...)
	}
	for _, src := range fm.Sources {
		if res := strings.TrimSpace(src.Resource); res != "" {
			resp.Sources = append(resp.Sources, res)
		}
	}
	resp.GraphLinks = extractMarkdownLinks(concept.Body)

	// Recompute exact body tokens using the parsed body if available.
	if concept.Body != "" {
		if n, cErr := counter.Count(concept.Body); cErr == nil {
			resp.Tokens.Body = n
		}
	}

	// Assemble single-concept XML and Markdown via pkg/assembly for 100% CLI parity.
	if strings.TrimSpace(fm.Type) != "" {
		b := &bundle.Bundle{
			OKFVersion: rawVer,
			Concepts: map[string]*bundle.Concept{
				conceptID: concept,
			},
		}
		g := assembly.BuildGraph(b)

		xmlOpts := assembly.AssemblyOptions{
			MaxDepth:      0,
			MaxTokens:     0,
			MaxCharacters: 0,
			Direction:     assembly.DirectionOutbound,
			Format:        "xml",
			TokenCounter:  counter,
		}
		if xmlRes, aErr := assembly.AssembleContext(g, conceptID, xmlOpts); aErr == nil && xmlRes != nil {
			resp.Formats.XML = xmlRes.Context
			resp.Tokens.XMLTotal = xmlRes.TotalTokens
		}

		mdOpts := assembly.AssemblyOptions{
			MaxDepth:      0,
			MaxTokens:     0,
			MaxCharacters: 0,
			Direction:     assembly.DirectionOutbound,
			Format:        "markdown",
			TokenCounter:  counter,
		}
		if mdRes, aErr := assembly.AssembleContext(g, conceptID, mdOpts); aErr == nil && mdRes != nil {
			resp.Formats.Markdown = mdRes.Context
			resp.Tokens.MarkdownTotal = mdRes.TotalTokens
		}
	}

	resp.OK = !hasHardError
	return resp
}

// splitFrontmatterRaw splits the raw frontmatter (without --- fences) and body for token counting and line lookup.
func splitFrontmatterRaw(content string) (fmRaw string, bodyRaw string, closeLine int) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 {
		return "", content, 0
	}
	first := strings.TrimRight(strings.TrimPrefix(lines[0], "\uFEFF"), " \t\r")
	if first != "---" {
		return "", content, 0
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t\r") == "---" {
			fmRaw = strings.Join(lines[1:i], "\n")
			if i+1 < len(lines) {
				bodyRaw = strings.Join(lines[i+1:], "\n")
			}
			return fmRaw, bodyRaw, i + 1
		}
	}
	return strings.Join(lines[1:], "\n"), "", 0
}

// findFrontmatterKeyLine returns the 1-indexed document line number for a YAML frontmatter key.
func findFrontmatterKeyLine(fmRaw, key string) int {
	if fmRaw == "" {
		return 2
	}
	lines := strings.Split(fmRaw, "\n")
	prefix := key + ":"
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, prefix) {
			// +2: 1 for opening "---" line, 1 for 1-based indexing
			return i + 2
		}
	}
	return 2
}

func classifyParseError(err error, content string) (int, string) {
	msg := err.Error()
	if strings.Contains(msg, "unclosed frontmatter") {
		lines := strings.Split(content, "\n")
		return len(lines), "Add a closing '---' line after your YAML frontmatter block."
	}

	line := 2
	switch {
	case yamlRangeLineRe.MatchString(msg):
		if m := yamlRangeLineRe.FindStringSubmatch(msg); len(m) == 2 {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil && n > 0 {
				line = n + 1
			}
		}
	case yamlSingleLineRe.MatchString(msg):
		if m := yamlSingleLineRe.FindStringSubmatch(msg); len(m) == 2 {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil && n > 0 {
				line = n + 1
			}
		}
	case yamlLineRe.MatchString(msg):
		if m := yamlLineRe.FindStringSubmatch(msg); len(m) == 2 {
			if n, convErr := strconv.Atoi(m[1]); convErr == nil && n > 0 {
				// yaml.Load parses the slice after line 1 ("---"), so add 1 for the opening fence.
				line = n + 1
			}
		}
	}

	lower := strings.ToLower(msg)
	switch {
	case strings.Contains(lower, "tab") || strings.Contains(lower, "indent") || strings.Contains(lower, "mapping values"):
		return line, "Use spaces (not tabs) for YAML indentation, and quote values that contain ':'."
	case strings.Contains(lower, "did not find expected") || strings.Contains(lower, "found unexpected"):
		return line, "Check quotes, brackets, and list dashes ('- ') near this line in YAML frontmatter."
	case strings.Contains(lower, "cannot unmarshal"):
		return line, "Verify the field's YAML type matches OKF v0.3 schema (e.g. tags: [a, b], verified: [{by, at}])."
	default:
		return line, "Fix the YAML syntax error in frontmatter on this line."
	}
}

func validateSingleConcept(c *bundle.Concept, fmRaw string, fmCloseLine int) []Diagnostic {
	var diags []Diagnostic
	fm := c.Frontmatter

	if strings.TrimSpace(fm.Type) == "" {
		line := 2
		if fmCloseLine > 0 && fmCloseLine <= 2 {
			line = fmCloseLine
		}
		diags = append(diags, Diagnostic{
			Severity: "error",
			Line:     line,
			Field:    "type",
			Message:  "missing or empty 'type' field in frontmatter (concept skipped in OKF v0.3)",
			Hint:     "Add a non-empty 'type' field, e.g. type: \"Metric\", \"PostgreSQL Table\", or \"Attested Computation\".",
		})
	}

	if strings.TrimSpace(fm.Title) == "" {
		diags = append(diags, Diagnostic{
			Severity: "warning",
			Line:     findFrontmatterKeyLine(fmRaw, "title"),
			Field:    "title",
			Message:  "missing recommended 'title' field",
			Hint:     "Add a human-readable title in frontmatter.",
		})
	}
	if strings.TrimSpace(fm.Desc) == "" {
		diags = append(diags, Diagnostic{
			Severity: "warning",
			Line:     findFrontmatterKeyLine(fmRaw, "description"),
			Field:    "description",
			Message:  "missing recommended 'description' field",
			Hint:     "Add a concise description summarizing the concept's purpose.",
		})
	}

	// Lifecycle status & superseded_by (§5.4)
	if fm.Status != "" {
		st := bundle.ConceptLifecycleStatus(strings.ToLower(strings.TrimSpace(string(fm.Status))))
		switch st {
		case bundle.ConceptLifecycleDraft, bundle.ConceptLifecycleStable:
		case bundle.ConceptLifecycleDeprecated:
			msg := "concept is marked as deprecated"
			if strings.TrimSpace(fm.SupersededBy) != "" {
				msg = fmt.Sprintf("concept is marked as deprecated (superseded by '%s')", strings.TrimSpace(fm.SupersededBy))
			}
			diags = append(diags, Diagnostic{
				Severity: "warning",
				Line:     findFrontmatterKeyLine(fmRaw, "status"),
				Field:    "status",
				Message:  msg,
			})
		default:
			diags = append(diags, Diagnostic{
				Severity: "warning",
				Line:     findFrontmatterKeyLine(fmRaw, "status"),
				Field:    "status",
				Message:  fmt.Sprintf("unrecognized lifecycle status '%s' (expected draft, stable, or deprecated)", fm.Status),
				Hint:     "Set status to 'stable', 'draft', or 'deprecated'.",
			})
		}
	}

	if strings.TrimSpace(fm.SupersededBy) != "" && !c.IsDeprecated() {
		diags = append(diags, Diagnostic{
			Severity: "warning",
			Line:     findFrontmatterKeyLine(fmRaw, "superseded_by"),
			Field:    "superseded_by",
			Message:  "'superseded_by' is set on a non-deprecated concept",
			Hint:     "Set status: \"deprecated\" when specifying superseded_by.",
		})
	}

	// Timestamp checks (§5.2, §5.5)
	if fm.StaleAfter != "" {
		if d := checkTimestamp("stale_after", fm.StaleAfter, findFrontmatterKeyLine(fmRaw, "stale_after")); d != nil {
			diags = append(diags, *d)
		} else if c.IsStale(time.Now()) {
			diags = append(diags, Diagnostic{
				Severity: "warning",
				Line:     findFrontmatterKeyLine(fmRaw, "stale_after"),
				Field:    "stale_after",
				Message:  fmt.Sprintf("concept is stale (stale_after '%s' has passed)", strings.TrimSpace(fm.StaleAfter)),
				Hint:     "Re-verify the concept and update stale_after to a future RFC3339 timestamp.",
			})
		}
	}

	if fm.Generated != nil && fm.Generated.At != "" {
		if d := checkTimestamp("generated.at", fm.Generated.At, findFrontmatterKeyLine(fmRaw, "generated")); d != nil {
			diags = append(diags, *d)
		}
	}

	for i, v := range fm.Verified {
		if v.At != "" {
			if d := checkTimestamp(fmt.Sprintf("verified[%d].at", i), v.At, findFrontmatterKeyLine(fmRaw, "verified")); d != nil {
				diags = append(diags, *d)
			}
		}
	}

	// Provenance sources (§5.1)
	for i, src := range fm.Sources {
		if strings.TrimSpace(src.Resource) == "" {
			diags = append(diags, Diagnostic{
				Severity: "error",
				Line:     findFrontmatterKeyLine(fmRaw, "sources"),
				Field:    fmt.Sprintf("sources[%d].resource", i),
				Message:  fmt.Sprintf("sources[%d] is missing required 'resource' field", i),
				Hint:     "Provide a URL or bundle-relative path in 'resource' for each source entry.",
			})
		}
	}

	// Attested Computation (§10.2)
	if strings.EqualFold(strings.TrimSpace(fm.Type), bundle.AttestedComputationType) && fm.Attestation == nil {
		if strings.TrimSpace(fm.Runtime) == "" {
			diags = append(diags, Diagnostic{
				Severity: "error",
				Line:     findFrontmatterKeyLine(fmRaw, "type"),
				Field:    "runtime",
				Message:  "attested computation concept requires a 'runtime' frontmatter field",
				Hint:     "Add runtime: \"postgres\", \"duckdb\", \"python\", etc. to frontmatter.",
			})
		}
	}

	return diags
}

func checkTimestamp(field, raw string, line int) *Diagnostic {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || bundle.IsStrictRFC3339(trimmed) {
		return nil
	}
	if _, ok := bundle.ParseOKFTimestamp(trimmed); ok {
		return &Diagnostic{
			Severity: "warning",
			Line:     line,
			Field:    field,
			Message:  fmt.Sprintf("field '%s' value '%s' is missing time and UTC offset", field, trimmed),
			Hint:     "Use full RFC3339 format with timezone, e.g. \"2027-01-01T00:00:00Z\".",
		}
	}
	return &Diagnostic{
		Severity: "error",
		Line:     line,
		Field:    field,
		Message:  fmt.Sprintf("invalid '%s' timestamp '%s' (expected RFC3339 datetime)", field, trimmed),
		Hint:     "Format timestamps as RFC3339 with UTC offset, e.g. \"2027-01-01T00:00:00Z\".",
	}
}

func inferConceptID(conceptType, title string) string {
	lowerType := strings.ToLower(strings.TrimSpace(conceptType))
	folder := "concepts"
	switch {
	case strings.Contains(lowerType, "table"):
		folder = "tables"
	case strings.Contains(lowerType, "metric"):
		folder = "metrics"
	case strings.Contains(lowerType, "api"):
		folder = "apis"
	case strings.Contains(lowerType, "playbook") || strings.Contains(lowerType, "runbook"):
		folder = "playbooks"
	case strings.Contains(lowerType, "attested") || strings.Contains(lowerType, "attestation"):
		folder = "attestations"
	}

	slug := strings.Trim(nonAlnumRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(title)), "_"), "_")
	if slug == "" {
		slug = "untitled"
	}
	return folder + "/" + slug
}

func extractMarkdownLinks(body string) []string {
	if strings.TrimSpace(body) == "" {
		return []string{}
	}
	doc := goldmarkExtractor.Parser().Parse(text.NewReader([]byte(body)))
	seen := make(map[string]bool)
	links := []string{}
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		link, ok := n.(*ast.Link)
		if !ok {
			return ast.WalkContinue, nil
		}
		dest := strings.TrimSpace(string(link.Destination))
		if dest == "" || strings.HasPrefix(dest, "#") {
			return ast.WalkContinue, nil
		}
		lower := strings.ToLower(dest)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "mailto:") {
			return ast.WalkContinue, nil
		}
		if !seen[dest] {
			seen[dest] = true
			links = append(links, dest)
		}
		return ast.WalkContinue, nil
	})
	return links
}
