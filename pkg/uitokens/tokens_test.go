package uitokens

import (
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var (
	commentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	blockRe   = regexp.MustCompile(`(?s)(:root|html\.dark)\s*\{([^}]*)\}`)
	propRe    = regexp.MustCompile(`(--[a-z0-9-]+)\s*:\s*([^;]+);`)
	hexRe     = regexp.MustCompile(`#([0-9a-fA-F]{6})\b`)
)

// parseTokenBlocks extracts CSS custom property hex values from :root and html.dark
// blocks in tokens.css, including fallback hex values inside var(--color-*, #hex).
func parseTokenBlocks(css string) map[string]map[string]string {
	css = commentRe.ReplaceAllString(css, "")
	blocks := make(map[string]map[string]string)
	for _, match := range blockRe.FindAllStringSubmatch(css, -1) {
		selector := match[1]
		body := match[2]
		if blocks[selector] == nil {
			blocks[selector] = make(map[string]string)
		}
		for _, prop := range propRe.FindAllStringSubmatch(body, -1) {
			name := prop[1]
			val := strings.TrimSpace(prop[2])
			if hm := hexRe.FindStringSubmatch(val); hm != nil {
				blocks[selector][name] = "#" + strings.ToLower(hm[1])
			}
		}
	}
	return blocks
}

// relativeLuminance computes WCAG 2.2 relative luminance for a 6-digit hex color.
// https://www.w3.org/TR/WCAG22/#dfn-relative-luminance
func relativeLuminance(hex string) (float64, error) {
	hex = strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(hex) != 6 {
		return 0, fmt.Errorf("invalid hex color %q", hex)
	}
	r, err := strconv.ParseUint(hex[0:2], 16, 8)
	if err != nil {
		return 0, err
	}
	g, err := strconv.ParseUint(hex[2:4], 16, 8)
	if err != nil {
		return 0, err
	}
	b, err := strconv.ParseUint(hex[4:6], 16, 8)
	if err != nil {
		return 0, err
	}

	linearize := func(c uint64) float64 {
		s := float64(c) / 255.0
		if s <= 0.04045 {
			return s / 12.92
		}
		return math.Pow((s+0.055)/1.055, 2.4)
	}

	return 0.2126*linearize(r) + 0.7152*linearize(g) + 0.0722*linearize(b), nil
}

// contrastRatio computes WCAG 2.2 contrast ratio between two hex colors.
func contrastRatio(fg, bg string) (float64, error) {
	l1, err := relativeLuminance(fg)
	if err != nil {
		return 0, fmt.Errorf("fg %s: %w", fg, err)
	}
	l2, err := relativeLuminance(bg)
	if err != nil {
		return 0, fmt.Errorf("bg %s: %w", bg, err)
	}
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05), nil
}

func TestTokensCSS_WCAGAAContrast(t *testing.T) {
	const minContrast = 4.5

	blocks := parseTokenBlocks(CSS())
	light := blocks[":root"]
	dark := blocks["html.dark"]
	if len(light) == 0 {
		t.Fatal("failed to parse :root tokens from tokens.css")
	}
	if len(dark) == 0 {
		t.Fatal("failed to parse html.dark tokens from tokens.css")
	}

	// Build effective dark theme map (inheriting non-overridden :root tokens).
	effectiveDark := make(map[string]string, len(light))
	for k, v := range light {
		effectiveDark[k] = v
	}
	for k, v := range dark {
		effectiveDark[k] = v
	}

	type tokenPair struct {
		name string
		fg   string
		bg   string
	}

	pairs := []tokenPair{
		// Base text & muted text on all primary surfaces
		{"text on bg", "--text", "--bg"},
		{"text on surface", "--text", "--surface"},
		{"text on code-bg", "--text", "--code-bg"},
		{"muted on bg", "--muted", "--bg"},
		{"muted on surface", "--muted", "--surface"},
		{"muted on code-bg", "--muted", "--code-bg"},

		// Accent text and primary button / active segment contrast
		{"accent on bg", "--accent", "--bg"},
		{"accent on surface", "--accent", "--surface"},
		{"accent on accent-bg", "--accent", "--accent-bg"},
		{"accent-fg on accent", "--accent-fg", "--accent"},

		// Semantic status, trust badge, and banner pairs
		{"ok on ok-bg", "--ok", "--ok-bg"},
		{"warn on warn-bg", "--warn", "--warn-bg"},
		{"danger on danger-bg", "--danger", "--danger-bg"},
		{"info on info-bg", "--info", "--info-bg"},
		{"certified on certified-bg", "--certified", "--certified-bg"},
		{"neutral on neutral-bg", "--neutral", "--neutral-bg"},

		// Concept type chips
		{"chip-fg on c-dataset", "--c-chip-fg", "--c-dataset"},
		{"chip-fg on c-table", "--c-chip-fg", "--c-table"},
		{"chip-fg on c-metric", "--c-chip-fg", "--c-metric"},
		{"chip-fg on c-reference", "--c-chip-fg", "--c-reference"},
		{"chip-fg on c-playbook", "--c-chip-fg", "--c-playbook"},
		{"chip-fg on c-computation", "--c-chip-fg", "--c-computation"},
		{"chip-fg on c-default", "--c-chip-fg", "--c-default"},
	}

	themes := []struct {
		name   string
		tokens map[string]string
	}{
		{"light", light},
		{"dark", effectiveDark},
	}

	for _, theme := range themes {
		for _, pair := range pairs {
			t.Run(theme.name+"/"+pair.name, func(t *testing.T) {
				fg, ok := theme.tokens[pair.fg]
				if !ok {
					t.Fatalf("missing foreground token %s in %s theme", pair.fg, theme.name)
				}
				bg, ok := theme.tokens[pair.bg]
				if !ok {
					t.Fatalf("missing background token %s in %s theme", pair.bg, theme.name)
				}
				ratio, err := contrastRatio(fg, bg)
				if err != nil {
					t.Fatalf("contrastRatio(%s, %s) error: %v", fg, bg, err)
				}
				if ratio < minContrast {
					t.Errorf("%s %s (%s on %s): contrast ratio %.2f:1 is below WCAG AA minimum %.1f:1",
						theme.name, pair.name, fg, bg, ratio, minContrast)
				}
			})
		}
	}
}

func TestTypeColors_WCAGAAContrastAndJSON(t *testing.T) {
	const minContrast = 4.5
	const chipFG = "#ffffff"

	colors := TypeColors()
	if len(colors) == 0 {
		t.Fatal("TypeColors() returned empty map")
	}

	// Verify every exported type color and DefaultTypeColor meets >= 4.5:1 against white text.
	for name, bg := range colors {
		ratio, err := contrastRatio(chipFG, bg)
		if err != nil {
			t.Fatalf("contrastRatio for type %q (%s): %v", name, bg, err)
		}
		if ratio < minContrast {
			t.Errorf("type %q (%s on %s): contrast ratio %.2f:1 < %.1f:1", name, chipFG, bg, ratio, minContrast)
		}
	}

	defRatio, err := contrastRatio(chipFG, DefaultTypeColor)
	if err != nil {
		t.Fatalf("contrastRatio for DefaultTypeColor (%s): %v", DefaultTypeColor, err)
	}
	if defRatio < minContrast {
		t.Errorf("DefaultTypeColor (%s on %s): contrast ratio %.2f:1 < %.1f:1", chipFG, DefaultTypeColor, defRatio, minContrast)
	}

	// Verify TypeColorsJSON round-trips cleanly.
	var decoded map[string]string
	if err := json.Unmarshal([]byte(TypeColorsJSON()), &decoded); err != nil {
		t.Fatalf("TypeColorsJSON() invalid JSON: %v", err)
	}
	if len(decoded) != len(colors) {
		t.Fatalf("TypeColorsJSON() decoded %d keys, want %d", len(decoded), len(colors))
	}
	for k, v := range colors {
		if decoded[k] != v {
			t.Errorf("TypeColorsJSON()[%q] = %q, want %q", k, decoded[k], v)
		}
	}

	// Verify TypeColors() returns a defensive copy.
	colors["dataset"] = "#000000"
	if TypeColors()["dataset"] == "#000000" {
		t.Error("TypeColors() did not return a defensive copy")
	}
}

func TestTokensCSS_PreservesMCPHostFallbacksAndSafeForInlineStyle(t *testing.T) {
	css := CSS()
	requiredFallbacks := []string{
		"var(--color-background-primary,",
		"var(--color-background-secondary,",
		"var(--color-border-primary,",
		"var(--color-text-primary,",
		"var(--color-text-secondary,",
		"var(--color-ring-primary,",
		"var(--color-background-tertiary,",
	}
	for _, want := range requiredFallbacks {
		if !strings.Contains(css, want) {
			t.Errorf("tokens.css missing MCP host fallback %q", want)
		}
	}
	if strings.Contains(strings.ToLower(css), "</style") {
		t.Error("tokens.css must not contain </style>")
	}
}
