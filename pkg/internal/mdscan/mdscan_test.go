package mdscan

import (
	"strings"
	"testing"
)

func TestParseFenceDelimiter(t *testing.T) {
	tests := []struct {
		name     string
		trimmed  string
		wantChar byte
		wantLen  int
	}{
		{name: "empty", trimmed: "", wantChar: 0, wantLen: 0},
		{name: "two backticks", trimmed: "``", wantChar: 0, wantLen: 0},
		{name: "two tildes", trimmed: "~~", wantChar: 0, wantLen: 0},
		{name: "plain text", trimmed: "hello world", wantChar: 0, wantLen: 0},
		{name: "two backticks with text", trimmed: "``code``", wantChar: 0, wantLen: 0},
		{name: "three backticks", trimmed: "```", wantChar: '`', wantLen: 3},
		{name: "three backticks with info string", trimmed: "```go", wantChar: '`', wantLen: 3},
		{name: "five backticks", trimmed: "`````markdown", wantChar: '`', wantLen: 5},
		{name: "three tildes", trimmed: "~~~", wantChar: '~', wantLen: 3},
		{name: "four tildes with info string", trimmed: "~~~~sql", wantChar: '~', wantLen: 4},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gotChar, gotLen := ParseFenceDelimiter(tc.trimmed)
			if gotChar != tc.wantChar || gotLen != tc.wantLen {
				t.Fatalf("ParseFenceDelimiter(%q) = (%q, %d), want (%q, %d)",
					tc.trimmed, gotChar, gotLen, tc.wantChar, tc.wantLen)
			}
		})
	}
}

func TestCodeBlockTracker_IsCodeLine(t *testing.T) {
	tests := []struct {
		name  string
		lines []string
		want  []bool
	}{
		{
			name: "backtick fence",
			lines: []string{
				"plain before",
				"```go",
				"fmt.Println()",
				"```",
				"plain after",
			},
			want: []bool{false, true, true, true, false},
		},
		{
			name: "tilde fence",
			lines: []string{
				"plain before",
				"~~~",
				"[^ignored]",
				"~~~",
				"plain after",
			},
			want: []bool{false, true, true, true, false},
		},
		{
			name: "longer closing fence closes block",
			lines: []string{
				"```",
				"inside",
				"`````",
				"outside",
			},
			want: []bool{true, true, true, false},
		},
		{
			name: "shorter fence does not close longer opening fence",
			lines: []string{
				"````",
				"```",
				"still inside",
				"````",
				"outside",
			},
			want: []bool{true, true, true, true, false},
		},
		{
			name: "different fence character does not close open fence",
			lines: []string{
				"```",
				"~~~",
				"still inside",
				"```",
				"outside",
			},
			want: []bool{true, true, true, true, false},
		},
		{
			name: "four-space and tab indentation",
			lines: []string{
				"normal",
				"   three spaces is not code",
				"    four spaces is code",
				"\ttab is code",
				"back to normal",
			},
			want: []bool{false, false, true, true, false},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var tracker CodeBlockTracker
			for i, line := range tc.lines {
				got := tracker.IsCodeLine(line)
				if got != tc.want[i] {
					t.Errorf("line %d (%q): IsCodeLine = %v, want %v", i, line, got, tc.want[i])
				}
			}
		})
	}
}

func TestMapOutsideCodeSpans(t *testing.T) {
	upper := strings.ToUpper

	tests := []struct {
		name string
		line string
		want string
	}{
		{
			name: "no backticks fast path",
			line: "plain text only",
			want: "PLAIN TEXT ONLY",
		},
		{
			name: "single backtick span preserved verbatim",
			line: "before `code span` after",
			want: "BEFORE `code span` AFTER",
		},
		{
			name: "multi-backtick span containing single backtick",
			line: "see [a](b) and ``code ` [ignore](b)`` end",
			want: "SEE [A](B) AND ``code ` [ignore](b)`` END",
		},
		{
			name: "multi-backtick span containing longer backtick run",
			line: "x ``inner ``` ticks`` y",
			want: "X ``inner ``` ticks`` Y",
		},
		{
			name: "multiple spans on one line",
			line: "one `a` two ``b`` three",
			want: "ONE `a` TWO ``b`` THREE",
		},
		{
			name: "unmatched single backtick treated as literal text",
			line: "before `unmatched after",
			want: "BEFORE `UNMATCHED AFTER",
		},
		{
			name: "unmatched double backticks before matched single span",
			line: "``unmatched `matched` tail",
			want: "``UNMATCHED `matched` TAIL",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := MapOutsideCodeSpans(tc.line, upper)
			if got != tc.want {
				t.Fatalf("MapOutsideCodeSpans(%q) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}

func TestStripInlineCodeSpans(t *testing.T) {
	tests := []struct {
		name string
		line string
		want string
	}{
		{
			name: "no backticks fast path",
			line: "plain text [^ref]",
			want: "plain text [^ref]",
		},
		{
			name: "single backtick span replaced with space byte",
			line: "foo`[^ignored]`bar",
			want: "foo bar",
		},
		{
			name: "multi-backtick span with inner single backtick",
			line: "prefix ``code ` [^ignored]`` suffix",
			want: "prefix   suffix",
		},
		{
			name: "multiple code spans",
			line: "a `x` b ``y`` c",
			want: "a   b   c",
		},
		{
			name: "unmatched backtick preserved as literal text",
			line: "unmatched ` [^kept]",
			want: "unmatched ` [^kept]",
		},
		{
			name: "unmatched double backticks before matched single span",
			line: "``[^kept] `[^ignored]` tail",
			want: "``[^kept]   tail",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := StripInlineCodeSpans(tc.line)
			if got != tc.want {
				t.Fatalf("StripInlineCodeSpans(%q) = %q, want %q", tc.line, got, tc.want)
			}
		})
	}
}
