package ui

import (
	"os/exec"
	"strings"
	"sync"
	"testing"

	"github.com/abcubed3/okf/pkg/uitokens"
)

func TestRenderViewHTML_AllViewsAndConcurrent(t *testing.T) {
	views := []string{"explorer", "assembler", "qa", "skill", "governance"}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		for _, v := range views {
			view := v
			wg.Add(1)
			go func() {
				defer wg.Done()
				html, err := RenderViewHTML(view)
				if err != nil {
					t.Errorf("RenderViewHTML(%q) error: %v", view, err)
					return
				}
				if !strings.Contains(html, `data-initial-view="`+view+`"`) {
					t.Errorf("RenderViewHTML(%q) missing data-initial-view", view)
				}
				if strings.Contains(html, "{{APP_CSS}}") || strings.Contains(html, "{{A11Y_JS}}") || strings.Contains(html, "{{APP_JS}}") ||
					strings.Contains(html, "{{TYPE_COLORS_JSON}}") || strings.Contains(html, "{{DEFAULT_TYPE_COLOR_JSON}}") {
					t.Errorf("RenderViewHTML(%q) left unreplaced template placeholders", view)
				}
				if !strings.Contains(html, "OKFA11y") {
					t.Errorf("RenderViewHTML(%q) missing embedded OKFA11y helper", view)
				}
				if !strings.Contains(html, "--accent-fg:") {
					t.Errorf("RenderViewHTML(%q) missing shared uitokens CSS", view)
				}
				if !strings.Contains(html, uitokens.TypeColorsJSON()) {
					t.Errorf("RenderViewHTML(%q) missing canonical uitokens TYPE_COLORS JSON", view)
				}
			}()
		}
	}
	wg.Wait()

	if _, err := RenderViewHTML("nonexistent"); err == nil {
		t.Fatalf("expected error for unknown view")
	}
}

func TestNeutralizeClosingTag(t *testing.T) {
	cases := []struct {
		name    string
		content string
		tag     string
		want    string
	}{
		{
			name:    "no match returns unchanged",
			content: "console.log('hello');",
			tag:     "script",
			want:    "console.log('hello');",
		},
		{
			name:    "lowercase script",
			content: "var s = '</script>';",
			tag:     "script",
			want:    `var s = '<\/script>';`,
		},
		{
			name:    "uppercase and mixed case consecutive tags",
			content: "</script></ScRiPt></SCRIPT>",
			tag:     "script",
			want:    `<\/script><\/ScRiPt><\/SCRIPT>`,
		},
		{
			name:    "non-ASCII case-folding char before mixed case tag does not panic or shift",
			content: "İ</ScRiPt>ok",
			tag:     "script",
			want:    `İ<\/ScRiPt>ok`,
		},
		{
			name:    "style closing tag variants",
			content: "</style></StYlE>",
			tag:     "style",
			want:    `\3c /style>\3c /StYlE>`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := neutralizeClosingTag(tc.content, tc.tag)
			if got != tc.want {
				t.Errorf("neutralizeClosingTag(%q, %q) = %q, want %q", tc.content, tc.tag, got, tc.want)
			}
		})
	}
}

func TestUIJavaScriptUnitTests(t *testing.T) {
	nodePath, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node binary not installed; skipping JS unit tests")
	}
	cmd := exec.Command(nodePath, "--test", "ui_test.cjs")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node --test ui_test.cjs failed: %v\n%s", err, string(out))
	}
}

func TestFocusVisibleTokensAndNoOutlineSuppression(t *testing.T) {
	html, err := RenderViewHTML("explorer")
	if err != nil {
		t.Fatalf("RenderViewHTML(explorer) error: %v", err)
	}

	for _, forbidden := range []string{"outline: none", "outline:none", "outline: 0", "outline:0"} {
		if strings.Contains(html, forbidden) {
			t.Errorf("rendered MCP UI HTML must not suppress focus outlines with %q", forbidden)
		}
	}

	required := []string{
		"--focus-ring-color:",
		"--focus-ring-width:",
		"--focus-ring-offset:",
		"outline: var(--focus-ring-width) solid var(--focus-ring-color);",
		"outline-offset: var(--focus-ring-offset);",
		".ctrl-btn:focus-visible",
		".ctrl-select:focus-visible",
		".icon-btn:focus-visible",
		".seg-btn:focus-visible",
		".chip-btn:focus-visible",
		".trust-badge button.link-inline:focus-visible",
		".search-wrap input:focus-visible",
		".filter-grid select:focus-visible",
		".form-row input:focus-visible",
		".form-row select:focus-visible",
		".form-row textarea:focus-visible",
		".param-row input:focus-visible",
		".markdown-body a:focus-visible",
		".segmented .seg-btn:focus-visible",
		"outline-offset: -2px;",
	}
	for _, want := range required {
		if !strings.Contains(html, want) {
			t.Errorf("rendered MCP UI HTML missing expected focus-visible CSS %q", want)
		}
	}
}
