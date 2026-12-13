// Package uitokens provides shared WCAG 2.2 AA design tokens and canonical
// concept type colors embedded for both the static documentation portal
// (pkg/generator) and the MCP Apps UI (pkg/server/mcp/ui).
package uitokens

import (
	_ "embed"
	"encoding/json"
	"maps"
)

//go:embed tokens.css
var tokensCSS string

// DefaultTypeColor is the WCAG 2.2 AA fallback fill color for unknown concept
// types when paired with #ffffff foreground text (7.58:1 contrast ratio).
const DefaultTypeColor = "#475569"

var typeColors = map[string]string{
	"dataset":              "#6d28d9",
	"bigquery dataset":     "#6d28d9",
	"table":                "#1d4ed8",
	"bigquery table":       "#1d4ed8",
	"spanner table":        "#1d4ed8",
	"postgres table":       "#1d4ed8",
	"metric":               "#047857",
	"reference":            "#047857",
	"playbook":             "#b45309",
	"attested computation": "#be185d",
	"attestation":          "#be185d",
}

var typeColorsJSON string

func init() {
	b, err := json.Marshal(typeColors)
	if err != nil {
		panic("uitokens: failed to marshal typeColors: " + err.Error())
	}
	typeColorsJSON = string(b)
}

// CSS returns the embedded shared design token stylesheet.
func CSS() string {
	return tokensCSS
}

// TypeColors returns a copy of the canonical concept type to WCAG AA hex fill map.
func TypeColors() map[string]string {
	return maps.Clone(typeColors)
}

// TypeColorsJSON returns the canonical concept type color map serialized as
// deterministic JSON (keys sorted lexicographically).
func TypeColorsJSON() string {
	return typeColorsJSON
}
