// Package ui embeds and renders the self-contained MCP Apps HTML shell for OKF.
package ui

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/abcubed3/okf/pkg/uitokens"
)

//go:embed index.html app.css a11y.js bridge.js markdown.js graph.js app.js
var uiFS embed.FS

var validViews = map[string]bool{
	"explorer":   true,
	"assembler":  true,
	"qa":         true,
	"skill":      true,
	"governance": true,
}

var (
	renderOnce    sync.Once
	renderedViews map[string]string
	renderInitErr error
)

// RenderViewHTML returns a self-contained HTML document for the given initial view
// ("explorer", "assembler", "qa", "skill", or "governance") with all CSS and JS inlined.
func RenderViewHTML(view string) (string, error) {
	if !validViews[view] {
		return "", fmt.Errorf("unknown MCP app view %q", view)
	}

	renderOnce.Do(func() {
		renderedViews, renderInitErr = buildAllViews()
	})
	if renderInitErr != nil {
		return "", renderInitErr
	}
	return renderedViews[view], nil
}

func buildAllViews() (map[string]string, error) {
	tmplBytes, err := uiFS.ReadFile("index.html")
	if err != nil {
		return nil, fmt.Errorf("read embedded index.html: %w", err)
	}
	cssBytes, err := uiFS.ReadFile("app.css")
	if err != nil {
		return nil, fmt.Errorf("read embedded app.css: %w", err)
	}
	a11yBytes, err := uiFS.ReadFile("a11y.js")
	if err != nil {
		return nil, fmt.Errorf("read embedded a11y.js: %w", err)
	}
	bridgeBytes, err := uiFS.ReadFile("bridge.js")
	if err != nil {
		return nil, fmt.Errorf("read embedded bridge.js: %w", err)
	}
	markdownBytes, err := uiFS.ReadFile("markdown.js")
	if err != nil {
		return nil, fmt.Errorf("read embedded markdown.js: %w", err)
	}
	graphBytes, err := uiFS.ReadFile("graph.js")
	if err != nil {
		return nil, fmt.Errorf("read embedded graph.js: %w", err)
	}
	appBytes, err := uiFS.ReadFile("app.js")
	if err != nil {
		return nil, fmt.Errorf("read embedded app.js: %w", err)
	}

	defaultTypeColorJSON, err := json.Marshal(uitokens.DefaultTypeColor)
	if err != nil {
		return nil, fmt.Errorf("marshal default type color: %w", err)
	}

	tmpl := string(tmplBytes)
	safeCSS := neutralizeClosingTag(uitokens.CSS()+"\n"+string(cssBytes), "style")
	safeTypeColors := neutralizeClosingTag(uitokens.TypeColorsJSON(), "script")
	safeDefaultTypeColor := neutralizeClosingTag(string(defaultTypeColorJSON), "script")
	safeA11y := neutralizeClosingTag(string(a11yBytes), "script")
	safeBridge := neutralizeClosingTag(string(bridgeBytes), "script")
	safeMarkdown := neutralizeClosingTag(string(markdownBytes), "script")
	safeGraph := neutralizeClosingTag(string(graphBytes), "script")
	safeApp := neutralizeClosingTag(string(appBytes), "script")

	views := make(map[string]string, len(validViews))
	for view := range validViews {
		replacer := strings.NewReplacer(
			"{{INITIAL_VIEW}}", view,
			"{{APP_CSS}}", safeCSS,
			"{{A11Y_JS}}", safeA11y,
			"{{TYPE_COLORS_JSON}}", safeTypeColors,
			"{{DEFAULT_TYPE_COLOR_JSON}}", safeDefaultTypeColor,
			"{{BRIDGE_JS}}", safeBridge,
			"{{MARKDOWN_JS}}", safeMarkdown,
			"{{GRAPH_JS}}", safeGraph,
			"{{APP_JS}}", safeApp,
		)
		views[view] = replacer.Replace(tmpl)
	}
	return views, nil
}

func hasASCIICaseFoldPrefix(s, lowerNeedle string) bool {
	if len(s) < len(lowerNeedle) {
		return false
	}
	for i := 0; i < len(lowerNeedle); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lowerNeedle[i] {
			return false
		}
	}
	return true
}

func neutralizeClosingTag(content, tag string) string {
	needle := "</" + strings.ToLower(tag)
	if len(content) < len(needle) {
		return content
	}

	var b strings.Builder
	last := 0
	for i := 0; i <= len(content)-len(needle); {
		if hasASCIICaseFoldPrefix(content[i:], needle) {
			if b.Len() == 0 {
				b.Grow(len(content) + 16)
			}
			b.WriteString(content[last:i])
			if tag == "style" {
				b.WriteString("\\3c /")
			} else {
				b.WriteString("<\\/")
			}
			b.WriteString(content[i+2 : i+len(needle)])
			i += len(needle)
			last = i
		} else {
			i++
		}
	}
	if last == 0 {
		return content
	}
	b.WriteString(content[last:])
	return b.String()
}
